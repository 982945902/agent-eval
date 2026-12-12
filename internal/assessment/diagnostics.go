package assessment

import (
	"cmp"
	"slices"
	"strings"

	"agent-eval/internal/model"
)

// Component keeps the sidecar and native streams separate. The unprefixed
// coverage and build fields describe only the native stream.
type Component struct {
	Name string `json:"name"`

	Native               int     `json:"native"`
	WithVersion          int     `json:"with_version"`
	WithConfig           int     `json:"with_config"`
	WithInstance         int     `json:"with_instance"`
	WithRun              int     `json:"with_run"`
	Linked               int     `json:"linked"`
	FirstNative          int64   `json:"first_native"`
	LastNative           int64   `json:"last_native"`
	Versions             []Build `json:"versions"`
	NativeTypes          int     `json:"native_types"`
	NativeNameMismatches int     `json:"native_name_mismatches"`

	Adapter               int     `json:"adapter"`
	AdapterWithVersion    int     `json:"adapter_with_version"`
	AdapterWithConfig     int     `json:"adapter_with_config"`
	AdapterWithInstance   int     `json:"adapter_with_instance"`
	AdapterWithRun        int     `json:"adapter_with_run"`
	AdapterLinked         int     `json:"adapter_linked"`
	FirstAdapter          int64   `json:"first_adapter"`
	LastAdapter           int64   `json:"last_adapter"`
	AdapterVersions       []Build `json:"adapter_versions"`
	AdapterTypes          int     `json:"adapter_types"`
	AdapterNameMismatches int     `json:"adapter_name_mismatches"`
}

// Build records the reported pair, keeping absent and explicit "unknown"
// values distinct. First and Last are event times in Unix milliseconds.
type Build struct {
	Version string `json:"version"`
	Config  string `json:"config"`
	Count   int    `json:"count"`
	First   int64  `json:"first"`
	Last    int64  `json:"last"`
}

// Usage counts Magpie requests independently of OMP's model requests.
type Usage struct {
	Requests      int   `json:"requests"`
	Missing       int   `json:"missing"`
	InputSamples  int   `json:"input_samples"`
	OutputSamples int   `json:"output_samples"`
	Input         int64 `json:"input"`
	Output        int64 `json:"output"`
	CacheRead     int64 `json:"cache_read"`
	CacheWrite    int64 `json:"cache_write"`
	Excluded      int   `json:"excluded"`
}

var diagnosticNames = [...]string{"jev", "foldport", "intercom"}

type Diagnostics struct {
	sources [len(diagnosticNames)]struct{ native, adapter diagnosticSource }
	usage   Usage
}

type diagnosticBuild struct{ version, config string }
type diagnosticRun struct{ session, run string }

type diagnosticSource struct {
	count, withVersion, withConfig, withInstance, withRun int
	first, last                                           int64
	mismatches                                            int
	names                                                 map[string]struct{}
	builds                                                map[diagnosticBuild]*Build
	runs                                                  map[diagnosticRun]int
}

func (d *Diagnostics) Add(row model.Row) {
	e := row.Event
	if !e.Supported() {
		return
	}
	if e.Source == "magpie" && e.Name == "magpie.usage" {
		d.usage.add(e.Data)
		return
	}
	component, native := strings.CutSuffix(e.Source, ".native")
	for i, name := range diagnosticNames {
		if component != name {
			continue
		}
		s := &d.sources[i].adapter
		if native {
			s = &d.sources[i].native
		}
		s.add(e, component, native)
		return
	}
}

func diagnosticKnown(value string) bool {
	return value != "" && !strings.EqualFold(value, "unknown")
}

