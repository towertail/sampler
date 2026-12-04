package tier

import (
	"context"
	"sync/atomic"
	"testing"
	"time"

	"github.com/towertail/sampler/pkg/schema"
)

const testWait = 50 * time.Millisecond

func TestRunnerFresh(t *testing.T) {
	r := NewRunner("x", Options{Wait: time.Second}, func(context.Context) (int, []string) { return 7, []string{"e"} })
	res := r.Get(time.Now())
	if !res.Has || res.Value != 7 || res.Skip != nil || len(res.Errs) != 1 {
		t.Fatalf("res = %+v", res)
	}
	if r.Name() != "x" {
		t.Errorf("name = %q", r.Name())
	}
}

func TestRunnerTimeoutKeepsLastGood(t *testing.T) {
	release := make(chan struct{})
	defer close(release)
	var calls atomic.Int32
	r := NewRunner("ports", Options{Wait: testWait}, func(ctx context.Context) (int, []string) {
		if calls.Add(1) == 1 {
			return 1, nil
		}
		<-release
		return 2, nil
	})
	first := r.Get(time.Now())
	second := r.Get(time.Now())
	if second.Value != 1 || !second.Has {
		t.Fatalf("value = %d, has = %v", second.Value, second.Has)
	}
	want := &schema.SkippedCollector{Collector: "ports", Reason: schema.SkipTimeout, LastTS: schema.FormatTS(first.At)}
	if second.Skip == nil || *second.Skip != *want {
		t.Fatalf("skip = %+v, want %+v", second.Skip, want)
	}
}

func TestRunnerNoValueYet(t *testing.T) {
	release := make(chan struct{})
	defer close(release)
	r := NewRunner("x", Options{Wait: testWait}, func(context.Context) (int, []string) {
		<-release
		return 1, nil
	})
	res := r.Get(time.Now())
	if res.Has || res.Skip == nil || res.Skip.LastTS != "" {
		t.Fatalf("res = %+v", res)
	}
}

func TestRunnerNoPileUp(t *testing.T) {
	release := make(chan struct{})
	defer close(release)
	var calls atomic.Int32
	r := NewRunner("x", Options{Wait: testWait}, func(context.Context) (int, []string) {
		calls.Add(1)
		<-release
		return 1, nil
	})
	first := r.Get(time.Now())
	if first.Skip == nil || first.Skip.Reason != schema.SkipTimeout {
		t.Fatalf("first skip = %+v", first.Skip)
	}
	start := time.Now()
	for range 2 {
		res := r.Get(time.Now())
		if res.Skip == nil || res.Skip.Reason != schema.SkipBusy {
			t.Fatalf("skip = %+v", res.Skip)
		}
	}
	if d := time.Since(start); d > testWait*3 {
		t.Errorf("busy Gets took %s", d)
	}
	if n := calls.Load(); n != 1 {
		t.Errorf("calls = %d, want 1", n)
	}
}

func TestRunnerLateResultStored(t *testing.T) {
	release := make(chan struct{})
	var calls atomic.Int32
	r := NewRunner("x", Options{Wait: testWait, Every: time.Hour}, func(context.Context) (int, []string) {
		calls.Add(1)
		<-release
		return 9, nil
	})
	if res := r.Get(time.Now()); res.Skip == nil {
		t.Fatal("want a skip")
	}
	close(release)
	deadline := time.Now().Add(2 * time.Second)
	for {
		r.mu.Lock()
		busy := r.busy
		r.mu.Unlock()
		if !busy {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("run did not end")
		}
		time.Sleep(time.Millisecond)
	}
	res := r.Get(time.Now())
	if !res.Has || res.Value != 9 || res.Skip != nil {
		t.Fatalf("res = %+v", res)
	}
	if n := calls.Load(); n != 1 {
		t.Errorf("calls = %d, want 1 (Every holds the next run)", n)
	}
}

func TestRunnerEveryHoldsRuns(t *testing.T) {
	var calls atomic.Int32
	r := NewRunner("x", Options{Wait: time.Second, Every: time.Minute}, func(context.Context) (int, []string) {
		return int(calls.Add(1)), nil
	})
	now := time.Now()
	r.Get(now)
	if res := r.Get(now.Add(time.Second)); res.Value != 1 || res.Skip != nil {
		t.Fatalf("res = %+v", res)
	}
	if res := r.Get(now.Add(2 * time.Minute)); res.Value != 2 {
		t.Fatalf("res = %+v", res)
	}
}

func TestRunnerLimitCancels(t *testing.T) {
	var calls atomic.Int32
	r := NewRunner("x", Options{Wait: time.Second, Limit: testWait}, func(ctx context.Context) (int, []string) {
		if calls.Add(1) == 1 {
			return 1, nil
		}
		<-ctx.Done()
		return 2, nil
	})
	r.Get(time.Now())
	res := r.Get(time.Now())
	if res.Value != 1 || res.Skip == nil || res.Skip.Reason != schema.SkipTimeout {
		t.Fatalf("res = %+v", res)
	}
	// The cancelled run ended. The next Get starts a new run.
	r.Get(time.Now())
	if n := calls.Load(); n != 3 {
		t.Errorf("calls = %d, want 3", n)
	}
}
