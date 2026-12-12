package report

import (
	"encoding/json"
	"testing"

	"agent-eval/internal/model"
)

func TestRecloseAndFeedbackAreRevisionScoped(t *testing.T) {
	var a Accumulator
	add := func(source, name, run string, d model.Data) {
		a.add(model.Row{Seq: a.through + 1, Event: model.Event{Source: source, Name: name, Schema: "1.0.0", SessionID: "shared", RunID: run, Data: d}})
	}
	add("omp", "run.started", "first", model.Data{})
	add("omp", "run.finished", "first", model.Data{Status: "ended"})
	add("omp", "run.started", "second", model.Data{})
	add("kata", "kata.issue.closed", "first", model.Data{IssueUID: "a", Reason: "done", EvidenceCount: 2, TestCount: 1})
	add("omp", "feedback.recorded", "first", model.Data{Rating: "pass"})
	add("kata", "kata.issue.closed", "", model.Data{IssueUID: "b", Reason: "done", EvidenceCount: 3, CommitCount: 1})
	add("kata", "kata.issue.closed", "second", model.Data{IssueUID: "c", Reason: "audit-no-change", EvidenceCount: 1})
	before := a.snapshot()
	if before.Summary.Pass != 0 || before.Summary.Linked != 1 || before.Summary.Ended != 1 || before.Summary.OtherClosed != 1 {
		t.Fatal(before.Summary)
	}
	c := before.Comparison
	if c.Eligible != 2 || c.Baseline.Covered != 2 || c.Candidate.Covered != 1 || c.Lost != 1 || c.Changes[0].UID != "b" {
		t.Fatal(c)
	}
	add("omp", "feedback.recorded", "first", model.Data{TaskID: "a", Rating: "fail"})
	add("omp", "feedback.recorded", "second", model.Data{TaskID: "a", Rating: "pass"})
	a.add(model.Row{Seq: a.through + 1, Event: model.Event{Source: "omp", Schema: "1.0.0", Name: "feedback.recorded", RunID: "first", SessionID: "other", Data: model.Data{TaskID: "a", Rating: "pass"}}})
	if s := a.snapshot().Summary; s.Fail != 1 || s.Pass != 0 {
		t.Fatal(s)
	}
	add("omp", "feedback.recorded", "first", model.Data{TaskID: "a", Rating: "pass"})
	if s := a.snapshot().Summary; s.Fail != 0 || s.Pass != 1 {
		t.Fatal(s)
	}
	add("kata", "kata.issue.reopened", "", model.Data{IssueUID: "a"})
	add("kata", "kata.issue.updated", "", model.Data{IssueUID: "a"})
	if r := a.snapshot(); r.Comparison.Eligible != 1 || r.Summary.Reopened != 1 || r.Summary.Pass != 0 || r.Summary.Linked != 0 {
		t.Fatal(r)
	}
	add("kata", "kata.issue.closed", "", model.Data{IssueUID: "a", Reason: "done"})
	add("jev", "jev.rating", "first", model.Data{TaskID: "a", Rating: "pass"})
	add("not-kata", "kata.issue.closed", "second", model.Data{IssueUID: "a", Reason: "done", TestCount: 1})
	a.add(model.Row{Seq: a.through + 1, Event: model.Event{Source: "kata", Schema: "2.0.0", Name: "kata.issue.reopened", Data: model.Data{IssueUID: "a"}}})
	after := a.snapshot()
	if after.Unsupported != 1 || after.Summary.Closures != 4 || after.Summary.Linked != 0 || after.Summary.Pass != 0 || after.Tasks[0].Reopens != 1 || after.Tasks[0].Tests != 0 || after.Comparison.Eligible != 2 || after.Comparison.Baseline.Covered != 1 || after.Comparison.Candidate.Covered != 0 || after.Comparison.Lost != 1 {
		t.Fatal(after)
	}
	if before.Tasks[2].Tests != 1 || before.Through != 7 {
		t.Fatal("snapshot mutated", before)
	}
	x, _ := json.Marshal(after)
	y, _ := json.Marshal(a.snapshot())
	if string(x) != string(y) {
		t.Fatal("non-deterministic order")
	}
}
