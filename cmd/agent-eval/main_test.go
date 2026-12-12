package main

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"path/filepath"
	"testing"

	"agent-eval/internal/journal"
	"agent-eval/internal/report"
)

func TestOfflineGateUsesExactPrefixAndRejectsIncompleteInput(t *testing.T) {
	ctx := context.Background()
	dbpath := filepath.Join(t.TempDir(), "eval.sqlite")
	t.Setenv("PATH", t.TempDir())
	var out bytes.Buffer
	check := func(bound, limit string, want error) {
		t.Helper()
		out.Reset()
		err := run(ctx, []string{"check", "--db", dbpath, "--through", bound, "--max-lost", limit}, &out, io.Discard)
		if !errors.Is(err, want) {
			t.Fatalf("#%s: %v, want %v", bound, err, want)
		}
	}
	s, err := journal.Open(dbpath)
	if err != nil {
		t.Fatal(err)
	}
	if err = s.Close(); err != nil {
		t.Fatal(err)
	}
	db, err := sql.Open("sqlite3", dbpath)
	if err != nil {
		t.Fatal(err)
	}
	// Offline input has a gap at #2, a later re-close and an unsupported version.
	_, err = db.Exec(`INSERT INTO events(seq,event) VALUES
      (1,'{"source":"omp","name":"run.finished","run_id":"r","schema":"1.0.0","data":{"status":"ended"}}'),
      (3,'{"source":"kata","name":"kata.issue.closed","schema":"1.0.0","data":{"issue_uid":"a","reason":"done","evidence_count":1}}'),
      (4,'{"source":"kata","name":"kata.issue.closed","schema":"1.0.0","data":{"issue_uid":"a","reason":"done","evidence_count":2,"test_count":1}}'),
      (5,'{"source":"kata","name":"future","schema":"2.0.0"}')`)
	if err != nil {
		t.Fatal(err)
	}
	if err = db.Close(); err != nil {
		t.Fatal(err)
	}
	check("3", "0", errLost)
	var diff report.Comparison
	if err := json.Unmarshal(out.Bytes(), &diff); err != nil || diff.Eligible != 1 || diff.Lost != 1 || len(diff.Changes) != 1 || diff.Changes[0].UID != "a" {
		t.Fatal(out.String())
	}
	check("3", "1", nil)
	check("4", "0", nil)
	check("2", "0", report.ErrBoundary)
	check("6", "0", report.ErrBoundary)
	for _, through := range []string{"1", "5"} {
		err := run(ctx, []string{"check", "--db", dbpath, "--through", through}, io.Discard, io.Discard)
		if err == nil || errors.Is(err, errLost) {
			t.Errorf("#%s: unreliable sample accepted: %v", through, err)
		}
	}
}
