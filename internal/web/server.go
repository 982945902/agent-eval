// Package web serves a read-only dashboard. Only the background synchronizer
// invokes telemetry. Client requests can never mutate the journal.
package web

import (
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"html/template"
	"log"
	"net"
	"net/http"
	"net/url"
	"os/exec"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"agent-eval/internal/journal"
	"agent-eval/internal/report"
)

//go:embed index.html
var markup string

//go:embed style.css
var css string

type state struct {
	Snapshot *report.Report `json:"-"`
	Through  int64          `json:"through"`
	LastSync time.Time      `json:"last_sync"`
	Stale    bool           `json:"stale"`
}

type server struct {
	db      *journal.Store
	current atomic.Pointer[state]
	accum   report.Accumulator
	kata    string
}

// Refresh is single-writer. Concurrent page readers retain the previous
// immutable result, including when the upstream replay is unavailable.
func (s *server) refresh(ctx context.Context) {
	ctx, cancel := context.WithTimeout(ctx, time.Minute)
	defer cancel()
	prev := s.current.Load()
	next := *prev
	head, err := s.db.Sync(ctx)
	if err == nil && head != prev.Through {
		var snapshot *report.Report
		snapshot, err = s.accum.Advance(ctx, s.db, head)
		if err == nil {
			next.Snapshot = snapshot
			next.Through = head
		}
	}
	next.Stale = err != nil
	if err == nil {
		next.LastSync = time.Now().UTC()
	} else if !prev.Stale || prev.LastSync.IsZero() {
		log.Printf("sync failed, retaining #%d: %v", prev.Through, err)
	}
	s.current.Store(&next)
}

// Kata's UI address is dynamic. Resolve it from the selected local daemon
// without reading issue titles, bodies or comments into an Eval snapshot.
func kataUI(ctx context.Context) string {
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	b, err := exec.CommandContext(ctx, "kata", "daemon", "status", "--json").Output()
	if err != nil {
		return ""
	}
	var status struct {
		Selected struct {
			PID int `json:"pid"`
		} `json:"selected"`
		Daemons []struct {
			PID int    `json:"pid"`
			URL string `json:"web_url"`
		} `json:"daemons"`
	}
	if json.Unmarshal(b, &status) != nil {
		return ""
	}
	for _, d := range status.Daemons {
		u, err := url.Parse(d.URL)
		if d.PID != 0 && d.PID == status.Selected.PID && err == nil && u.Scheme == "http" && u.Hostname() == "127.0.0.1" && u.User == nil && u.Port() != "" {
			return "http://" + u.Host + "/kata?issue="
		}
	}
	return ""
}

func Serve(ctx context.Context, db *journal.Store, port int) error {
	s := &server{db: db, kata: kataUI(ctx)}
	head, err := db.Head(ctx)
	if err != nil {
		return err
	}
	prior, err := s.accum.Advance(ctx, db, head)
	if err != nil {
		return err
	}
	s.current.Store(&state{Snapshot: prior, Through: head, Stale: true})
	ln, err := net.Listen("tcp4", "127.0.0.1:"+strconv.Itoa(port))
	if err != nil {
		return err
	}
	srv := &http.Server{Handler: s, ReadHeaderTimeout: 4 * time.Second, WriteTimeout: 30 * time.Second, IdleTimeout: 30 * time.Second}
	stopped := make(chan error, 1)
	go func() { stopped <- srv.Serve(ln) }()
	ticker := time.NewTicker(15 * time.Second)
	defer ticker.Stop()
	for {
		s.refresh(ctx)
		select {
		case err := <-stopped:
			return err
		case <-ctx.Done():
			stop, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			return srv.Shutdown(stop)
		case <-ticker.C:
		}
	}
}

