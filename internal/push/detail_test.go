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

	"github.com/towertail/sampler/internal/proctree"
	"github.com/towertail/sampler/pkg/schema"
)

// detailServer is the control queue and the agent detail endpoint.
type detailServer struct {
	mu     sync.Mutex
	queue  []string
	status []int
	puts   []string
	bodies []json.RawMessage
	polls  int
	errs   []string
}

func newDetailServer(t *testing.T, queue ...string) (*detailServer, *httptest.Server) {
	t.Helper()
	s := &detailServer{queue: queue}
	srv := httptest.NewServer(s)
	t.Cleanup(srv.Close)
	return s, srv
}

func (s *detailServer) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if r.Header.Get("Authorization") != "Bearer tok" {
		s.errs = append(s.errs, "auth "+r.URL.Path)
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
	case strings.HasPrefix(r.URL.Path, "/v1/agents/") && r.Method == http.MethodPut:
		s.puts = append(s.puts, r.URL.Path)
		if len(s.status) > 0 {
			st := s.status[0]
			s.status = s.status[1:]
			if st >= 300 {
				w.WriteHeader(st)
				return
			}
		}
		if r.Header.Get("Content-Encoding") != "gzip" || r.Header.Get("Content-Type") != "application/json" {
			s.errs = append(s.errs, "result headers")
		}
		gz, err := gzip.NewReader(r.Body)
		if err != nil {
			s.errs = append(s.errs, err.Error())
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		var raw json.RawMessage
		if err := json.NewDecoder(gz).Decode(&raw); err != nil {
			s.errs = append(s.errs, err.Error())
		}
		s.bodies = append(s.bodies, raw)
		w.WriteHeader(http.StatusNoContent)
	default:
		s.errs = append(s.errs, "unknown "+r.Method+" "+r.URL.Path)
		w.WriteHeader(http.StatusNotFound)
	}
}

func (s *detailServer) putCount() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.puts)
}

func (s *detailServer) check(t *testing.T) {
	t.Helper()
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.errs) > 0 {
		t.Errorf("server errors: %v", s.errs)
	}
}

func detailMsg(job string) string {
	return fmt.Sprintf(`{"id":"m-%s","kind":"agent_detail","payload":{"job_id":%q,"pid":77,"start_ts":"2026-01-02T03:04:05.000Z"}}`, job, job)
}

func newDetailPusher(t *testing.T, url string, fn AgentDetailFn) (*pusher, *syncWriter) {
	t.Helper()
	stderr := &syncWriter{}
	p := newPusher(Config{
		Endpoint: url, Token: "tok", Buffer: 100, Interval: time.Hour, FlushInterval: time.Hour, BatchSize: 10, Heartbeat: 10 * time.Millisecond,
		AgentDetail: fn,
	}, stderr)
	p.details.results.backoff = time.Millisecond
	return p, stderr
}

func okDetail(_ context.Context, pid int32, ts string) (schema.AgentDetail, error) {
	return schema.AgentDetail{V: schema.AgentDetailVersion, TS: ts, PID: pid, StartTS: ts, Chain: []schema.ProcSample{}, Tree: []schema.ProcSample{{PID: pid, Name: "x"}}}, nil
}

func TestDetailJob(t *testing.T) {
	s, srv := newDetailServer(t, detailMsg("j1"))
	p, _ := newDetailPusher(t, srv.URL, okDetail)
	p.pollControl(context.Background())
	p.details.Wait()

	if len(s.puts) != 1 || s.puts[0] != "/v1/agents/j1/detail" {
		t.Fatalf("puts = %v", s.puts)
	}
	var d schema.AgentDetail
	if err := json.Unmarshal(s.bodies[0], &d); err != nil {
		t.Fatal(err)
	}
	if d.PID != 77 || d.StartTS != "2026-01-02T03:04:05.000Z" || len(d.Tree) != 1 || d.Error != "" {
		t.Errorf("detail = %+v", d)
	}
	s.check(t)
}

