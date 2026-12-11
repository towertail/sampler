package push

import (
	"compress/gzip"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/towertail/sampler/pkg/schema"
)

// cleanupServer is the control queue and the cleanup endpoints.
type cleanupServer struct {
	mu       sync.Mutex
	queue    []string
	reports  map[string]schema.CleanupReport
	policies []schema.CleanupPolicyReport
	polls    int
	errs     []string
}

func newCleanupServer(t *testing.T, queue ...string) (*cleanupServer, *httptest.Server) {
	t.Helper()
	s := &cleanupServer{queue: queue, reports: map[string]schema.CleanupReport{}}
	srv := httptest.NewServer(s)
	t.Cleanup(srv.Close)
	return s, srv
}

func (s *cleanupServer) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	defer s.mu.Unlock()
	decode := func(v any) bool {
		gz, err := gzip.NewReader(r.Body)
		if err == nil {
			err = json.NewDecoder(gz).Decode(v)
		}
		if err != nil {
			s.errs = append(s.errs, err.Error())
			w.WriteHeader(http.StatusBadRequest)
			return false
		}
		return true
	}
	switch {
	case r.URL.Path == "/v1/control/next":
		s.polls++
		if len(s.queue) == 0 {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		fmt.Fprint(w, s.queue[0])
		s.queue = s.queue[1:]
	case strings.HasPrefix(r.URL.Path, "/v1/cleanup-orders/") && strings.HasSuffix(r.URL.Path, "/report") && r.Method == http.MethodPut:
		var rep schema.CleanupReport
		if decode(&rep) {
			s.reports[strings.TrimSuffix(strings.TrimPrefix(r.URL.Path, "/v1/cleanup-orders/"), "/report")] = rep
			w.WriteHeader(http.StatusNoContent)
		}
	case r.URL.Path == "/v1/sampler/cleanup-policy" && r.Method == http.MethodPut:
		var rep schema.CleanupPolicyReport
		if decode(&rep) {
			s.policies = append(s.policies, rep)
			w.WriteHeader(http.StatusNoContent)
		}
	case r.URL.Path == "/v1/ingest/samples":
		w.WriteHeader(http.StatusAccepted)
	default:
		s.errs = append(s.errs, "unknown "+r.Method+" "+r.URL.Path)
		w.WriteHeader(http.StatusNotFound)
	}
}

func (s *cleanupServer) report(id string) (schema.CleanupReport, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	r, ok := s.reports[id]
	return r, ok
}

func cleanupMsg(id string) string {
	return fmt.Sprintf(`{"id":"m-%s","kind":"disk_cleanup","payload":{"order":{"v":1,"id":%q,"items":[]},"approvals":[]}}`, id, id)
}

func newCleanupPusher(t *testing.T, url string, fn CleanupFn, pol PolicyFn) (*pusher, *syncWriter) {
	t.Helper()
	stderr := &syncWriter{}
	p := newPusher(Config{
		Endpoint: url, Token: "tok", Buffer: 100, Interval: time.Hour, FlushInterval: time.Hour, BatchSize: 10, Heartbeat: 10 * time.Millisecond,
		Cleanup: fn, CleanupPolicy: pol,
	}, stderr)
	p.cleanups.results.backoff = time.Millisecond
	p.policy.results.backoff = time.Millisecond
	return p, stderr
}

func TestControlDiskCleanupNilRefuses(t *testing.T) {
	s, srv := newCleanupServer(t, cleanupMsg("o1"))
	p, stderr := newCleanupPusher(t, srv.URL, nil, nil)
	p.pollControl(context.Background())
	p.cleanups.Wait()
	rep, ok := s.report("o1")
	if !ok || rep.State != schema.CleanupRefused || rep.Code != schema.CleanupOff {
		t.Errorf("report = %+v, %v", rep, ok)
	}
	if !strings.Contains(stderr.String(), "cleanup is off") {
		t.Errorf("stderr = %q", stderr.String())
	}
}

