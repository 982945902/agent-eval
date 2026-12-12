package assessment

import (
	"maps"
	"slices"
	"testing"
	"time"

	"agent-eval/internal/model"
)

func runEvent(seq int64, source, name, session, id string, data model.Data) model.Row {
	return model.Row{Seq: seq, Event: model.Event{
		Schema: "1.0", Source: source, Name: name, SessionID: session, RunID: id,
		At: time.Unix(seq, 0).UTC(), Data: data,
	}}
}

func TestRunLateStartAndPartialUsage(t *testing.T) {
	var runs Runs
	zero, five, seven := int64(0), int64(5), int64(7)
	failed := false
	request := model.Data{Model: "request-model", Input: &five, CacheRead: &seven, OK: &failed}
	runs.Add(runEvent(1, "omp", "model.request", "s", "r", request))
	runs.Add(runEvent(2, "omp", "model.request", "s", "r", model.Data{Input: &zero, Output: &seven, CacheWrite: &five}))
	runs.Add(runEvent(3, "omp", "model.request", "s", "r", model.Data{Output: &five}))
	runs.Add(runEvent(4, "omp", "tool.executed", "s", "r", model.Data{Tool: "read", OK: &failed}))
	runs.Add(runEvent(5, "omp", "tool.executed", "s", "r", model.Data{Tool: "read"}))
	runs.Add(runEvent(6, "omp", "turn.finished", "s", "r", model.Data{}))
	runs.Add(runEvent(7, "omp", "agent.delegated", "s", "r", model.Data{Children: 2}))
	runs.Add(runEvent(8, "omp", "agent.delegated", "s", "r", model.Data{Children: 3}))
	runs.Add(runEvent(9, "omp", "run.finished", "s", "r", model.Data{Status: "ended", DurationMS: 73}))
	before := runs.List()
	if len(before) != 1 || before[0].Status != "incomplete" || before[0].Model != "request-model" {
		t.Fatalf("missing start: %+v", before)
	}
	start := runEvent(10, "omp", "run.started", "s", "r", model.Data{Model: "start-model"})
	start.Event.Version, start.Event.ConfigHash = "v2", "cfg"
	runs.Add(start)
	runs.Add(runEvent(11, "omp", "tool.executed", "s", "r", model.Data{Tool: "read", OK: &failed}))
	runs.Add(runEvent(12, "omp", "tool.executed", "s", "r", model.Data{Tool: "write", OK: &failed}))
	runs.Add(runEvent(13, "magpie", "model.request", "s", "r", request))
	runs.Add(runEvent(14, "jev", "run.finished", "s", "r", model.Data{Status: "error"}))
	runs.Add(runEvent(15, "omp", "tool.executed", "s", "", model.Data{OK: &failed}))
	unknown := runEvent(16, "omp", "model.request", "s", "r", request)
	unknown.Event.Schema = "2.0"
	runs.Add(unknown)
	got := runs.List()
	if len(got) != 1 {
		t.Fatalf("unexpected runs: %+v", got)
	}
	r := got[0]
	if r.Status != "ended" || r.Feedback != "" || r.First != 1 || r.Last != 12 || r.DurationMS != 73 || r.Turns != 1 || r.Children != 5 || r.Model != "start-model" || r.Version != "v2" || r.Config != "cfg" {
		t.Errorf("lifecycle: %+v", r)
	}
	if r.Requests != 3 || r.RequestErrors != 1 || r.Input != 5 || r.Output != 12 || r.InputSamples != 2 || r.OutputSamples != 2 || r.CacheRead != 7 || r.CacheWrite != 5 || r.UsageMissing != 2 {
		t.Errorf("requests: %+v", r)
	}
	if r.Tools != 4 || r.ToolErrors != 3 || !maps.Equal(r.ToolFailures, map[string]int{"read": 2, "write": 1}) {
		t.Errorf("tools: %+v", r)
	}
	if before[0].Status != "incomplete" || !maps.Equal(before[0].ToolFailures, map[string]int{"read": 1}) {
		t.Errorf("previous snapshot changed: %+v", before)
	}
}

