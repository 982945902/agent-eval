package assessment

import (
	"cmp"
	"slices"
	"strconv"
	"strings"

	"agent-eval/internal/model"
)

const healthThreshold = 2

type healthOutcome string

const (
	healthUnknown  healthOutcome = "unknown"
	healthSuccess  healthOutcome = "success"
	healthEmpty    healthOutcome = "empty_success"
	healthFallback healthOutcome = "fallback"
	healthFailure  healthOutcome = "failure"
)

type CapabilityHealth struct {
	Source             string        `json:"source"`
	Operation          string        `json:"operation"`
	Success            int           `json:"success"`
	EmptySuccess       int           `json:"empty_success"`
	Fallback           int           `json:"fallback"`
	Failure            int           `json:"failure"`
	Unknown            int           `json:"unknown"`
	LastOutcome        healthOutcome `json:"last_outcome"`
	LastSeq            int64         `json:"last_seq"`
	State              string        `json:"state"`
	Wave               int64         `json:"wave,omitempty"`
	AdverseStreak      int           `json:"adverse_streak"`
	FailureStreak      int           `json:"failure_streak"`
	LastRecoverySeq    int64         `json:"last_recovery_seq,omitempty"`
}

type HealthAlert struct {
	Source    string        `json:"source"`
	Operation string        `json:"operation"`
	Kind      string        `json:"kind"`
	Wave      int64         `json:"wave"`
	Seq       int64         `json:"seq"`
	Outcome   healthOutcome `json:"outcome"`
}

type HealthReport struct {
	Through         int64              `json:"through"`
	AlertsAfter     int64              `json:"alerts_after"`
	AlertThreshold  int                `json:"alert_threshold"`
	Unsupported     int64              `json:"unsupported"`
	Capabilities    []CapabilityHealth `json:"capabilities"`
	Alerts          []HealthAlert      `json:"alerts"`
}

type capabilityKey struct{ source, operation string }

// Health consumes the journal in sequence order. Alert history can be filtered
// by cursor while every preceding observation still contributes to the state.
type Health struct {
	capabilities map[capabilityKey]*CapabilityHealth
	alerts       []HealthAlert
	unsupported  int64
	alertsAfter  int64
}

func NewHealth(alertsAfter int64) *Health { return &Health{alertsAfter: alertsAfter} }

func (h *Health) Add(row model.Row) {
	e := row.Event
	if !e.Supported() {
		h.unsupported++
		return
	}
	operation, outcome := capabilityOutcome(e)
	if operation == "" {
		return
	}
	if h.capabilities == nil {
		h.capabilities = make(map[capabilityKey]*CapabilityHealth)
	}
	key := capabilityKey{e.Source, operation}
	c := h.capabilities[key]
	if c == nil {
		c = &CapabilityHealth{Source: e.Source, Operation: operation, State: "unknown"}
		h.capabilities[key] = c
	}
	c.LastSeq, c.LastOutcome = row.Seq, outcome
	switch outcome {
	case healthUnknown:
		c.Unknown++
	case healthSuccess, healthEmpty:
		if outcome == healthEmpty {
			c.EmptySuccess++
		} else {
			c.Success++
		}
		if c.AdverseStreak >= healthThreshold {
			h.alert(c, "recovered", row.Seq)
			c.LastRecoverySeq = row.Seq
		}
		c.State, c.Wave, c.AdverseStreak, c.FailureStreak = "healthy", 0, 0, 0
	case healthFallback, healthFailure:
		if outcome == healthFailure {
			c.Failure++
			c.FailureStreak++
		} else {
			c.Fallback++
			c.FailureStreak = 0
		}
		if c.AdverseStreak == 0 {
			c.Wave = row.Seq
		}
		c.AdverseStreak++
		c.State = "suspect"
		if c.AdverseStreak >= healthThreshold {
			c.State = "degraded"
		}
		if c.FailureStreak >= healthThreshold {
			c.State = "failing"
		}
		if c.AdverseStreak == healthThreshold {
			h.alert(c, c.State, row.Seq)
		}
	}
}

