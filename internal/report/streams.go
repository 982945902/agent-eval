package report

import "agent-eval/internal/model"

// A successful HTTP handshake is not evidence that the model stream finished.
// Count pairs only within the same instance and active configuration. Multiple
// observations of either phase with different event IDs are ambiguous.
type Streams struct {
	Paired         int `json:"paired"`
	FailedAfter200 int `json:"failed_after_200"`
	Unpaired       int `json:"unpaired"`
	Ambiguous      int `json:"ambiguous"`
	MissingKey     int `json:"missing_key"`
}

type streamKey struct{ instance, config, request string }
type phases struct {
	http, outcome string
	ambiguous     bool
}
type streamIndex struct {
	counts   Streams
	observed map[streamKey]phases
}

func (p phases) count(s *Streams, n int) {
	switch {
	case p.ambiguous:
		s.Ambiguous += n
	case p.http == "" || p.outcome == "":
		s.Unpaired += n
	default:
		s.Paired += n
		if p.http == "http_200" && p.outcome == "failed" {
			s.FailedAfter200 += n
		}
	}
}

func (idx *streamIndex) add(e model.Event) {
	d := e.Data
	if e.Name != "foldport.provider_call" || (d.Operation != "relay" && d.Operation != "responses") {
		return
	}
	for _, id := range []string{e.InstanceID, e.ConfigHash, d.RequestID} {
		if id == "" || id == "unknown" {
			idx.counts.MissingKey++
			return
		}
	}
	if idx.observed == nil {
		idx.observed = make(map[streamKey]phases)
	}
	k := streamKey{e.InstanceID, e.ConfigHash, d.RequestID}
	p, ok := idx.observed[k]
	if ok {
		p.count(&idx.counts, -1)
	}
	phase := &p.http
	if d.Operation == "responses" {
		phase = &p.outcome
	}
	if *phase != "" {
		p.ambiguous = true
	}
	*phase = d.Result
	idx.observed[k] = p
	p.count(&idx.counts, 1)
}
