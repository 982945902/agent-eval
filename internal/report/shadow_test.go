package report

import (
	"agent-eval/internal/model"
	"testing"
)

func TestProgressIsNotSuccessOrAnAssumedStall(t *testing.T) {
	var a Accumulator
	yes, no := true, false
	for _, loop := range []model.Loop{
		{Progress: &yes, Judged: &no, Blocked: &no},
		{Progress: &no, Judged: &yes, Blocked: &yes},
		{Progress: &yes, Judged: &yes, Blocked: &yes},
		{Blocked: &no},
	} {
		for _, source := range []string{"jev", "jev.native"} {
			a.add(model.Row{Seq: a.through + 1, Event: model.Event{Source: source, Schema: "1.0.0", Name: "experimental.jev.loop", RunID: "jev.local", Data: model.Data{Loop: loop}}})
		}
	}
	r := a.snapshot()
	want := Loops{Observed: 4, Progress: 2, Unknown: 1, Judged: 2, Blocked: 2, BlockedWithProgress: 1}
	if r.Loops != want || len(r.Runs) != 0 || r.Comparison.Eligible != 0 {
		t.Fatal(r)
	}
}

func TestDeliveryIsNotAReply(t *testing.T) {
	var a Accumulator
	for _, source := range []string{"intercom", "intercom.native"} {
		for _, s := range []struct{ name, state string }{
			{"intercom.delivery", "queued"}, {"intercom.delivery", "host_accepted"},
			{"intercom.ask", "waiting"}, {"intercom.ask", "timed_out"},
			{"intercom.message", "late_reply"},
		} {
			a.add(model.Row{Seq: a.through + 1, Event: model.Event{Source: source, Schema: "1.0.0", Name: s.name, Data: model.Data{State: s.state, MessageID: "m"}}})
		}
	}
	if got := a.snapshot().Messages; got != (Messages{Observed: 4, Accepted: 1, TimedOut: 1}) {
		t.Fatal(got)
	}
}
