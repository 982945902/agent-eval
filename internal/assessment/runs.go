package assessment

import (
	"maps"
	"slices"
	"sort"
	"time"

	"agent-eval/internal/model"
)

// Run describes observations, not a verdict. First and Last are OMP replay
// sequences; their timestamps may be absent or out of order.
type Run struct {
	ID            string         `json:"id"`
	Session       string         `json:"session"`
	Model         string         `json:"model"`
	Version       string         `json:"version"`
	Config        string         `json:"config"`
	Status        string         `json:"status"`
	First         int64          `json:"first"`
	Last          int64          `json:"last"`
	FirstAt       string         `json:"first_at,omitempty"`
	LastAt        string         `json:"last_at,omitempty"`
	DurationMS    int64          `json:"duration_ms"`
	Tools         int            `json:"tools"`
	ToolErrors    int            `json:"tool_errors"`
	ToolFailures  map[string]int `json:"tool_failures,omitempty"`
	Requests      int            `json:"requests"`
	RequestErrors int            `json:"request_errors"`
	Turns         int            `json:"turns"`
	Children      int64          `json:"children"`
	Input         int64          `json:"input"`
	Output        int64          `json:"output"`
	CacheRead     int64          `json:"cache_read"`
	CacheWrite    int64          `json:"cache_write"`
	UsageMissing  int            `json:"usage_missing"`
	InputSamples  int            `json:"input_samples"`
	OutputSamples int            `json:"output_samples"`
	Issues        []string       `json:"issues"`
	Feedback      string         `json:"feedback"`
	FeedbackSeq   int64          `json:"feedback_seq,omitempty"`
}

type runState struct {
	Run
	started, finished bool
	firstAt, lastAt   time.Time
}

type runAssociation struct {
	session, issue, feedback string
	seq                      int64
}

// Runs consumes rows in increasing replay sequence. Keep external evidence
// separate: it can precede a run, and a later session collision can unlink it.
type Runs struct {
	observed     map[string]*runState
	associations map[string][]runAssociation
}

func (rs *Runs) Add(row model.Row) {
	e := row.Event
	if e.RunID == "" || !e.Supported() {
		return
	}
	d := e.Data
	switch {
	case e.Source == "kata" && e.Name == "kata.issue.closed" && d.IssueUID != "":
		rs.associate(e.RunID, runAssociation{session: e.SessionID, issue: d.IssueUID})
		return
	case e.Source != "omp":
		return
	case e.Name == "feedback.recorded":
		if d.TaskID == "" && d.ReceiptID == "" && (d.Rating == "pass" || d.Rating == "fail") {
			rs.associate(e.RunID, runAssociation{session: e.SessionID, feedback: d.Rating, seq: row.Seq})
		}
		return
	}
	switch e.Name {
	case "run.started", "run.finished", "turn.finished", "agent.delegated", "tool.executed", "model.request":
	default:
		return
	}
	if rs.observed == nil {
		rs.observed = make(map[string]*runState)
	}
	s := rs.observed[e.RunID]
	if s == nil {
		s = &runState{Run: Run{ID: e.RunID, First: row.Seq}, firstAt: e.At}
		rs.observed[e.RunID] = s
	}
	s.Last, s.lastAt = row.Seq, e.At
	if s.Status == "conflict" {
		return
	}
	if s.Session == "" {
		s.Session = e.SessionID
	} else if e.SessionID != "" && s.Session != e.SessionID {
		s.Session, s.Status = "", "conflict"
		return
	}
	// A late start supplies authoritative metadata without resetting counters.
	if e.Version != "" && (s.Version == "" || e.Name == "run.started") {
		s.Version = e.Version
	}
	if e.ConfigHash != "" && (s.Config == "" || e.Name == "run.started") {
		s.Config = e.ConfigHash
	}
	switch e.Name {
	case "run.started":
		s.started = true
		if d.Model != "" {
			s.Model = d.Model
		}
	case "run.finished":
		if s.finished && (s.Status != string(d.Status) || s.DurationMS != d.DurationMS) {
			s.Status = "conflict"
			return
		}
		s.finished, s.Status, s.DurationMS = true, string(d.Status), d.DurationMS
	case "turn.finished":
		s.Turns++
	case "agent.delegated":
		s.Children += d.Children
	case "tool.executed":
		s.Tools++
		if d.OK != nil && !*d.OK {
			s.ToolErrors++
			if d.Tool != "" {
				if s.ToolFailures == nil {
					s.ToolFailures = make(map[string]int)
				}
				s.ToolFailures[d.Tool]++
			}
		}
	case "model.request":
		s.Requests++
		if s.Model == "" {
			s.Model = d.Model
		}
		if d.OK != nil && !*d.OK {
			s.RequestErrors++
		}
		if d.Input == nil || d.Output == nil {
			s.UsageMissing++
		}
		if d.Input != nil {
			s.InputSamples++
			s.Input += *d.Input
		}
		if d.Output != nil {
			s.OutputSamples++
			s.Output += *d.Output
		}
		if d.CacheRead != nil {
			s.CacheRead += *d.CacheRead
		}
		if d.CacheWrite != nil {
			s.CacheWrite += *d.CacheWrite
		}
	}
}

func (rs *Runs) associate(id string, a runAssociation) {
	if rs.associations == nil {
		rs.associations = make(map[string][]runAssociation)
	}
	rs.associations[id] = append(rs.associations[id], a)
}

// Linked requires an explicit, unambiguous OMP run. A supplied session is a
// constraint, never an alternative join key.
func (rs *Runs) Linked(session, run string) bool {
	s := rs.observed[run]
	return s != nil && s.Status != "conflict" && (session == "" || session == s.Session)
}

func (rs *Runs) List() []Run {
	out := make([]Run, 0, len(rs.observed))
	for id, s := range rs.observed {
		r := s.Run
		if r.Status != "conflict" {
			switch {
			case !s.started:
				r.Status = "incomplete"
			case !s.finished:
				r.Status = "unfinished"
			case r.Status == "":
				r.Status = "incomplete"
			}
		}
		if !s.firstAt.IsZero() {
			r.FirstAt = s.firstAt.UTC().Format(time.RFC3339Nano)
		}
		if !s.lastAt.IsZero() {
			r.LastAt = s.lastAt.UTC().Format(time.RFC3339Nano)
		}
		r.ToolFailures = maps.Clone(s.ToolFailures)
		for _, a := range rs.associations[id] {
			if !rs.Linked(a.session, id) {
				continue
			}
			if a.feedback != "" {
				r.Feedback, r.FeedbackSeq = a.feedback, a.seq
			} else if !slices.Contains(r.Issues, a.issue) {
				r.Issues = append(r.Issues, a.issue)
			}
		}
		out = append(out, r)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Last > out[j].Last })
	return out
}
