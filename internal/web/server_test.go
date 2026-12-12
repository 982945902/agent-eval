package web

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"agent-eval/internal/assessment"
	"agent-eval/internal/journal"
	"agent-eval/internal/report"
)

func request(s *server, method, path string) *httptest.ResponseRecorder {
	rec := httptest.NewRecorder()
	s.ServeHTTP(rec, httptest.NewRequest(method, "http://127.0.0.1:17322"+path, nil))
	return rec
}

func TestStaleReportKeepsFrozenDenominator(t *testing.T) {
	db, err := journal.Open(filepath.Join(t.TempDir(), "eval.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	s := &server{db: db, kata: "http://127.0.0.1:4321/kata?issue="}
	last := time.Unix(1720000000, 0).UTC()
	rep := &report.Report{Through: 15, Rows: 15, Comparison: report.Comparison{Through: 15, Eligible: 2, Lost: 1, Baseline: report.Rule{Name: report.EvidenceRule, Covered: 2}, Candidate: report.Rule{Name: report.TestRule, Covered: 1}}, Tasks: []report.Task{{UID: "review", State: "done", Evidence: 2, Seq: 14}, {UID: "covered", State: "done", Evidence: 1, Tests: 1, Seq: 15}}, Streams: report.Streams{Paired: 5, FailedAfter200: 1}}
	s.current.Store(&state{Through: 15, Snapshot: rep, LastSync: last})
	t.Setenv("PATH", t.TempDir())
	s.refresh(context.Background())
	health := request(s, "GET", "/health")
	var got state
	if health.Code != 503 || json.Unmarshal(health.Body.Bytes(), &got) != nil || got.Through != 15 || !got.Stale || !got.LastSync.Equal(last) {
		t.Fatal(health.Body.String())
	}
	body := request(s, "GET", "/?through=15&view=changed").Body.String()
	for _, fragment := range []string{"同步异常", "少覆盖 1 个", "显示 1 / 2", "50.0%", "http://127.0.0.1:4321/kata?issue=review#direct=1", "HTTP 200 后流失败 1 组", "完整报告 JSON"} {
		if !strings.Contains(body, fragment) {
			t.Errorf("missing %q in stale report", fragment)
		}
	}
	if strings.Contains(body, "?issue=covered") {
		t.Fatal("unchanged task returned by changed filter")
	}
	var comparison report.Comparison
	c := request(s, "GET", "/v1/compare?through=15")
	if c.Code != 200 || json.Unmarshal(c.Body.Bytes(), &comparison) != nil || comparison.Lost != 1 || comparison.Eligible != 2 {
		t.Fatal(c.Body.String())
	}
}

func TestFeedbackFiltersKeepTheRunAndTaskVerdictsSeparate(t *testing.T) {
	s := &server{kata: "http://127.0.0.1:4321/kata?issue="}
	rep := &report.Report{Through: 18, Summary: report.Summary{Linked: 2, ViaReceipt: 1, Fail: 1},
		Tasks: []report.Task{
			{UID: "first", State: "done", Linked: true, Run: "run1", ReceiptSeq: 4, Feedback: "fail", FeedbackSeq: 9},
			{UID: "second", State: "done", Linked: true, Run: "run1"},
			{UID: "third", State: "done"},
			{UID: "open", State: "reopened"},
		},
		Runs:     []assessment.Run{{ID: "run1", Feedback: "pass", FeedbackSeq: 11}},
		Feedback: report.Feedback{RunPass: 1, Rework: 1, Observations: []report.Observation{{Seq: 7, Run: "run1", Phase: "during", Kind: "rework", Rule: "rework.v1"}}},
	}
	s.current.Store(&state{Through: 18, Snapshot: rep})
	for view, want := range map[string]string{"rated": "first", "linked": "first second", "unlinked": "third"} {
		rec := request(s, "GET", "/?through=18&view="+view)
		body := rec.Body.String()
		for _, name := range []string{"first", "second", "third", "open"} {
			if strings.Contains(body, "?issue="+name+"#direct=1") != strings.Contains(want, name) {
				t.Errorf("view %q incorrectly filtered %s", view, name)
			}
		}
		for _, text := range []string{"实战反馈", "返工 1", "rework.v1", "执行中", `href="#run-run1"`, "通过 · #11", "完整报告 JSON"} {
			if !strings.Contains(body, text) {
				t.Errorf("%s missing %s", view, text)
			}
		}
		if view == "rated" && (!strings.Contains(body, "回执 #4") || !strings.Contains(body, "未通过 · #9")) {
			t.Error("missing task receipt or revision verdict")
		}
	}
}

func TestNoImpliedSuccessOrSilentSnapshotFallback(t *testing.T) {
	s := &server{}
	s.current.Store(&state{Snapshot: &report.Report{}})
	body := request(s, "GET", "/").Body.String()
	if !strings.Contains(body, "尚无事件") || strings.Contains(body, "0.0%") || strings.Contains(body, "through=0") {
		t.Fatal("empty snapshot displayed as measurable")
	}
	for _, url := range []string{"/?through=0", "/v1/report?through=1", "/v1/compare?through=-1", "/?through=1&through=2", "/?view=unknown"} {
		if r := request(s, "GET", url); r.Code != 400 {
			t.Errorf("%s: %d", url, r.Code)
		}
	}
	if r := request(s, "POST", "/v1/report"); r.Code != 405 {
		t.Error(r.Code)
	}
}
