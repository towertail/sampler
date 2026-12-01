package proctree

import (
	"context"
	"errors"
	"fmt"
	"os"
	"slices"
	"testing"
	"time"
)

type sigCall struct {
	pid        int32
	kill, tree bool
}

func (c sigCall) String() string { return fmt.Sprintf("%d kill=%t tree=%t", c.pid, c.kill, c.tree) }

// world is a fake host. A SIGTERM ends a process only when it is in
// termDies. A SIGKILL always ends it.
type world struct {
	live     map[int32]Entry
	termDies map[int32]bool
	calls    []sigCall
	// onSleep runs at each sleep.
	onSleep func(w *world)
	slept   time.Duration
}

func newWorld(es ...Entry) *world {
	w := &world{live: map[int32]Entry{}, termDies: map[int32]bool{}}
	for _, e := range es {
		w.live[e.PID] = e
	}
	return w
}

func (w *world) stopper(rootOnly bool) *Stopper {
	return &Stopper{
		read: func() (Table, error) {
			var es []Entry
			for _, e := range w.live {
				es = append(es, e)
			}
			return NewTable(es), nil
		},
		signal: func(pid int32, kill, tree bool) error {
			w.calls = append(w.calls, sigCall{pid, kill, tree})
			if _, ok := w.live[pid]; !ok {
				return ErrGone
			}
			if kill || w.termDies[pid] {
				delete(w.live, pid)
			}
			return nil
		},
		sleep: func(d time.Duration) {
			w.slept += d
			if w.onSleep != nil {
				w.onSleep(w)
			}
		},
		self:     9000,
		rootOnly: rootOnly,
	}
}

func e(pid, ppid int32) Entry { return Entry{PID: pid, PPID: ppid, StartMS: int64(pid) * 1000} }

// depth3 is 1 > 8000 (the sampler tree) and 1 > 10 > 20 > 30, 20 > 31.
func depth3() *world {
	return newWorld(e(1, 0), e(8000, 1), e(9000, 8000), e(10, 1), e(20, 10), e(30, 20), e(31, 20))
}

func TestStopSingleNoGrace(t *testing.T) {
	w := depth3()
	res, err := w.stopper(false).Stop(context.Background(), StopRequest{PID: 20, StartMS: 20000})
	if err != nil {
		t.Fatal(err)
	}
	if want := []sigCall{{20, true, false}}; !slices.Equal(w.calls, want) {
		t.Errorf("calls = %v, want %v", w.calls, want)
	}
	if !slices.Equal(res.Killed, []int32{20}) || len(res.Termed) != 0 {
		t.Errorf("res = %+v", res)
	}
}

func TestStopTreeDeepestFirst(t *testing.T) {
	w := depth3()
	w.termDies[30] = true
	w.termDies[10] = true
	res, err := w.stopper(false).Stop(context.Background(), StopRequest{PID: 10, StartMS: 10000, Tree: true, Grace: time.Second})
	if err != nil {
		t.Fatal(err)
	}
	// 20 and 31 survive the SIGTERM. The grace is over, so they get SIGKILL.
	want := []sigCall{{31, false, false}, {30, false, false}, {20, false, false}, {10, false, false}, {31, true, false}, {20, true, false}}
	if !slices.Equal(w.calls, want) {
		t.Errorf("calls = %v, want %v", w.calls, want)
	}
	if !slices.Equal(res.Termed, []int32{31, 30, 20, 10}) || !slices.Equal(res.Killed, []int32{31, 20}) {
		t.Errorf("res = %+v", res)
	}
	if w.slept != time.Second {
		t.Errorf("slept = %s", w.slept)
	}
}

func TestStopEarlyExit(t *testing.T) {
	w := depth3()
	w.termDies[30], w.termDies[31], w.termDies[20] = true, true, true
	res, err := w.stopper(false).Stop(context.Background(), StopRequest{PID: 20, StartMS: 20000, Tree: true, Grace: 5 * time.Second})
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Killed) != 0 || w.slept != stopPoll {
		t.Errorf("killed = %v, slept = %s, want no kill after one poll", res.Killed, w.slept)
	}
}

func TestStopReusedPid(t *testing.T) {
	w := depth3()
	_, err := w.stopper(false).Stop(context.Background(), StopRequest{PID: 20, StartMS: 1})
	if !errors.Is(err, ErrReused) || len(w.calls) != 0 {
		t.Errorf("err = %v, calls = %v", err, w.calls)
	}
	_, err = w.stopper(false).Stop(context.Background(), StopRequest{PID: 777, StartMS: 1})
	if !errors.Is(err, ErrGone) || len(w.calls) != 0 {
		t.Errorf("err = %v, calls = %v", err, w.calls)
	}
}

