// Package report evaluates a prefix of the public telemetry journal. No system
// clock, mutable tracker data or model calls participate in scoring.
package report

import (
	"cmp"
	"context"
	"errors"
	"slices"

	"agent-eval/internal/assessment"
	"agent-eval/internal/journal"
	"agent-eval/internal/model"
)

const (
	EvidenceRule = "evidence-v1"
	TestRule     = "test-reference-v1"
)

// Rules are about coverage of references, not test outcomes or acceptance.
type Rule struct {
	Name    string `json:"name"`
	Covered int    `json:"covered"`
}

type Comparison struct {
	Through   int64    `json:"through"`
	Eligible  int      `json:"eligible"`
	Baseline  Rule     `json:"baseline"`
	Candidate Rule     `json:"candidate"`
	Lost      int      `json:"lost"`
	Gained    int      `json:"gained"`
	Changes   []Change `json:"changes"`
}

type Change struct {
	UID    string `json:"issue_uid"`
	Seq    int64  `json:"seq"`
	Before bool   `json:"before"`
	After  bool   `json:"after"`
}

type Task struct {
	UID              string `json:"issue_uid"`
	Seq              int64  `json:"seq"`
	State            string `json:"state"`
	Reason           string `json:"reason,omitempty"`
	Evidence         int64  `json:"evidence"`
	Tests            int64  `json:"tests"`
	Commits          int64  `json:"commits"`
	Reopens          int    `json:"reopens"`
	Run              string `json:"run_id,omitempty"`
	Linked           bool   `json:"linked"`
	Feedback         string `json:"feedback,omitempty"`
	FeedbackSeq      int64  `json:"feedback_seq,omitempty"`
	ReceiptSeq       int64  `json:"receipt_seq,omitempty"`
	Conflict         bool   `json:"receipt_conflict,omitempty"`
	session, receipt string
	verdicts         []verdict
}

func (t Task) Changed() bool { return t.State == "done" && (t.Evidence > 0) != (t.Tests > 0) }

type Summary struct {
	Closures    int `json:"closures"`
	Reopened    int `json:"reopened"`
	OtherClosed int `json:"other_closed"`
	Linked      int `json:"linked_done"`
	ViaReceipt  int `json:"linked_by_receipt"`
	Conflicts   int `json:"receipt_conflicts"`
	Pass        int `json:"pass"`
	Fail        int `json:"fail"`
	Ended       int `json:"ended"`
	ToolErrors  int `json:"tool_errors"`
	Tools       int `json:"tools"`
}

type Report struct {
	Through     int64                  `json:"through"`
	Rows        int64                  `json:"rows"`
	Unsupported int64                  `json:"unsupported"`
	Summary     Summary                `json:"summary"`
	Feedback    Feedback               `json:"feedback"`
	Comparison  Comparison             `json:"comparison"`
	Tasks       []Task                 `json:"tasks"`
	Runs        []assessment.Run       `json:"runs"`
	Components  []assessment.Component `json:"components"`
	Streams     Streams                `json:"streams"`
	Loops       Loops                  `json:"loops"`
	Messages    Messages               `json:"messages"`
	Magpie      assessment.Usage       `json:"magpie"`
}

type Accumulator struct {
	through, rows, unsupported int64
	closures                   int
	tasks                      map[string]Task
	runs                       assessment.Runs
	sources                    assessment.Diagnostics
	streams                    streamIndex
	loops                      Loops
	messages                   Messages
	feedback                   feedbackIndex
}

