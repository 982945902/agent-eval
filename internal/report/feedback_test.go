package report

import (
	"slices"
	"testing"

	"agent-eval/internal/model"
)

func feed(a *Accumulator, source, name, session, run string, data model.Data) {
	a.add(model.Row{Seq: a.through + 1, Event: model.Event{Schema: "1.1.0", Source: source, Name: name, SessionID: session, RunID: run, Data: data}})
}

func TestTwoQueuesAndIndependentTaskVerdicts(t *testing.T) {
	for _, first := range []bool{true, false} {
		var a Accumulator
		omp := func(name string, d model.Data) { feed(&a, "omp", name, "s", "r", d) }
		closeTask := func() {
			feed(&a, "kata", "kata.issue.closed", "s", "", model.Data{Reason: "done", IssueUID: "a", ReceiptID: "x"})
		}
		omp("run.started", model.Data{})
		if first {
			closeTask()
		}
		omp("task.receipt", model.Data{ReceiptID: "x"})
		proof := a.through
		omp("task.receipt", model.Data{ReceiptID: "x"})
		omp("feedback.recorded", model.Data{ReceiptID: "x", Rating: "fail"})
		if !first {
			closeTask()
		}
		feed(&a, "kata", "kata.issue.closed", "s", "", model.Data{Reason: "done", IssueUID: "b", ReceiptID: "y"})
		omp("task.receipt", model.Data{ReceiptID: "y"})
		omp("feedback.recorded", model.Data{Rating: "pass"})
		omp("run.finished", model.Data{Status: "ended"})
		r := a.snapshot()
		if r.Summary.Linked != 2 || r.Summary.ViaReceipt != 2 || r.Summary.Pass != 0 || r.Summary.Fail != 1 || r.Feedback.RunPass != 1 || r.Feedback.RunFail != 0 {
			t.Fatal(first, r.Summary, r.Feedback)
		}
		if r.Tasks[0].UID != "b" || r.Tasks[0].Feedback != "" || r.Tasks[1].Run != "r" || r.Tasks[1].ReceiptSeq != proof || r.Tasks[1].FeedbackSeq != proof+2 {
			t.Fatal(r.Tasks)
		}
		if len(r.Runs) != 1 || !slices.Equal(r.Runs[0].Issues, []string{"b", "a"}) {
			t.Fatal(r.Runs)
		}
		omp("feedback.recorded", model.Data{ReceiptID: "x", Rating: "pass"})
		if got := a.snapshot(); got.Summary.Pass != 1 || got.Summary.Fail != 0 || got.Tasks[1].FeedbackSeq != a.through {
			t.Fatal(got.Summary)
		}
		feed(&a, "kata", "kata.issue.reopened", "s", "", model.Data{IssueUID: "a"})
		if now := a.snapshot(); now.Summary.Linked != 1 || now.Summary.Pass != 0 || now.Tasks[0].Feedback != "" || !slices.Equal(now.Runs[0].Issues, []string{"b"}) {
			t.Fatal(now.Tasks, now.Runs)
		}
		closeTask() // repeated identical proof on another close is ambiguous
		if now := a.snapshot(); now.Summary.Linked != 1 || now.Summary.Conflicts != 1 || now.Summary.Pass != 0 || now.Tasks[0].ReceiptSeq != 0 {
			t.Fatal(now.Tasks)
		}
		if r.Tasks[1].Feedback != "fail" || r.Summary.Linked != 2 || len(r.Runs[0].Issues) != 2 {
			t.Fatal("old result changed")
		}
	}
}

func TestReceiptsNeedBothSidesAndOneRun(t *testing.T) {
	var a Accumulator
	for _, id := range []string{"r1", "r2"} {
		feed(&a, "omp", "run.started", "s", id, model.Data{})
	}
	feed(&a, "kata", "kata.issue.closed", "s", "", model.Data{Reason: "done", IssueUID: "issue", ReceiptID: "proof"})
	feed(&a, "omp", "task.receipt", "other", "r1", model.Data{ReceiptID: "proof"})
	feed(&a, "omp", "task.receipt", "s", "r2", model.Data{ReceiptID: "different"})
	feed(&a, "other", "task.receipt", "s", "r1", model.Data{ReceiptID: "proof"})
	feed(&a, "omp", "feedback.recorded", "s", "r1", model.Data{ReceiptID: "proof", Rating: "pass"})
	if got := a.snapshot(); got.Summary.Linked != 0 || got.Feedback.RunPass != 0 || got.Summary.Pass != 0 {
		t.Fatal(got.Summary)
	}
	feed(&a, "omp", "task.receipt", "s", "r1", model.Data{ReceiptID: "proof"})
	feed(&a, "omp", "feedback.recorded", "s", "r2", model.Data{ReceiptID: "proof", Rating: "pass"})
	if got := a.snapshot(); got.Summary.Linked != 1 || got.Tasks[0].Run != "r1" || got.Summary.Pass != 0 {
		t.Fatal(got.Tasks)
	}
	feed(&a, "omp", "task.receipt", "s", "r2", model.Data{ReceiptID: "proof"})
	if got := a.snapshot(); got.Summary.Linked != 0 || got.Summary.Conflicts != 1 || got.Summary.Pass != 0 || got.Tasks[0].Run != "" {
		t.Fatal(got.Summary, got.Tasks)
	}
}

func TestSignalsAreNeverAcceptance(t *testing.T) {
	var a Accumulator
	feed(&a, "omp", "run.started", "s", "run", model.Data{})
	for _, kind := range []string{"correction", "approval", "rework", "abandonment", "unknown"} {
		feed(&a, "omp", "feedback.observed", "s", "run", model.Data{Kind: kind, Phase: "after", Rule: kind + ".v1"})
	}
	wrong := model.Data{Kind: "correction", Phase: "during", Rule: "correction.v1"}
	feed(&a, "omp", "feedback.observed", "other", "run", wrong)
	feed(&a, "omp", "feedback.observed", "s", "nonexistent", wrong)
	feed(&a, "jev", "feedback.observed", "s", "run", wrong)
	r := a.snapshot()
	f := r.Feedback
	if f.Corrections != 1 || f.Approvals != 1 || f.Rework != 1 || f.Abandonments != 1 || len(f.Observations) != 4 || f.Observations[0].Seq != 5 || f.Observations[3].Rule != "correction.v1" || f.RunPass+f.RunFail+r.Summary.Pass+r.Summary.Fail != 0 {
		t.Fatal(f)
	}
	feed(&a, "omp", "feedback.recorded", "s", "run", model.Data{Rating: "pass"})
	feed(&a, "omp", "feedback.recorded", "s", "run", model.Data{Rating: "fail"})
	if got := a.snapshot(); got.Feedback.RunPass != 0 || got.Feedback.RunFail != 1 || got.Runs[0].FeedbackSeq != a.through {
		t.Fatal(got.Feedback)
	}
	feed(&a, "omp", "turn.finished", "other", "run", model.Data{})
	if got := a.snapshot(); len(got.Feedback.Observations) != 0 || got.Feedback.RunFail != 0 {
		t.Fatal(got.Feedback)
	}
}