func TestDetailOff(t *testing.T) {
	s, srv := newDetailServer(t, detailMsg("j1"))
	p, _ := newDetailPusher(t, srv.URL, nil)
	p.pollControl(context.Background())
	p.details.Wait()

	if len(s.bodies) != 1 {
		t.Fatalf("puts = %v", s.puts)
	}
	var d struct{ Error string }
	_ = json.Unmarshal(s.bodies[0], &d)
	if d.Error != msgDetailOff {
		t.Errorf("body = %s", s.bodies[0])
	}
	s.check(t)
}

func TestDetailBusy(t *testing.T) {
	s, srv := newDetailServer(t, detailMsg("j1"), detailMsg("j2"))
	release := make(chan struct{})
	started := make(chan struct{})
	fn := func(ctx context.Context, pid int32, ts string) (schema.AgentDetail, error) {
		close(started)
		<-release
		return okDetail(ctx, pid, ts)
	}
	p, _ := newDetailPusher(t, srv.URL, fn)
	p.pollControl(context.Background())
	<-started
	p.pollControl(context.Background())

	s.mu.Lock()
	if len(s.puts) != 1 || s.puts[0] != "/v1/agents/j2/detail" || !strings.Contains(string(s.bodies[0]), msgDetailBusy) {
		t.Errorf("puts = %v, bodies = %s", s.puts, s.bodies)
	}
	s.mu.Unlock()
	close(release)
	p.details.Wait()
	if s.putCount() != 2 {
		t.Errorf("puts = %v", s.puts)
	}
	s.check(t)
}

func TestDetailFnError(t *testing.T) {
	s, srv := newDetailServer(t, detailMsg("j1"))
	p, _ := newDetailPusher(t, srv.URL, func(context.Context, int32, string) (schema.AgentDetail, error) {
		return schema.AgentDetail{}, proctree.ErrGone
	})
	p.pollControl(context.Background())
	p.details.Wait()

	var d schema.AgentDetail
	if len(s.bodies) != 1 || json.Unmarshal(s.bodies[0], &d) != nil {
		t.Fatalf("bodies = %s", s.bodies)
	}
	if d.Error != proctree.ErrGone.Error() || d.PID != 77 || d.StartTS == "" || d.Chain == nil || d.Tree == nil {
		t.Errorf("detail = %+v", d)
	}
	if !strings.Contains(string(s.bodies[0]), `"chain":[]`) {
		t.Errorf("body = %s", s.bodies[0])
	}
}

func TestDetailResultRetry(t *testing.T) {
	s, srv := newDetailServer(t, detailMsg("j1"))
	s.status = []int{http.StatusServiceUnavailable}
	p, _ := newDetailPusher(t, srv.URL, okDetail)
	p.pollControl(context.Background())
	p.details.Wait()

	if len(s.puts) != 2 || len(s.bodies) != 1 {
		t.Errorf("puts = %v, bodies = %d, want two PUTs and one stored body", s.puts, len(s.bodies))
	}
	s.check(t)
}

func TestDetailBadPayload(t *testing.T) {
	_, srv := newDetailServer(t, `{"id":"1","kind":"agent_detail","payload":{"pid":1}}`)
	p, stderr := newDetailPusher(t, srv.URL, okDetail)
	p.pollControl(context.Background())
	if !strings.Contains(stderr.String(), "no job_id") {
		t.Errorf("stderr = %q", stderr.String())
	}
}

func TestHeartbeatRunsForAgentDetail(t *testing.T) {
	s, srv := newDetailServer(t)
	p, _ := newDetailPusher(t, srv.URL, okDetail)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- p.run(ctx, func() schema.Sample { return schema.Sample{} }) }()
	waitFor(t, "a control poll", func() bool {
		s.mu.Lock()
		defer s.mu.Unlock()
		return s.polls > 0
	})
	cancel()
	<-done
}

func TestHeartbeatOffWithoutControl(t *testing.T) {
	s, srv := newDetailServer(t)
	p, _ := newDetailPusher(t, srv.URL, nil)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- p.run(ctx, func() schema.Sample { return schema.Sample{} }) }()
	time.Sleep(100 * time.Millisecond)
	cancel()
	<-done
	if s.polls != 0 {
		t.Errorf("polls = %d, want 0", s.polls)
	}
}
