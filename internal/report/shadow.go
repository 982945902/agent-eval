package report

import "agent-eval/internal/model"

// Loop observations are decisions, not truth labels. A missing progress
// comparison must not count as a repeated unchanged result.
type Loops struct {
	Observed            int `json:"observed"`
	Progress            int `json:"progress"`
	Unknown             int `json:"unknown_progress"`
	Judged              int `json:"judged"`
	Blocked             int `json:"blocked"`
	BlockedWithProgress int `json:"blocked_with_progress"`
}

func (l *Loops) add(e model.Event) {
	if e.Name != "experimental.jev.loop" {
		return
	}
	l.Observed++
	d := e.Data.Loop
	changed := d.Progress != nil && *d.Progress
	if d.Progress == nil {
		l.Unknown++
	} else if changed {
		l.Progress++
	}
	if d.Judged != nil && *d.Judged {
		l.Judged++
	}
	if d.Blocked != nil && *d.Blocked {
		l.Blocked++
		if changed {
			l.BlockedWithProgress++
		}
	}
}

// Count transitions, not unique conversations. Broadcasts have a receipt per
// destination, while only the request has a reply or timeout outcome.
type Messages struct {
	Observed int `json:"observed"`
	Accepted int `json:"host_accepted"`
	Replied  int `json:"replied"`
	TimedOut int `json:"timed_out"`
}

func (m *Messages) add(e model.Event) {
	switch e.Name {
	case "intercom.delivery":
		m.Observed++
		if e.Data.State == "host_accepted" {
			m.Accepted++
		}
	case "intercom.ask":
		m.Observed++
		switch e.Data.State {
		case "replied":
			m.Replied++
		case "timed_out":
			m.TimedOut++
		}
	}
}
