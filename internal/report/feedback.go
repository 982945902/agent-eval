package report

import (
	"slices"

	"agent-eval/internal/model"
)

// A close and its corresponding OMP tool result travel via independent queues.
// Re-evaluate the join for each frozen prefix. Repeated closes of the same text
// or reuse in different runs must invalidate even an earlier apparent match.
type receiptKey struct{ session, digest string }
type receipt struct {
	run          string
	proof, close int64
	conflict     bool
	verdicts     []verdict
}

type verdict struct {
	run    string
	rating string
	seq    int64
}

// Observation describes a rule hit, never the original user input.
type Observation struct {
	Seq     int64  `json:"seq"`
	Run     string `json:"run_id"`
	Kind    string `json:"kind"`
	Rule    string `json:"rule"`
	Phase   string `json:"phase"`
	session string
}

type Feedback struct {
	RunPass      int           `json:"run_pass"`
	RunFail      int           `json:"run_fail"`
	Corrections  int           `json:"corrections"`
	Rework       int           `json:"rework"`
	Approvals    int           `json:"approvals"`
	Abandonments int           `json:"abandonments"`
	Observations []Observation `json:"observations"`
}

type feedbackIndex struct {
	receipts     map[receiptKey]*receipt
	observations []Observation
}

func (f *feedbackIndex) add(row model.Row) {
	e := row.Event
	d := e.Data
	if e.SessionID == "" {
		return
	}
	if e.Source == "omp" && e.Name == "feedback.observed" && e.RunID != "" {
		if d.Phase != "during" && d.Phase != "after" {
			return
		}
		switch d.Kind {
		case "correction", "rework", "approval", "abandonment":
		default:
			return
		}
		f.observations = append(f.observations, Observation{Seq: row.Seq, Run: e.RunID, Kind: d.Kind, Rule: d.Rule, Phase: d.Phase, session: e.SessionID})
		return
	}
	if d.ReceiptID == "" {
		return
	}
	key := receiptKey{e.SessionID, d.ReceiptID}
	if f.receipts == nil {
		f.receipts = make(map[receiptKey]*receipt)
	}
	r := f.receipts[key]
	if r == nil {
		r = &receipt{}
		f.receipts[key] = r
	}
	switch {
	case e.Source == "kata" && e.Name == "kata.issue.closed" && d.Reason == "done" && d.IssueUID != "":
		if r.close != 0 {
			r.conflict = true
		}
		r.close = row.Seq
	case e.Source == "omp" && e.Name == "task.receipt" && e.RunID != "":
		if r.run != "" && r.run != e.RunID {
			r.conflict = true
		}
		if r.proof == 0 {
			r.run = e.RunID
			r.proof = row.Seq
		}
	case e.Source == "omp" && e.Name == "feedback.recorded" && e.RunID != "" && d.TaskID == "" && (d.Rating == "pass" || d.Rating == "fail"):
		r.verdicts = append(r.verdicts, verdict{e.RunID, d.Rating, row.Seq})
	}
}

func (a *Accumulator) resolve(t Task) Task {
	if t.State != "done" {
		return t
	}
	match := a.feedback.receipts[receiptKey{t.session, t.receipt}]
	if match != nil && match.close == t.Seq && match.proof != 0 {
		if match.conflict || (t.Run != "" && t.Run != match.run) {
			t.Conflict = true
		} else if a.runs.Linked(t.session, match.run) {
			t.Run, t.ReceiptSeq = match.run, match.proof
		}
	}
	t.Linked = !t.Conflict && a.runs.Linked(t.session, t.Run)
	// Explicit issue-UID feedback already followed this exact close revision.
	for _, v := range t.verdicts {
		if v.run == "" || (!t.Conflict && (t.Run == "" || (t.Linked && v.run == t.Run))) {
			t.Feedback, t.FeedbackSeq = v.rating, v.seq
		}
	}
	if t.ReceiptSeq != 0 {
		for _, v := range match.verdicts {
			if v.run == t.Run && v.seq > t.ReceiptSeq && v.seq > t.FeedbackSeq {
				t.Feedback, t.FeedbackSeq = v.rating, v.seq
			}
		}
	}
	return t
}

func (a *Accumulator) summarizeFeedback(r *Report) {
	f := &r.Feedback
	byRun := make(map[string]int, len(r.Runs))
	for i, run := range r.Runs {
		byRun[run.ID] = i
		switch run.Feedback {
		case "pass":
			f.RunPass++
		case "fail":
			f.RunFail++
		}
	}
	for _, task := range r.Tasks {
		if task.ReceiptSeq == 0 {
			continue
		}
		run := &r.Runs[byRun[task.Run]]
		if !slices.Contains(run.Issues, task.UID) {
			run.Issues = append(run.Issues, task.UID)
		}
	}
	f.Observations = make([]Observation, 0, len(a.feedback.observations))
	for i := len(a.feedback.observations) - 1; i >= 0; i-- {
		o := a.feedback.observations[i]
		if !a.runs.Linked(o.session, o.Run) {
			continue
		}
		f.Observations = append(f.Observations, o)
		switch o.Kind {
		case "correction":
			f.Corrections++
		case "rework":
			f.Rework++
		case "approval":
			f.Approvals++
		case "abandonment":
			f.Abandonments++
		}
	}
}
