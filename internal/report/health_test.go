package report

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"path/filepath"
	"testing"

	"agent-eval/internal/journal"
	"agent-eval/internal/model"
)

func TestFrozenHealthWaves(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "health.sqlite")
	store, err := journal.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	db, err := sql.Open("sqlite3", path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	var seq int64
	add := func(source, name string, data model.Data) {
		t.Helper()
		seq++
		event, err := json.Marshal(model.Event{Source: source, Name: name, Schema: "1.1.0", Data: data})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := db.ExecContext(ctx, "INSERT INTO events(seq, event) VALUES (?, ?)", seq, event); err != nil {
			t.Fatal(err)
		}
	}
	trim := func(source, result string) {
		add(source, "foldport.provider_call", model.Data{Operation: "tool_output_trim", Result: result})
	}
	trim("foldport.native", "inline_fallback") // 1, start degradation
	trim("foldport", "ranges")                 // 2, sidecar success cannot clear native degradation
	trim("foldport.native", "cancelled")       // 3, unknown outcome cannot clear degradation
	trim("foldport.native", "inline_fallback") // 4, alert
	trim("foldport.native", "inline_fallback") // 5, same wave
	trim("foldport.native", "ranges")          // 6, recovery
	trim("foldport.native", "inline_fallback") // 7, new wave
	trim("foldport.native", "inline_fallback") // 8, alert
	for _, status := range []model.Status{"503", "502", "", "204"} {
		add("magpie", "magpie.usage", model.Data{Status: status, Channel: "side", Purpose: "recap"})
		add("magpie", "magpie.usage", model.Data{Status: "200", Channel: "main"})
	}

	first, err := FrozenHealth(ctx, store, 5, 0)
	if err != nil {
		t.Fatal(err)
	}
	if len(first.Alerts) != 1 || first.Alerts[0].Wave != 1 || first.Alerts[0].Seq != 4 || first.Alerts[0].Kind != "degraded" {
		t.Fatalf("first alert = %+v", first.Alerts)
	}
	poll, err := FrozenHealth(ctx, store, 0, first.Through)
	if err != nil {
		t.Fatal(err)
	}
	if len(poll.Alerts) != 4 || poll.Alerts[0].Kind != "recovered" || poll.Alerts[0].Wave != 1 ||
		poll.Alerts[1].Wave != 7 || poll.Alerts[2].Kind != "failing" || poll.Alerts[3].Kind != "recovered" || poll.Alerts[3].Outcome != "empty_success" {
		t.Fatalf("new alerts = %+v", poll.Alerts)
	}
	if len(poll.Capabilities) != 3 {
		t.Fatalf("capabilities = %+v", poll.Capabilities)
	}
	native, recap := poll.Capabilities[1], poll.Capabilities[2]
	if native.Fallback != 5 || native.Unknown != 1 || native.State != "degraded" || native.LastRecoverySeq != 6 ||
		recap.EmptySuccess != 1 || recap.Unknown != 1 || recap.Failure != 2 || recap.Success != 0 || recap.State != "healthy" {
		t.Fatalf("native = %+v, recap = %+v", native, recap)
	}
	again, err := FrozenHealth(ctx, store, 0, poll.Through)
	if err != nil || len(again.Alerts) != 0 || again.Capabilities[1] != native {
		t.Fatalf("repeated poll = %+v, %v", again, err)
	}
	if _, err := FrozenHealth(ctx, store, poll.Through+1, 0); !errors.Is(err, ErrBoundary) {
		t.Fatalf("future boundary error = %v", err)
	}
	for range 2 {
		add("foldport.native", "foldport.provider_call", model.Data{Operation: "relay", Result: "http_200"})
		add("foldport.native", "foldport.provider_call", model.Data{Operation: "responses", Result: "failed"})
	}
	streams, err := FrozenHealth(ctx, store, 0, poll.Through)
	if err != nil || len(streams.Alerts) != 1 || streams.Alerts[0].Operation != "responses" || streams.Alerts[0].Kind != "failing" {
		t.Fatalf("stream alerts = %+v, %v", streams.Alerts, err)
	}
}

func TestFrozenHealthEmptyJournal(t *testing.T) {
	ctx := context.Background()
	store, err := journal.Open(filepath.Join(t.TempDir(), "empty.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	snapshot, err := FrozenHealth(ctx, store, 0, 0)
	if err != nil || snapshot.Through != 0 || snapshot.Capabilities == nil || snapshot.Alerts == nil {
		t.Fatalf("empty snapshot = %+v, %v", snapshot, err)
	}
}