func TestRunExplicitAssociations(t *testing.T) {
	var runs Runs
	issue := model.Data{IssueUID: "K1"}
	runs.Add(runEvent(1, "kata", "kata.issue.closed", "s", "a", issue))
	runs.Add(runEvent(2, "omp", "feedback.recorded", "s", "a", model.Data{Rating: "fail"}))
	runs.Add(runEvent(3, "omp", "run.started", "s", "a", model.Data{}))
	runs.Add(runEvent(4, "omp", "run.started", "s", "b", model.Data{}))
	runs.Add(runEvent(5, "kata", "kata.issue.closed", "s", "a", issue))
	runs.Add(runEvent(6, "kata", "kata.issue.closed", "s", "", model.Data{IssueUID: "session"}))
	runs.Add(runEvent(7, "kata", "kata.issue.closed", "other", "b", issue))
	runs.Add(runEvent(8, "kata", "kata.issue.closed", "s", "orphan", issue))
	runs.Add(runEvent(9, "omp", "feedback.recorded", "s", "", model.Data{TaskID: "b", Rating: "pass"}))
	runs.Add(runEvent(10, "omp", "feedback.recorded", "other", "b", model.Data{Rating: "pass"}))
	runs.Add(runEvent(11, "omp", "feedback.recorded", "s", "b", model.Data{Rating: "other"}))
	runs.Add(runEvent(12, "jev", "run.started", "s", "orphan", model.Data{}))
	if !runs.Linked("s", "a") || !runs.Linked("", "b") || runs.Linked("s", "") || runs.Linked("other", "b") || runs.Linked("s", "orphan") {
		t.Fatal("expected only an explicit OMP run with matching or omitted session to link")
	}
	before := runs.List()
	if len(before) != 2 || before[0].ID != "b" || before[0].Feedback != "" || len(before[0].Issues) != 0 || before[0].Status != "unfinished" || before[1].Feedback != "fail" || !slices.Equal(before[1].Issues, []string{"K1"}) {
		t.Fatalf("associations: %+v", before)
	}
	runs.Add(runEvent(13, "omp", "feedback.recorded", "", "a", model.Data{Rating: "pass"}))
	runs.Add(runEvent(14, "kata", "kata.issue.closed", "", "a", model.Data{IssueUID: "K2"}))
	runs.Add(runEvent(15, "omp", "run.finished", "s", "a", model.Data{Status: "aborted"}))
	after := runs.List()
	if after[0].ID != "a" || after[0].Status != "aborted" || after[0].Feedback != "pass" || !slices.Equal(after[0].Issues, []string{"K1", "K2"}) {
		t.Errorf("updated run: %+v", after)
	}
	if before[1].Feedback != "fail" || !slices.Equal(before[1].Issues, []string{"K1"}) {
		t.Errorf("cached associations changed: %+v", before)
	}
}

func TestRunAmbiguousSession(t *testing.T) {
	var runs Runs
	runs.Add(runEvent(1, "omp", "run.started", "s", "a", model.Data{}))
	runs.Add(runEvent(2, "kata", "kata.issue.closed", "s", "a", model.Data{IssueUID: "K1"}))
	runs.Add(runEvent(3, "omp", "feedback.recorded", "", "a", model.Data{Rating: "pass"}))
	runs.Add(runEvent(4, "omp", "run.finished", "other", "a", model.Data{Status: "ended"}))
	if runs.Linked("s", "a") || runs.Linked("other", "a") || runs.Linked("", "a") {
		t.Fatal("ambiguous OMP run ID linked")
	}
	got := runs.List()
	if len(got) != 1 || got[0].Status != "conflict" || len(got[0].Issues) != 0 || got[0].Feedback != "" {
		t.Fatalf("ambiguous run: %+v", got)
	}
}

func TestRunWithoutLifecycle(t *testing.T) {
	var runs Runs
	runs.Add(runEvent(1, "omp", "feedback.recorded", "s", "orphan", model.Data{Rating: "fail"}))
	runs.Add(runEvent(2, "omp", "unknown", "s", "orphan", model.Data{}))
	runs.Add(runEvent(3, "omp", "model.request", "", "partial", model.Data{}))
	runs.Add(runEvent(4, "jev.native", "feedback.recorded", "", "partial", model.Data{Rating: "pass"}))
	runs.Add(runEvent(5, "omp", "feedback.recorded", "s", "partial", model.Data{Rating: "pass"}))
	if runs.Linked("s", "orphan") || runs.Linked("s", "partial") || !runs.Linked("", "partial") {
		t.Fatal("feedback must not establish OMP identity or supply a missing session")
	}
	got := runs.List()
	if len(got) != 1 || got[0].Status != "incomplete" || got[0].UsageMissing != 1 || got[0].RequestErrors != 0 || got[0].Feedback != "" {
		t.Fatalf("partial observation: %+v", got)
	}
}

func TestRunTerminalStatus(t *testing.T) {
	for _, status := range []model.Status{"error", "interrupted", "length"} {
		var runs Runs
		runs.Add(runEvent(1, "omp", "run.started", "s", "r", model.Data{}))
		runs.Add(runEvent(2, "omp", "run.finished", "s", "r", model.Data{Status: status}))
		if got := runs.List()[0]; got.Status != string(status) || got.Feedback != "" {
			t.Errorf("status %q: %+v", status, got)
		}
		runs.Add(runEvent(3, "omp", "run.finished", "s", "r", model.Data{Status: "ended"}))
		if got := runs.List()[0]; got.Status != "conflict" || runs.Linked("s", "r") {
			t.Errorf("contradictory finishes: %+v", got)
		}
	}
}