func (h *Health) alert(c *CapabilityHealth, kind string, seq int64) {
	if seq > h.alertsAfter {
		h.alerts = append(h.alerts, HealthAlert{c.Source, c.Operation, kind, c.Wave, seq, c.LastOutcome})
	}
}

func (h *Health) Snapshot(through int64) HealthReport {
	result := HealthReport{
		Through: through, AlertsAfter: h.alertsAfter, AlertThreshold: healthThreshold, Unsupported: h.unsupported,
		Capabilities: make([]CapabilityHealth, 0, len(h.capabilities)),
		Alerts: append([]HealthAlert{}, h.alerts...),
	}
	for _, c := range h.capabilities {
		result.Capabilities = append(result.Capabilities, *c)
	}
	slices.SortFunc(result.Capabilities, func(a, b CapabilityHealth) int {
		if order := cmp.Compare(a.Source, b.Source); order != 0 {
			return order
		}
		return cmp.Compare(a.Operation, b.Operation)
	})
	return result
}

func capabilityOutcome(e model.Event) (string, healthOutcome) {
	d := e.Data
	switch e.Source {
	case "jev", "jev.native":
		if e.Name == "jev.call" && d.Operation != "" {
			if d.OK == nil {
				return d.Operation, healthUnknown
			}
			if *d.OK {
				return d.Operation, healthSuccess
			}
			return d.Operation, healthFailure
		}
	case "foldport", "foldport.native":
		if e.Name == "foldport.provider_call" && d.Operation != "" {
			return d.Operation, foldportOutcome(d.Operation, d.Result)
		}
	case "intercom", "intercom.native":
		switch e.Name {
		case "intercom.delivery":
			switch d.State {
			case "queued", "adapter_received":
				return "", healthUnknown
			case "host_accepted":
				return "delivery", healthSuccess
			case "rejected", "expired":
				return "delivery", healthFailure
			default:
				return "delivery", healthUnknown
			}
		case "intercom.ask":
			switch d.State {
			case "waiting":
				return "", healthUnknown
			case "replied":
				return "ask", healthSuccess
			case "timed_out":
				return "ask", healthFailure
			default:
				return "ask", healthUnknown
			}
		}
	case "magpie":
		if e.Name == "magpie.usage" {
			// This is HTTP-level health. A response can report usage without
			// proving the quality or completion of a model stream.
			switch d.Channel {
			case "advisor", "aux":
				return d.Channel + ".http", httpHealth(string(d.Status))
			case "side":
				switch d.Purpose {
				case "composer-prediction", "recap", "task-completion-probe", "other":
					return "side." + d.Purpose + ".http", httpHealth(string(d.Status))
				default:
					return "side.unknown.http", httpHealth(string(d.Status))
				}
			}
		}
	}
	return "", healthUnknown
}

func foldportOutcome(operation, result string) healthOutcome {
	switch operation {
	case "relay":
		if result == "transport_error" {
			return healthFailure
		}
		if status, ok := strings.CutPrefix(result, "http_"); ok {
			return httpHealth(status) // Headers only, separately from stream completion.
		}
	case "responses":
		switch result {
		case "completed":
			return healthSuccess
		case "failed":
			return healthFailure
		}
	case "history_summary", "tool_output_trim", "jev_first_view", "planner":
		switch result {
		case "generated", "trimmed", "ranges", "inline", "selected", "model":
			return healthSuccess
		case "original", "inline_fallback", "model-partial", "fallback":
			return healthFallback
		}
	}
	return healthUnknown
}

func httpHealth(status string) healthOutcome {
	if len(status) != 3 {
		return healthUnknown
	}
	code, err := strconv.Atoi(status)
	switch {
	case err != nil:
		return healthUnknown
	case code == 204 || code == 205:
		return healthEmpty
	case code >= 200 && code < 300:
		return healthSuccess
	case code >= 400 && code < 600:
		return healthFailure
	default:
		return healthUnknown
	}
}