func (s *diagnosticSource) add(e model.Event, component string, native bool) {
	at := e.At.UnixMilli()
	if s.count == 0 {
		s.first, s.last = at, at
		s.names = make(map[string]struct{})
		s.builds = make(map[diagnosticBuild]*Build)
	}
	s.count++
	s.first, s.last = min(s.first, at), max(s.last, at)
	if e.Name != "" {
		s.names[e.Name] = struct{}{}
	}
	// An unexpected name is evidence about this source, not a reason to
	// move its event to another component. Native SDKs allow experimental.*.
	prefix, suffix, _ := strings.Cut(e.Name, ".")
	if suffix == "" || (prefix != component && !(native && prefix == "experimental")) {
		s.mismatches++
	}
	if diagnosticKnown(e.Version) {
		s.withVersion++
	}
	if diagnosticKnown(e.ConfigHash) {
		s.withConfig++
	}
	if diagnosticKnown(e.InstanceID) {
		s.withInstance++
	}
	if diagnosticKnown(e.RunID) {
		s.withRun++
		if s.runs == nil {
			s.runs = make(map[diagnosticRun]int)
		}
		s.runs[diagnosticRun{e.SessionID, e.RunID}]++
	}
	key := diagnosticBuild{e.Version, e.ConfigHash}
	b := s.builds[key]
	if b == nil {
		b = &Build{Version: e.Version, Config: e.ConfigHash, First: at, Last: at}
		s.builds[key] = b
	}
	b.Count++
	b.First, b.Last = min(b.First, at), max(b.Last, at)
}

func (s *diagnosticSource) versions() []Build {
	out := make([]Build, 0, len(s.builds))
	for _, b := range s.builds {
		out = append(out, *b)
	}
	slices.SortFunc(out, func(a, b Build) int {
		if order := cmp.Compare(b.Last, a.Last); order != 0 {
			return order
		}
		if order := cmp.Compare(a.Version, b.Version); order != 0 {
			return order
		}
		return cmp.Compare(a.Config, b.Config)
	})
	return out
}

// Resolve explicit IDs against the current OMP snapshot, not insertion order:
// the matching OMP event may have been replayed after the component event.
func (s *diagnosticSource) linked(matches func(session, run string) bool) int {
	n := 0
	if matches != nil {
		for key, count := range s.runs {
			if matches(key.session, key.run) {
				n += count
			}
		}
	}
	return n
}

func (d *Diagnostics) List(linked func(session, run string) bool) []Component {
	out := make([]Component, len(d.sources))
	for i, name := range diagnosticNames {
		n, a := &d.sources[i].native, &d.sources[i].adapter
		out[i] = Component{
			Name:   name,
			Native: n.count, WithVersion: n.withVersion, WithConfig: n.withConfig,
			WithInstance: n.withInstance, WithRun: n.withRun, Linked: n.linked(linked),
			FirstNative: n.first, LastNative: n.last, Versions: n.versions(),
			NativeTypes: len(n.names), NativeNameMismatches: n.mismatches,
			Adapter: a.count, AdapterWithVersion: a.withVersion, AdapterWithConfig: a.withConfig,
			AdapterWithInstance: a.withInstance, AdapterWithRun: a.withRun, AdapterLinked: a.linked(linked),
			FirstAdapter: a.first, LastAdapter: a.last, AdapterVersions: a.versions(),
			AdapterTypes: len(a.names), AdapterNameMismatches: a.mismatches,
		}
	}
	return out
}

func (d *Diagnostics) Usage() Usage { return d.usage }

func (u *Usage) add(data model.Data) {
	switch data.Purpose {
	case "composer-prediction", "recap", "task-completion-probe":
		u.Excluded++
		return
	}
	u.Requests++
	if data.Input == nil || data.Output == nil {
		u.Missing++
	}
	// A partial response still contributes its observed counters.
	if data.Input != nil {
		u.InputSamples++
		u.Input += *data.Input
	}
	if data.Output != nil {
		u.OutputSamples++
		u.Output += *data.Output
	}
	if data.CacheRead != nil {
		u.CacheRead += *data.CacheRead
	}
	if data.CacheWrite != nil {
		u.CacheWrite += *data.CacheWrite
	}
}
