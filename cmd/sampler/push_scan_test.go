package main

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/towertail/sampler/internal/collect"
	"github.com/towertail/sampler/internal/daemon"
	"github.com/towertail/sampler/internal/proctree"
	"github.com/towertail/sampler/internal/push"
	"github.com/towertail/sampler/pkg/schema"
)

// asSampler makes the test binary act as the sampler. The push test
// starts the test binary as the scan subprocess.
const asSampler = "TOWERTAIL_TEST_AS_SAMPLER"

func TestMain(m *testing.M) {
	if os.Getenv(asSampler) == "1" {
		os.Exit(run(os.Args[1:], os.Stdout, os.Stderr))
	}
	home, err := os.MkdirTemp("", "agents-cache-")
	if err != nil {
		panic(err)
	}
	agentsCacheHome = func() daemon.Home { return daemon.NewHome(home) }
	nfsStateHome = func() daemon.Home { return daemon.NewHome(home) }
	panicReportDir = filepath.Join(home, "panics")
	if err := os.MkdirAll(panicReportDir, 0o755); err != nil {
		panic(err)
	}
	startNFSLog = func(context.Context, collect.NFSLogSink) (*collect.NFSLog, error) {
		return nil, errors.ErrUnsupported
	}
	readNFSLog = func(context.Context, time.Time, collect.NFSLogSink) (time.Time, error) {
		return time.Time{}, nil
	}
	code := m.Run()
	os.RemoveAll(home)
	os.Exit(code)
}

// TestPushRunsRealScan runs push mode against a fake server. The
// server queues one disk_scan job, and the real scan subcommand scans
// a temp folder.
func TestPushRunsRealScan(t *testing.T) {
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "big"), bytes.Repeat([]byte("a"), 20000), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Setenv(asSampler, "1")

	var (
		mu     sync.Mutex
		queued = true
		lines  []string
		result *schema.ScanResult
	)
	got := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		switch r.URL.Path {
		case "/v1/control/next":
			if !queued {
				w.WriteHeader(http.StatusNoContent)
				return
			}
			queued = false
			fmt.Fprintf(w, `{"id":"m1","kind":"disk_scan","payload":{"job_id":"j1","root":%q,"max_depth":2,"min_bytes":1000,"min_frac":0}}`, root)
		case "/v1/disk-scans/j1/progress":
			var l schema.ScanError
			_ = json.NewDecoder(r.Body).Decode(&l)
			lines = append(lines, l.T+" "+l.Message)
			io.WriteString(w, `{"cancel":false}`)
		case "/v1/disk-scans/j1/result":
			gz, err := gzip.NewReader(r.Body)
			if err != nil {
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			var res schema.ScanResult
			if err := json.NewDecoder(gz).Decode(&res); err != nil {
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			result = &res
			w.WriteHeader(http.StatusNoContent)
			close(got)
		}
	}))
	defer srv.Close()

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		_ = push.Run(ctx, push.Config{
			Endpoint: srv.URL, Token: "tok",
			Interval: time.Hour, Heartbeat: 10 * time.Millisecond,
			AllowDiskScan: true,
		}, func() schema.Sample { return schema.Sample{V: schema.SchemaVersion} }, io.Discard)
	}()
	select {
	case <-got:
	case <-time.After(30 * time.Second):
		mu.Lock()
		t.Fatalf("no result; lines = %v", lines)
	}
	cancel()
	<-done

	mu.Lock()
	defer mu.Unlock()
	if result.Files != 1 || result.ScannedBytes < 20000 {
		t.Errorf("result = %+v", result)
	}
	// With min_frac 0, the floor is min_bytes and not a fraction of the root.
	if l := result.Limits; l == nil || l.MaxDepth != 2 || l.MinBytes != 1000 {
		t.Errorf("limits = %+v, want depth 2 and 1000 bytes", l)
	}
	for _, l := range lines {
		if l != "progress " {
			t.Errorf("line %q", l)
		}
	}
}

// TestPushAgentDetailLive runs push mode against a fake server. The
// server queues one agent_detail job for the test process, and the real
// detail function answers it.
func TestPushAgentDetailLive(t *testing.T) {
	tbl, err := proctree.Read()
	if err != nil {
		t.Fatal(err)
	}
	me, ok := tbl.Get(int32(os.Getpid()))
	if !ok {
		t.Fatal("the test process is not in the table")
	}
	start := proctree.FormatStart(me.StartMS)

	var (
		mu     sync.Mutex
		queued = true
		detail *schema.AgentDetail
	)
	got := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		switch r.URL.Path {
		case "/v1/control/next":
			if !queued {
				w.WriteHeader(http.StatusNoContent)
				return
			}
			queued = false
			fmt.Fprintf(w, `{"id":"m1","kind":"agent_detail","payload":{"job_id":"j1","pid":%d,"start_ts":%q}}`, os.Getpid(), start)
		case "/v1/agents/j1/detail":
			gz, err := gzip.NewReader(r.Body)
			if err != nil {
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			var d schema.AgentDetail
			if err := json.NewDecoder(gz).Decode(&d); err != nil {
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			detail = &d
			w.WriteHeader(http.StatusNoContent)
			close(got)
		}
	}))
	defer srv.Close()

	ag := newAgentState(true, false)
	defer ag.close()
	sw := newProcCwdSwitch(true, nil, io.Discard)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		_ = push.Run(ctx, push.Config{
			Endpoint: srv.URL, Token: "tok",
			Interval: time.Hour, Heartbeat: 10 * time.Millisecond,
			AgentDetail: ag.detailFn(sw),
		}, func() schema.Sample { return schema.Sample{V: schema.SchemaVersion} }, io.Discard)
	}()
	select {
	case <-got:
	case <-time.After(30 * time.Second):
		t.Fatal("no detail result")
	}
	cancel()
	<-done

	mu.Lock()
	defer mu.Unlock()
	if detail.Error != "" || detail.PID != int32(os.Getpid()) || detail.StartTS != start {
		t.Errorf("detail = %+v", detail)
	}
	if len(detail.Tree) == 0 || detail.Tree[0].PID != int32(os.Getpid()) || len(detail.Chain) == 0 {
		t.Errorf("chain = %d rows, tree = %+v", len(detail.Chain), detail.Tree)
	}
}
