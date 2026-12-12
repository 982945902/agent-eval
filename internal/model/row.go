// Package model defines the subset of the public v1 replay format used by Eval.
// Keep the source field names explicit. Never persist unrestricted attributes.
package model

import (
	"encoding/json"
	"strings"
	"time"
)

type Row struct {
	Seq   int64 `json:"seq"`
	Event Event `json:"event"`
}

type Event struct {
	Source     string    `json:"source"`
	ID         string    `json:"id"`
	Name       string    `json:"name"`
	Schema     string    `json:"schema"`
	At         time.Time `json:"at"`
	Scope      string    `json:"scope,omitempty"`
	SessionID  string    `json:"session_id,omitempty"`
	RunID      string    `json:"run_id,omitempty"`
	Version    string    `json:"version,omitempty"`
	InstanceID string    `json:"instance_id,omitempty"`
	ConfigHash string    `json:"config_hash,omitempty"`
	Data       Data      `json:"data"`
}

func (e Event) Supported() bool { return strings.HasPrefix(e.Schema, "1.") }

// Magpie uses an HTTP number, OMP uses a lifecycle string.
type Status string

func (s *Status) UnmarshalJSON(raw []byte) error {
	if len(raw) > 0 && raw[0] == '"' {
		return json.Unmarshal(raw, (*string)(s))
	}
	var code json.Number
	if err := json.Unmarshal(raw, &code); err != nil {
		return err
	}
	*s = Status(code.String())
	return nil
}

type Loop struct {
	Progress *bool `json:"progress,omitempty"`
	Judged   *bool `json:"judged,omitempty"`
	Blocked  *bool `json:"blocked,omitempty"`
}

type Data struct {
	Loop
	IssueUID      string `json:"issue_uid,omitempty"`
	Reason        string `json:"reason,omitempty"`
	EvidenceCount int64  `json:"evidence_count,omitempty"`
	TestCount     int64  `json:"test_count,omitempty"`
	CommitCount   int64  `json:"commit_count,omitempty"`
	Rating        string `json:"rating,omitempty"`
	ReceiptID     string `json:"receipt_id,omitempty"`
	Kind          string `json:"kind,omitempty"`
	Rule          string `json:"rule,omitempty"`
	Phase         string `json:"phase,omitempty"`
	TaskID        string `json:"task_id,omitempty"`
	State         string `json:"state,omitempty"`
	Status        Status `json:"status,omitempty"`
	OK            *bool  `json:"ok,omitempty"`
	DurationMS    int64  `json:"duration_ms,omitempty"`
	Tool          string `json:"tool,omitempty"`
	Model         string `json:"model,omitempty"`
	Children      int64  `json:"children,omitempty"`
	Input         *int64 `json:"input_tokens,omitempty"`
	Output        *int64 `json:"output_tokens,omitempty"`
	CacheRead     *int64 `json:"cache_read,omitempty"`
	CacheWrite    *int64 `json:"cache_write,omitempty"`
	Channel       string `json:"channel,omitempty"`
	Purpose       string `json:"purpose,omitempty"`
	Operation     string `json:"operation,omitempty"`
	Result        string `json:"result,omitempty"`
	RequestID     string `json:"request_id,omitempty"`
	DeliveryID    string `json:"delivery_id,omitempty"`
	MessageID     string `json:"message_id,omitempty"`
}