func TestStopSurvivorReused(t *testing.T) {
	w := depth3()
	w.onSleep = func(w *world) {
		// The process 31 ends and a new process takes its pid.
		n := e(31, 1)
		n.StartMS = 999
		w.live[31] = n
	}
	res, err := w.stopper(false).Stop(context.Background(), StopRequest{PID: 20, StartMS: 20000, Tree: true, Grace: 300 * time.Millisecond})
	if err != nil {
		t.Fatal(err)
	}
	if slices.Contains(res.Killed, 31) {
		t.Errorf("the new process 31 got SIGKILL: %+v", res)
	}
	if _, ok := w.live[31]; !ok {
		t.Error("the new process 31 ended")
	}
}

func TestStopRefuses(t *testing.T) {
	w := depth3()
	s := w.stopper(false)
	for _, r := range []StopRequest{
		{PID: 0}, {PID: 1}, {PID: -5}, {PID: 9000},
		{PID: 8000},          // ancestor of the sampler
		{PID: 1, Tree: true}, // the whole host
	} {
		if _, err := s.Stop(context.Background(), r); !errors.Is(err, ErrRefused) {
			t.Errorf("%+v: err = %v, want ErrRefused", r, err)
		}
	}
	if len(w.calls) != 0 {
		t.Errorf("calls = %v", w.calls)
	}
}

func TestStopTreeHoldsSelf(t *testing.T) {
	// 5 > 6 > 9000: a tree stop of 5 would end the sampler.
	w := newWorld(e(1, 0), e(5, 1), e(6, 5), e(9000, 6))
	if _, err := w.stopper(false).Stop(context.Background(), StopRequest{PID: 5, StartMS: 5000, Tree: true}); !errors.Is(err, ErrRefused) {
		t.Errorf("err = %v, want ErrRefused", err)
	}
	if len(w.calls) != 0 {
		t.Errorf("calls = %v", w.calls)
	}
}

func TestStopGoneAtSignal(t *testing.T) {
	w := depth3()
	s := w.stopper(false)
	read := s.read
	s.read = func() (Table, error) {
		tbl, err := read()
		delete(w.live, 30) // ends after the read and before the signal
		return tbl, err
	}
	res, err := s.Stop(context.Background(), StopRequest{PID: 20, StartMS: 20000, Tree: true})
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(res.Gone, []int32{30}) || len(res.Killed) != 2 {
		t.Errorf("res = %+v", res)
	}
}

func TestStopWindowsTaskkillArgs(t *testing.T) {
	cases := []struct {
		pid        int32
		kill, tree bool
		want       []string
	}{
		{7, false, true, []string{"/PID", "7", "/T"}},
		{7, true, false, []string{"/PID", "7", "/F"}},
		{7, true, true, []string{"/PID", "7", "/T", "/F"}},
	}
	for _, c := range cases {
		if got := taskkillArgs(c.pid, c.kill, c.tree); !slices.Equal(got, c.want) {
			t.Errorf("taskkillArgs(%d, %t, %t) = %v, want %v", c.pid, c.kill, c.tree, got, c.want)
		}
	}

	// Tree and grace: one soft stop with /T for the root, then /F for survivors only.
	w := depth3()
	w.termDies[10] = true
	w.termDies[30] = true
	w.termDies[31] = true
	// The soft stop of the root also ends 30 and 31 (taskkill /T), not 20.
	s := w.stopper(true)
	sig := s.signal
	s.signal = func(pid int32, kill, tree bool) error {
		err := sig(pid, kill, tree)
		if pid == 10 && !kill {
			delete(w.live, 30)
			delete(w.live, 31)
		}
		return err
	}
	res, err := s.Stop(context.Background(), StopRequest{PID: 10, StartMS: 10000, Tree: true, Grace: time.Second})
	if err != nil {
		t.Fatal(err)
	}
	want := []sigCall{{10, false, true}, {20, true, false}}
	if !slices.Equal(w.calls, want) {
		t.Errorf("calls = %v, want %v", w.calls, want)
	}
	if !slices.Equal(res.Termed, []int32{10}) || !slices.Equal(res.Killed, []int32{20}) {
		t.Errorf("res = %+v", res)
	}

	// No grace: /F for each target, deepest first, with no /T.
	w = depth3()
	if _, err := w.stopper(true).Stop(context.Background(), StopRequest{PID: 10, StartMS: 10000, Tree: true}); err != nil {
		t.Fatal(err)
	}
	for _, c := range w.calls {
		if !c.kill || c.tree {
			t.Errorf("call %v, want /F with no /T", c)
		}
	}
	if len(w.calls) != 4 || w.calls[3].pid != 10 {
		t.Errorf("calls = %v", w.calls)
	}
}

func TestStopContextDone(t *testing.T) {
	w := depth3()
	ctx, cancel := context.WithCancel(context.Background())
	w.onSleep = func(*world) { cancel() }
	res, err := w.stopper(false).Stop(ctx, StopRequest{PID: 10, StartMS: 10000, Grace: 5 * time.Second})
	if !errors.Is(err, context.Canceled) || len(res.Killed) != 0 {
		t.Errorf("err = %v, res = %+v", err, res)
	}
}

func TestNewStopperSelf(t *testing.T) {
	s := NewStopper()
	if s.self != int32(os.Getpid()) {
		t.Errorf("self = %d", s.self)
	}
}
