package assessment

import (
	"encoding/json"
	"slices"
	"testing"
	"time"

	"agent-eval/internal/model"
)

func TestDiagnosticsSeparatesSourcesAndResolvesExplicitRuns(t *testing.T) {
	var d Diagnostics
	add := func(source, name, version, config, session, run string, at int64) {
		d.Add(model.Row{Event: model.Event{
			Schema: "1.0", Source: source, Name: name, At: time.UnixMilli(at),
			Version: version, ConfigHash: config, SessionID: session, RunID: run,
		}})
	}
	add("jev", "jev.task", "sidecar", "a", "s", "r", 100)
	add("jev", "foldport.provider_call", "", "", "s", "", 110)
	add("jev.native", "jev.call", "v1", "a", "s", "r", 20)
	add("jev.native", "jev.call", "v1", "a", "s", "r", 0)
	add("jev.native", "jev.task", "v1", "b", "other", "r", 20)
	add("jev.native", "experimental.latency", "unknown", "", "s", "", 15)
	add("jev.native", "intercom.ask", "", "unknown", "s", "task-id", 10)
	add("other", "jev.call", "v1", "a", "s", "r", 120)
	add("jev.native.extra", "jev.task", "v1", "a", "s", "r", 130)

	before := d.List(nil)
	linked := func(session, run string) bool {
		if run == "" {
			t.Fatal("attempted a session-only link")
		}
		return session == "s" && run == "r"
	}
	list := d.List(linked)
	if len(list) != 3 || list[0].Name != "jev" || list[1].Name != "foldport" || list[2].Name != "intercom" {
		t.Fatalf("unexpected components: %+v", list)
	}
	if list[1].Adapter != 0 || list[2].Native != 0 {
		t.Fatal("event name overrode source")
	}
	j := list[0]
	if j.Adapter != 2 || j.AdapterTypes != 2 || j.AdapterNameMismatches != 1 || j.AdapterWithVersion != 1 || j.AdapterWithConfig != 1 || j.AdapterWithRun != 1 || j.AdapterLinked != 1 || j.FirstAdapter != 100 || j.LastAdapter != 110 {
		t.Fatalf("wrong adapter stats: %+v", j)
	}
	if j.Native != 5 || j.NativeTypes != 4 || j.NativeNameMismatches != 1 || j.WithVersion != 3 || j.WithConfig != 3 || j.WithRun != 4 || j.Linked != 2 || j.FirstNative != 0 || j.LastNative != 20 {
		t.Fatalf("wrong native stats: %+v", j)
	}
	want := []Build{
		{Version: "v1", Config: "a", Count: 2, First: 0, Last: 20},
		{Version: "v1", Config: "b", Count: 1, First: 20, Last: 20},
		{Version: "unknown", Count: 1, First: 15, Last: 15},
		{Config: "unknown", Count: 1, First: 10, Last: 10},
	}
	if !slices.Equal(j.Versions, want) {
		t.Fatalf("wrong version/config breakdown: %+v", j.Versions)
	}
	add("jev.native", "jev.call", "v1", "a", "s", "r", 150)
	add("jev", "jev.task", "sidecar", "a", "s", "r", 180)
	after := d.List(linked)[0]
	if before[0].Linked != 0 || !slices.Equal(before[0].Versions, want) || before[0].AdapterVersions[0].Last != 110 || after.Linked != 3 || after.AdapterLinked != 2 || after.Versions[0].Last != 150 || after.AdapterVersions[0].Last != 180 {
		t.Fatalf("snapshots crossed: before=%+v after=%+v", before[0], after)
	}
}

func TestDiagnosticsNativeMetadataIsNotSDKOrSessionCoverage(t *testing.T) {
	var d Diagnostics
	var row model.Row
	if err := json.Unmarshal([]byte(`{"event":{"schema":"1.0","source":"foldport.native","name":"experimental.foldport.cache","at":"2026-01-01T00:00:00Z","sdk_version":"2.1","session_id":"s","instance_id":"unknown"}}`), &row); err != nil {
		t.Fatal(err)
	}
	d.Add(row)
	row.Event.Name = "foldport.provider_call"
	row.Event.Version, row.Event.ConfigHash, row.Event.InstanceID = "v1", "cfg", "instance"
	d.Add(row)
	row.Event.Schema = "2.0"
	d.Add(row)
	f := d.List(func(session, run string) bool { return session == "s" })[1]
	if f.Native != 2 || f.NativeTypes != 2 || f.NativeNameMismatches != 0 || f.WithVersion != 1 || f.WithConfig != 1 || f.WithInstance != 1 || f.WithRun != 0 || f.Linked != 0 {
		t.Fatalf("inferred metadata or pairing: %+v", f)
	}
}

func TestDiagnosticsMagpieUsageKeepsPartialCounters(t *testing.T) {
	var d Diagnostics
	zero, input, output, read, write := int64(0), int64(10), int64(5), int64(3), int64(7)
	e := model.Event{Schema: "1.0", Source: "magpie", Name: "magpie.usage", Data: model.Data{
		Input: &input, Output: &output, CacheRead: &read, CacheWrite: &write,
	}}
	for _, p := range []string{"composer-prediction", "recap", "task-completion-probe", "business"} {
		e.Data.Purpose = p
		d.Add(model.Row{Event: e})
	}
	e.Data = model.Data{Input: &zero, Output: &zero}
	d.Add(model.Row{Event: e})
	e.Data = model.Data{Status: "503", Input: &input, CacheRead: &read}
	d.Add(model.Row{Event: e})
	e.Data = model.Data{Output: &output, CacheWrite: &write}
	d.Add(model.Row{Event: e})
	e.Data = model.Data{}
	d.Add(model.Row{Event: e})
	e.Schema = "2.0"
	d.Add(model.Row{Event: e})
	e.Schema, e.Source = "1.0", "omp"
	d.Add(model.Row{Event: e})
	e.Source, e.Name = "magpie", "model.request"
	d.Add(model.Row{Event: e})
	want := Usage{Requests: 5, Missing: 3, Excluded: 3, Input: 20, Output: 10, InputSamples: 3, OutputSamples: 3, CacheRead: 6, CacheWrite: 14}
	if got := d.Usage(); got != want {
		t.Fatalf("got %+v; want %+v", got, want)
	}
}
