package journal

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"agent-eval/internal/model"
)

// Run the test executable as the public CLI so a nonzero exit after a
// successful stream exercises the same rollback path as a real replay.
func TestMain(m *testing.M) {
	if filepath.Base(os.Args[0]) == "agent-telemetry" {
		if len(os.Args) != 4 || os.Args[1] != "replay" || os.Args[2] != "--after" || os.Args[3] != os.Getenv("REPLAY_AFTER") {
			os.Exit(2)
		}
		fmt.Print(os.Getenv("REPLAY_BODY"))
		if os.Getenv("REPLAY_FAIL") != "" {
			fmt.Fprintln(os.Stderr, "private diagnostic")
			os.Exit(1)
		}
		os.Exit(0)
	}
	os.Exit(m.Run())
}

func testStore(t *testing.T) *Store {
	t.Helper()
	dir := t.TempDir()
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(exe, filepath.Join(dir, "agent-telemetry")); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir)
	t.Setenv("REPLAY_AFTER", "0")
	t.Setenv("REPLAY_FAIL", "")
	s, err := Open(filepath.Join(dir, "journal.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	return s
}

const (
	e2 = `{"seq":2,"event":{"source":"omp","id":"a","name":"start","schema":"1.0"}}` + "\n"
	e7 = `{"seq":7,"event":{"source":"omp","id":"b","name":"end","schema":"1.0"}}` + "\n"
	e9 = `{"seq":9,"event":{"source":"omp","id":"c","name":"start","schema":"1.0"}}` + "\n"
)

func TestSyncRollbackAndResume(t *testing.T) {
	s := testStore(t)
	ctx := context.Background()
	t.Setenv("REPLAY_BODY", e2)
	if head, err := s.Sync(ctx); err != nil || head != 2 {
		t.Fatalf("first sync: %d, %v", head, err)
	}
	t.Setenv("REPLAY_AFTER", "1")
	for _, tc := range []struct{ name, body, fail string }{
		{"upstream reset", "", ""},
		{"skipped head", e7, ""},
		{"reused sequence", strings.Replace(e2, `"a"`, `"other"`, 1) + e7, ""},
		{"duplicate", e2 + e7 + e7, ""},
		{"out of order", e2 + e9 + e7, ""},
		{"failed command", e2 + e7, "yes"},
		{"partial line", e2 + e7 + `{"seq":9`, ""},
		{"missing newline", e2 + strings.TrimSuffix(e7, "\n"), ""},
		{"bad timestamp", e2 + e7 + strings.Replace(e9, `"schema"`, `"at":"private","schema"`, 1), ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("REPLAY_BODY", tc.body)
			t.Setenv("REPLAY_FAIL", tc.fail)
			if _, err := s.Sync(ctx); err == nil || strings.Contains(err.Error(), "private") {
				t.Fatalf("expected redacted replay error, got %v", err)
			}
			if head, err := s.Head(ctx); err != nil || head != 2 {
				t.Fatalf("head after failed sync: %d, %v", head, err)
			}
		})
	}
	t.Setenv("REPLAY_BODY", e2+e7)
	if head, err := s.Sync(ctx); err != nil || head != 7 {
		t.Fatalf("resume across gap: %d, %v", head, err)
	}
}

func TestWalkFrozenBounds(t *testing.T) {
	s := testStore(t)
	ctx := context.Background()
	t.Setenv("REPLAY_BODY", e2+e7)
	frozen, err := s.Sync(ctx)
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("REPLAY_AFTER", "6")
	t.Setenv("REPLAY_BODY", e7+e9)
	if head, err := s.Sync(ctx); err != nil || head != 9 {
		t.Fatalf("append: %d, %v", head, err)
	}
	for _, tc := range []struct {
		after, through int64
		want           []int64
	}{
		{0, 0, nil}, {2, 0, nil}, {2, 2, nil}, {2, frozen, []int64{7}},
		{0, frozen, []int64{2, 7}}, {3, 9, []int64{7, 9}},
	} {
		var got []int64
		err := s.Walk(ctx, tc.after, tc.through, func(row model.Row) { got = append(got, row.Seq) })
		if err != nil || !slices.Equal(got, tc.want) {
			t.Errorf("(%d,%d]: %v, %v; want %v", tc.after, tc.through, got, err, tc.want)
		}
	}
}

func TestProjection(t *testing.T) {
	s := testStore(t)
	ctx := context.Background()
	t.Setenv("REPLAY_BODY", `{"seq":1,"event":{"source":"magpie","name":"request","id":"a","schema":"1.2","prompt":"private","data":{"status":200,"input_tokens":0,"unknown":"private"}}}
{"seq":2,"event":{"source":"omp","name":"future","id":"b","schema":"2.0","at":123,"run_id":"private","data":["private"]}}
`)
	if head, err := s.Sync(ctx); err != nil || head != 2 {
		t.Fatalf("sync: %d, %v", head, err)
	}
	var leaked int
	if err := s.db.QueryRow(`SELECT COUNT(*) FROM events WHERE instr(event, 'private') > 0`).Scan(&leaked); err != nil || leaked != 0 {
		t.Fatalf("retained private fields: %d, %v", leaked, err)
	}
	var events []model.Event
	if err := s.Walk(ctx, 0, 2, func(row model.Row) { events = append(events, row.Event) }); err != nil {
		t.Fatal(err)
	}
	if len(events) != 2 || events[0].Data.Status != "200" || events[0].Data.Input == nil || *events[0].Data.Input != 0 {
		t.Fatalf("lost supported event data: %+v", events)
	}
	if events[1] != (model.Event{Source: "omp", Name: "future", ID: "b", Schema: "2.0"}) {
		t.Fatalf("bad future event projection: %+v", events[1])
	}
}