func TestControlDiskCleanupRuns(t *testing.T) {
	s, srv := newCleanupServer(t, cleanupMsg("o1"))
	var got schema.DiskCleanupPayload
	fn := func(_ context.Context, pl schema.DiskCleanupPayload) schema.CleanupReport {
		got = pl
		return schema.CleanupReport{V: 1, OrderID: pl.Order.ID, State: schema.CleanupDone, FreedBytes: 42}
	}
	p, _ := newCleanupPusher(t, srv.URL, fn, nil)
	p.pollControl(context.Background())
	p.cleanups.Wait()
	rep, ok := s.report("o1")
	if !ok || rep.State != schema.CleanupDone || rep.FreedBytes != 42 || got.Order.ID != "o1" {
		t.Errorf("report = %+v, payload = %+v", rep, got)
	}
}

func TestControlDiskCleanupBusy(t *testing.T) {
	s, srv := newCleanupServer(t, cleanupMsg("o1"), cleanupMsg("o2"))
	var mu sync.Mutex
	release := make(chan struct{})
	started := make(chan struct{})
	// The fn refuses an order while one runs, as cleanup.Runner does.
	fn := func(_ context.Context, pl schema.DiskCleanupPayload) schema.CleanupReport {
		if !mu.TryLock() {
			return schema.CleanupReport{V: 1, OrderID: pl.Order.ID, State: schema.CleanupRefused, Code: schema.Busy}
		}
		defer mu.Unlock()
		close(started)
		<-release
		return schema.CleanupReport{V: 1, OrderID: pl.Order.ID, State: schema.CleanupDone}
	}
	p, _ := newCleanupPusher(t, srv.URL, fn, nil)
	p.pollControl(context.Background())
	<-started
	p.pollControl(context.Background())
	waitFor(t, "the busy report", func() bool { _, ok := s.report("o2"); return ok })
	if rep, _ := s.report("o2"); rep.Code != schema.Busy {
		t.Errorf("second report = %+v", rep)
	}
	close(release)
	p.cleanups.Wait()
	if rep, _ := s.report("o1"); rep.State != schema.CleanupDone {
		t.Errorf("first report = %+v", rep)
	}
}

func TestControlDiskCleanupBadPayload(t *testing.T) {
	_, srv := newCleanupServer(t, `{"id":"1","kind":"disk_cleanup","payload":{"order":{}}}`)
	p, stderr := newCleanupPusher(t, srv.URL, nil, nil)
	p.pollControl(context.Background())
	if !strings.Contains(stderr.String(), "no order id") {
		t.Errorf("stderr = %q", stderr.String())
	}
}

func TestPolicyReportSent(t *testing.T) {
	s, srv := newCleanupServer(t)
	var mu sync.Mutex
	enabled := false
	pol := func() schema.CleanupPolicyReport {
		mu.Lock()
		defer mu.Unlock()
		return schema.CleanupPolicyReport{V: 1, Enabled: enabled, OS: "linux"}
	}
	fn := func(context.Context, schema.DiskCleanupPayload) schema.CleanupReport { return schema.CleanupReport{} }
	p, _ := newCleanupPusher(t, srv.URL, fn, pol)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- p.run(ctx, func() schema.Sample { return schema.Sample{} }) }()
	count := func() int { s.mu.Lock(); defer s.mu.Unlock(); return len(s.policies) }
	waitFor(t, "the first policy", func() bool { return count() == 1 })
	waitFor(t, "some polls", func() bool { s.mu.Lock(); defer s.mu.Unlock(); return s.polls > 3 })
	if count() != 1 {
		t.Errorf("%d policies, want 1 while nothing changes", count())
	}
	mu.Lock()
	enabled = true
	mu.Unlock()
	waitFor(t, "the changed policy", func() bool { return count() == 2 })
	cancel()
	<-done
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.policies[0].Enabled || !s.policies[1].Enabled || len(s.errs) > 0 {
		t.Errorf("policies = %+v, errs = %v", s.policies, s.errs)
	}
}
