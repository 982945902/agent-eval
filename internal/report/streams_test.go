package report

import (
	"agent-eval/internal/model"
	"testing"
)

func TestHTTP200DoesNotMeanStreamSuccess(t *testing.T) {
	var a Accumulator
	push := func(source, config, request, op, result string) {
		a.add(model.Row{Seq: a.through + 1, Event: model.Event{Source: source, Schema: "1.0.0", Name: "foldport.provider_call", InstanceID: "p", ConfigHash: config, Data: model.Data{RequestID: request, Operation: op, Result: result}}})
	}
	push("foldport.native", "new", "r", "responses", "failed")
	push("foldport.native", "old", "r", "relay", "http_200")
	push("foldport", "new", "r", "relay", "http_200")
	push("foldport.native", "new", "", "responses", "failed")
	if got := a.snapshot().Streams; got != (Streams{Unpaired: 2, MissingKey: 1}) {
		t.Fatal(got)
	}
	push("foldport.native", "new", "r", "relay", "http_200")
	push("foldport.native", "old", "r", "responses", "completed")
	pair := a.snapshot()
	push("foldport.native", "new", "r", "responses", "completed")
	if pair.Streams != (Streams{Paired: 2, FailedAfter200: 1, MissingKey: 1}) || pair.Comparison.Eligible != 0 || len(pair.Runs) != 0 {
		t.Fatal(pair)
	}
	if got := a.snapshot().Streams; got != (Streams{Paired: 1, Ambiguous: 1, MissingKey: 1}) {
		t.Fatal(got)
	}
}
