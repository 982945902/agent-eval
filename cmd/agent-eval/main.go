package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"
	"time"

	"agent-eval/internal/journal"
	"agent-eval/internal/report"
	"agent-eval/internal/web"
)

const usage = `agent-eval: local, read-only evaluation of agent-telemetry replay

  sync                                  append new telemetry to Eval's own journal
  report  [--through N]                 offline tasks, executions and shadow sources
  health  [--through N] [--after N]    auxiliary health and local wave alerts after cursor
  compare [--through N]                 evidence-v1 vs test-reference-v1 on one snapshot
  check   [--through N] [--max-lost 0]  exit 1 if more tasks lose coverage; 2 on missing data
  serve   [--port 17322]                dashboard and JSON API, sync every 15 seconds

All commands take --db PATH. Omit --through for the last locally synchronized
snapshot. A reference is not a passing test. A finished run is not an acceptance.`

var errLost = errors.New("evidence coverage loss exceeds --max-lost")

func main() {
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	err := run(ctx, os.Args[1:], os.Stdout, os.Stderr)
	cancel()
	if err == nil || errors.Is(err, flag.ErrHelp) {
		return
	}
	fmt.Fprintln(os.Stderr, "agent-eval:", err)
	if errors.Is(err, errLost) {
		os.Exit(1)
	}
	os.Exit(2)
}
func run(ctx context.Context, args []string, out, errOut io.Writer) error {
	if len(args) == 0 || args[0] == "help" || args[0] == "-h" || args[0] == "--help" {
		_, err := fmt.Fprintln(out, usage)
		return err
	}
	name := args[0]
	f := flag.NewFlagSet(name, flag.ContinueOnError)
	f.SetOutput(errOut)
	home, err := os.UserHomeDir()
	if err != nil {
		return err
	}
	dbPath := f.String("db", filepath.Join(home, ".local", "share", "agent-eval", "eval.sqlite"), "private Eval journal, not the collector database")
	var port, limit int
	var through, after int64
	switch name {
	case "serve":
		f.IntVar(&port, "port", 17322, "loopback port")
	case "sync":
	case "check", "report", "compare", "health":
		f.Int64Var(&through, "through", 0, "inclusive local journal sequence, defaults to latest")
		if name == "check" {
			f.IntVar(&limit, "max-lost", 0, "allowed tasks losing evidence coverage")
		}
		if name == "health" {
			f.Int64Var(&after, "after", 0, "only include alerts after this local journal sequence")
		}
	default:
		return errors.New(usage)
	}
	if err := f.Parse(args[1:]); err != nil {
		return err
	}
	if f.NArg() != 0 || *dbPath == "" || limit < 0 || through < 0 || name == "serve" && (port < 1 || port > 65535) {
		return errors.New("invalid command arguments")
	}
	db, err := journal.Open(*dbPath)
	if err != nil {
		return err
	}
	defer db.Close()
	enc := json.NewEncoder(out)
	if name == "serve" {
		return web.Serve(ctx, db, port)
	}
	if name == "sync" {
		ctx, cancel := context.WithTimeout(ctx, time.Minute)
		defer cancel()
		end, err := db.Sync(ctx)
		if err != nil {
			return err
		}
		return enc.Encode(map[string]int64{"through": end})
	}
	if name == "health" {
		snapshot, err := report.FrozenHealth(ctx, db, through, after)
		if err != nil {
			return err
		}
		return enc.Encode(snapshot)
	}
	snapshot, err := report.Frozen(ctx, db, through)
	if err != nil {
		return err
	}
	if name == "report" {
		return enc.Encode(snapshot)
	}
	if err := enc.Encode(snapshot.Comparison); err != nil {
		return err
	}
	if name == "check" {
		if snapshot.Comparison.Eligible == 0 {
			return errors.New("no done tasks to evaluate")
		}
		if snapshot.Unsupported > 0 {
			return errors.New("unsupported schema; results are incomplete")
		}
		if snapshot.Comparison.Lost > limit {
			return errLost
		}
	}
	return nil
}
