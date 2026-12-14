//go:build darwin

package collect

import (
	"context"
	"os/exec"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

type fakeSink struct {
	lines   atomic.Int32
	mu      sync.Mutex
	running []bool
}

func (s *fakeSink) ObserveLog([]byte) { s.lines.Add(1) }

func (s *fakeSink) SetLogRunning(on bool) {
	s.mu.Lock()
	s.running = append(s.running, on)
	s.mu.Unlock()
}

func (s *fakeSink) last() (bool, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.running) == 0 {
		return false, false
	}
	return s.running[len(s.running)-1], true
}

func TestNFSLogRestartLimit(t *testing.T) {
	var starts atomic.Int32
	mk := func(ctx context.Context) *exec.Cmd {
		starts.Add(1)
		return exec.CommandContext(ctx, "/bin/echo", `{"eventMessage":"x"}`)
	}
	sink := &fakeSink{}
	l, err := startNFSLog(context.Background(), sink, mk, time.Millisecond)
	if err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if on, ok := sink.last(); ok && !on && starts.Load() >= nfsLogMaxStarts {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	// The sixth run needs time to end, and a seventh must not start.
	time.Sleep(100 * time.Millisecond)
	if got := starts.Load(); got != nfsLogMaxStarts {
		t.Errorf("starts = %d, want %d", got, nfsLogMaxStarts)
	}
	if on, _ := sink.last(); on {
		t.Error("SetLogRunning(false) was not the last call")
	}
	if got := sink.lines.Load(); got != nfsLogMaxStarts {
		t.Errorf("lines = %d, want %d", got, nfsLogMaxStarts)
	}
	stopped := make(chan struct{})
	go func() { l.Stop(); close(stopped) }()
	select {
	case <-stopped:
	case <-time.After(2 * time.Second):
		t.Fatal("Stop does not return")
	}
}

func TestNFSLogStartError(t *testing.T) {
	mk := func(ctx context.Context) *exec.Cmd { return exec.CommandContext(ctx, "/nonexistent/log") }
	if l, err := startNFSLog(context.Background(), &fakeSink{}, mk, time.Millisecond); err == nil {
		l.Stop()
		t.Fatal("want the start error")
	}
}

func TestReadNFSLog(t *testing.T) {
	a := NewNFSActivity()
	lines := string(logLine(t0, volMsg)) + "\n" +
		string(logLine(t0.Add(time.Minute), resolveMsg)) + "\n" +
		`{"count":2,"finished":1}` + "\n"
	cmd := exec.Command("/usr/bin/printf", "%s", lines)
	last, err := readNFSLog(context.Background(), cmd, a)
	if err != nil {
		t.Fatal(err)
	}
	if !last.Equal(t0.Add(time.Minute)) {
		t.Errorf("last = %v, want %v", last, t0.Add(time.Minute))
	}
	if got := sourceOf(t, a.Info(t0.Add(3*time.Minute)), "OrbStack").ResetsPerH; got != 6 {
		t.Errorf("resets_per_h = %d, want 6", got)
	}
}
