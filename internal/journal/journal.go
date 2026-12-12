// Package journal stores a private projection of public telemetry replay events.
package journal

import (
	"bufio"
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"

	"agent-eval/internal/model"

	_ "github.com/mattn/go-sqlite3"
)

type Store struct {
	db *sql.DB
}

func Open(path string) (*Store, error) {
	abs, err := filepath.Abs(path)
	if err != nil {
		return nil, err
	}
	if err := os.MkdirAll(filepath.Dir(abs), 0700); err != nil {
		return nil, err
	}
	// SQLite's default creation mode also permits group and other readers.
	f, err := os.OpenFile(abs, os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return nil, err
	}
	if err := f.Close(); err != nil {
		return nil, err
	}
	uri := url.URL{Scheme: "file", Path: abs, RawQuery: "mode=rw&_journal_mode=WAL&_txlock=immediate&_busy_timeout=5000"}
	db, err := sql.Open("sqlite3", uri.String())
	if err != nil {
		return nil, err
	}
	if _, err := db.Exec(`CREATE TABLE IF NOT EXISTS events (seq INTEGER PRIMARY KEY, event BLOB NOT NULL)`); err != nil {
		db.Close()
		return nil, err
	}
	return &Store{db: db}, nil
}

func (s *Store) Close() error { return s.db.Close() }

func (s *Store) Head(ctx context.Context) (int64, error) {
	var head int64
	err := s.db.QueryRowContext(ctx, `SELECT COALESCE(MAX(seq), 0) FROM events`).Scan(&head)
	return head, err
}

var errMismatch = errors.New("telemetry replay does not match the journal head")

func (s *Store) Sync(ctx context.Context) (int64, error) {
	// BEGIN IMMEDIATE serializes the cursor read and append across processes.
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()
	var head int64
	var anchor []byte
	err = tx.QueryRowContext(ctx, `SELECT seq, event FROM events ORDER BY seq DESC LIMIT 1`).Scan(&head, &anchor)
	if err != nil && err != sql.ErrNoRows {
		return 0, err
	}
	insert, err := tx.PrepareContext(ctx, `INSERT INTO events(seq, event) VALUES (?, ?)`)
	if err != nil {
		return head, err
	}
	// Replay the last event as well: a new upstream may have reused the cursor.
	next := head
	err = replay(ctx, max(head-1, 0), func(line []byte) error {
		seq, event, err := project(line)
		if err != nil {
			return err
		}
		if anchor != nil {
			if seq != head || !bytes.Equal(event, anchor) {
				return errMismatch
			}
			anchor = nil
			return nil
		}
		if seq <= next {
			return errors.New("telemetry replay sequences must strictly increase")
		}
		if _, err := insert.ExecContext(ctx, seq, event); err != nil {
			return err
		}
		next = seq
		return nil
	})
	if err != nil {
		return head, err
	}
	if anchor != nil {
		return head, errMismatch
	}
	if err := tx.Commit(); err != nil {
		return head, err
	}
	return next, nil
}

func replay(ctx context.Context, after int64, consume func([]byte) error) error {
	cmd := exec.CommandContext(ctx, "agent-telemetry", "replay", "--after", strconv.FormatInt(after, 10))
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return err
	}
	if err := cmd.Start(); err != nil {
		return err
	}
	scan := bufio.NewScanner(stdout)
	scan.Buffer(nil, 4<<20)
	scan.Split(func(data []byte, eof bool) (int, []byte, error) {
		if eof && len(data) > 0 && data[len(data)-1] != '\n' {
			return 0, nil, io.ErrUnexpectedEOF
		}
		return bufio.ScanLines(data, eof)
	})
	for scan.Scan() {
		if err = consume(scan.Bytes()); err != nil {
			break
		}
	}
	if err == nil {
		err = scan.Err()
	}
	if err != nil {
		cmd.Process.Kill()
	}
	waitErr := cmd.Wait()
	return errors.Join(ctx.Err(), err, waitErr)
}

var errInvalid = errors.New("invalid telemetry replay record")

func project(line []byte) (int64, []byte, error) {
	// Future schemas need not even use v1 types for timestamps and data.
	var header struct {
		Seq   int64 `json:"seq"`
		Event struct {
			Source string `json:"source"`
			ID     string `json:"id"`
			Name   string `json:"name"`
			Schema string `json:"schema"`
		} `json:"event"`
	}
	if json.Unmarshal(line, &header) != nil || header.Seq <= 0 || header.Event.Source == "" || header.Event.ID == "" || header.Event.Name == "" || header.Event.Schema == "" {
		return 0, nil, errInvalid
	}
	var event any = &header.Event
	if (model.Event{Schema: header.Event.Schema}).Supported() {
		var row model.Row
		if strings.HasPrefix(header.Event.Name, "experimental.") {
			// Experiments may reuse stable field names with unrelated numeric
			// types. Project only the metadata and explicitly supported signals.
			var envelope struct {
				Event struct {
					model.Event
					Data json.RawMessage `json:"data"`
				} `json:"event"`
			}
			if json.Unmarshal(line, &envelope) != nil {
				return 0, nil, errInvalid
			}
			row.Event = envelope.Event.Event
			if row.Event.Source == "jev.native" && row.Event.Name == "experimental.jev.loop" {
				var loop model.Loop
				if json.Unmarshal(envelope.Event.Data, &loop) == nil {
					row.Event.Data.Loop = loop
				}
			}
		} else if json.Unmarshal(line, &row) != nil {
			return 0, nil, errInvalid
		}
		event = &row.Event
	}
	b, err := json.Marshal(event)
	if err != nil {
		return 0, nil, errInvalid
	}
	return header.Seq, b, nil
}

func (s *Store) Walk(ctx context.Context, after, through int64, visit func(model.Row)) error {
	if after < 0 || through < 0 {
		return errors.New("journal bounds must be nonnegative")
	}
	if through <= after {
		return nil
	}
	rows, err := s.db.QueryContext(ctx, `SELECT seq, event FROM events WHERE seq > ? AND seq <= ? ORDER BY seq`, after, through)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var row model.Row
		var event sql.RawBytes
		if err := rows.Scan(&row.Seq, &event); err != nil {
			return err
		}
		if json.Unmarshal(event, &row.Event) != nil {
			return errors.New("invalid journal projection")
		}
		visit(row)
	}
	return rows.Err()
}