func (a *Accumulator) add(row model.Row) {
	a.through = row.Seq
	a.rows++
	e := row.Event
	if !e.Supported() {
		a.unsupported++
		return
	}
	a.runs.Add(row)
	a.feedback.add(row)
	a.sources.Add(row)
	switch e.Source {
	case "foldport.native":
		a.streams.add(e)
	case "jev.native":
		a.loops.add(e)
	case "intercom.native":
		a.messages.add(e)
	}
	d := e.Data
	// A run rating is never a task verdict. Require the exact task UID and a
	// current completed revision. Reopening or re-closing clears the verdict.
	if e.Source == "omp" && e.Name == "feedback.recorded" && d.TaskID != "" && d.ReceiptID == "" && (d.Rating == "pass" || d.Rating == "fail") {
		if task, ok := a.tasks[d.TaskID]; ok && task.State == "done" &&
			(e.SessionID == "" || task.session == "" || task.session == e.SessionID) {
			task.verdicts = append(task.verdicts, verdict{e.RunID, d.Rating, row.Seq})
			a.tasks[d.TaskID] = task
		}
		return
	}
	if e.Source != "kata" || d.IssueUID == "" {
		return
	}
	task := Task{UID: d.IssueUID, Seq: row.Seq, Reopens: a.tasks[d.IssueUID].Reopens}
	switch e.Name {
	case "kata.issue.reopened":
		task.State = "reopened"
		task.Reopens++
	case "kata.issue.closed":
		a.closures++
		task.State = "other"
		if d.Reason == "done" {
			task.State = "done"
		}
		task.Reason, task.Evidence, task.Tests, task.Commits = d.Reason, d.EvidenceCount, d.TestCount, d.CommitCount
		task.Run, task.session, task.receipt = e.RunID, e.SessionID, d.ReceiptID
	default:
		return
	}
	if a.tasks == nil {
		a.tasks = make(map[string]Task)
	}
	a.tasks[d.IssueUID] = task
}

func (a *Accumulator) snapshot() *Report {
	r := &Report{Through: a.through, Rows: a.rows, Unsupported: a.unsupported,
		Streams: a.streams.counts, Loops: a.loops, Messages: a.messages,
		Tasks: make([]Task, 0, len(a.tasks)), Runs: a.runs.List(), Components: a.sources.List(a.runs.Linked), Magpie: a.sources.Usage()}
	r.Summary.Closures = a.closures
	for _, run := range r.Runs {
		if run.Status == "ended" {
			r.Summary.Ended++
		}
		if run.Status != "conflict" {
			r.Summary.ToolErrors += run.ToolErrors
			r.Summary.Tools += run.Tools
		}
	}
	for _, task := range a.tasks {
		r.Tasks = append(r.Tasks, a.resolve(task))
	}
	slices.SortFunc(r.Tasks, func(x, y Task) int { return cmp.Compare(y.Seq, x.Seq) })
	a.summarizeFeedback(r)
	c := &r.Comparison
	c.Through = a.through
	c.Baseline.Name, c.Candidate.Name = EvidenceRule, TestRule
	c.Changes = []Change{}
	for _, t := range r.Tasks {
		switch t.State {
		case "reopened":
			r.Summary.Reopened++
			continue
		case "other":
			r.Summary.OtherClosed++
			continue
		}
		c.Eligible++
		if t.Linked {
			r.Summary.Linked++
		}
		if t.ReceiptSeq != 0 {
			r.Summary.ViaReceipt++
		}
		if t.Conflict {
			r.Summary.Conflicts++
		}
		switch t.Feedback {
		case "pass":
			r.Summary.Pass++
		case "fail":
			r.Summary.Fail++
		}
		before, after := t.Evidence > 0, t.Tests > 0
		if before {
			c.Baseline.Covered++
		}
		if after {
			c.Candidate.Covered++
		}
		if before != after {
			if after {
				c.Gained++
			} else {
				c.Lost++
			}
			c.Changes = append(c.Changes, Change{t.UID, t.Seq, before, after})
		}
	}
	return r
}

// Advance consumes only the suffix not yet folded into the accumulator. A
// partial read cannot be exposed: on error the next attempt rebuilds from disk.
func (a *Accumulator) Advance(ctx context.Context, store *journal.Store, through int64) (*Report, error) {
	if through < a.through || through < 0 {
		return nil, errors.New("snapshot cannot move backwards")
	}
	if err := store.Walk(ctx, a.through, through, a.add); err != nil {
		*a = Accumulator{}
		return nil, err
	}
	if a.through != through {
		*a = Accumulator{}
		return nil, ErrBoundary
	}
	return a.snapshot(), nil
}

var ErrBoundary = errors.New("through must be an existing, synchronized sequence number")

func Frozen(ctx context.Context, store *journal.Store, through int64) (*Report, error) {
	head, err := store.Head(ctx)
	if err != nil {
		return nil, err
	}
	if through < 0 || through > head {
		return nil, ErrBoundary
	}
	if through == 0 {
		through = head
	}
	var a Accumulator
	return a.Advance(ctx, store, through)
}