func (s *server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Referrer-Policy", "no-referrer")
	w.Header().Set("Content-Security-Policy", "default-src 'none'; style-src 'self'; base-uri 'none'; form-action 'self'; frame-ancestors 'none'")
	host, _, _ := net.SplitHostPort(r.Host)
	if host != "127.0.0.1" && host != "localhost" {
		http.Error(w, "local only", 403)
		return
	}
	if r.Method != "GET" && r.Method != "HEAD" {
		w.Header().Set("Allow", "GET, HEAD")
		http.Error(w, "read only", 405)
		return
	}
	current := s.current.Load()
	switch r.URL.Path {
	case "/health":
		w.Header().Set("Content-Type", "application/json")
		if current.Stale {
			w.WriteHeader(503)
		}
		json.NewEncoder(w).Encode(current)
		return
	case "/style.css":
		w.Header().Set("Content-Type", "text/css; charset=utf-8")
		fmt.Fprint(w, css)
		return
	case "/favicon.ico":
		w.WriteHeader(204)
		return
	case "/", "/v1/report", "/v1/compare":
	default:
		http.NotFound(w, r)
		return
	}
	query, err := url.ParseQuery(r.URL.RawQuery)
	if err != nil || len(query["through"]) > 1 {
		http.Error(w, "invalid snapshot query", 400)
		return
	}
	rep := current.Snapshot
	frozen := query.Has("through")
	if frozen {
		end, err := strconv.ParseInt(query.Get("through"), 10, 64)
		if err != nil || end < 1 || end > current.Through {
			http.Error(w, "请选择已同步的事件序号", 400)
			return
		}
		if end != current.Through {
			rep, err = report.Frozen(r.Context(), s.db, end)
			if errors.Is(err, report.ErrBoundary) {
				http.Error(w, "没有该事件序号", 400)
				return
			}
			if err != nil {
				http.Error(w, "快照暂不可用", 503)
				return
			}
		}
	}
	if r.URL.Path != "/" {
		w.Header().Set("Content-Type", "application/json")
		if r.URL.Path == "/v1/compare" {
			json.NewEncoder(w).Encode(rep.Comparison)
		} else {
			json.NewEncoder(w).Encode(rep)
		}
		return
	}
	filter := query.Get("view")
	switch filter {
	case "", "changed", "done", "reopened", "other", "linked", "unlinked", "rated":
	default:
		http.Error(w, "未知筛选条件", 400)
		return
	}
	tasks := rep.Tasks
	if filter != "" {
		tasks = nil
		for _, t := range rep.Tasks {
			if t.State == filter || (filter == "changed" && t.Changed()) ||
				(filter == "linked" && t.Linked) || (filter == "unlinked" && t.State == "done" && !t.Linked) ||
				(filter == "rated" && t.Feedback != "") {
				tasks = append(tasks, t)
			}
		}
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	err = page.Execute(w, struct {
		*report.Report
		Health  *state
		Filter  string
		Visible []report.Task
		Frozen  bool
		Kata    string
	}{rep, current, filter, tasks, frozen, s.kata})
	if err != nil && r.Context().Err() == nil {
		log.Print("render: ", err)
	}
}

var page = template.Must(template.New("overview").Funcs(template.FuncMap{
	"pct": func(n, total int) string {
		if total == 0 {
			return "—"
		}
		return fmt.Sprintf("%.1f%%", 100*float64(n)/float64(total))
	},
	"dur": func(ms int64) string { return (time.Duration(ms) * time.Millisecond).Round(time.Millisecond).String() },
	"short": func(s string) string {
		if len(s) > 16 {
			return s[:6] + "…" + s[len(s)-8:]
		}
		return s
	},
	"number": func(x any) string {
		s := fmt.Sprint(x)
		var b strings.Builder
		for i, c := range s {
			if i > 0 && (len(s)-i)%3 == 0 {
				b.WriteByte(',')
			}
			b.WriteRune(c)
		}
		return b.String()
	},
	"count": func(a, b int) int { return a + b },
	"msec": func(t int64) string {
		if t <= 0 {
			return "—"
		}
		return time.UnixMilli(t).Local().Format("01-02 15:04:05")
	},
	"clock": func(t time.Time) string {
		if t.IsZero() {
			return "等待同步"
		}
		return t.Local().Format("01-02 15:04:05")
	},
}).Parse(markup))
