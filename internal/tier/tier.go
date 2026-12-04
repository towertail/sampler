// Package tier runs a slow collector so that one sample never waits for
// it for long. A late run keeps going. The sample gets the last good value.
package tier

import (
	"context"
	"sync"
	"time"

	"github.com/towertail/sampler/pkg/schema"
)

// Options sets the timing of a Runner.
type Options struct {
	// Wait is the longest time that one Get waits for a run.
	Wait time.Duration
	// Limit cancels the context of one run. Zero means no limit.
	Limit time.Duration
	// Every is the shortest gap between two runs. Zero starts a run for each Get.
	Every time.Duration
}

// Func is one collector run. It returns the value and the error lines.
type Func[T any] func(ctx context.Context) (T, []string)

// Result is the answer of Get.
type Result[T any] struct {
	Value T
	// Has is false when no run has ended with a value yet.
	Has bool
	// At is the end time of the run that gave Value.
	At   time.Time
	Took time.Duration
	Errs []string
	// Skip is set when Value is not from a run of this Get.
	Skip *schema.SkippedCollector
	// Waited is the time that this Get took.
	Waited time.Duration
}

// Runner runs one collector in the background and keeps its last good value.
type Runner[T any] struct {
	name string
	opts Options
	fn   Func[T]

	mu        sync.Mutex
	busy      bool
	startedAt time.Time
	done      chan struct{}
	last      T
	lastAt    time.Time
	lastTook  time.Duration
	lastErrs  []string
	has       bool
	// lastOK is false when Limit cancelled the last run.
	lastOK bool
}

// NewRunner returns a Runner. It starts no run.
func NewRunner[T any](name string, o Options, fn Func[T]) *Runner[T] {
	return &Runner[T]{name: name, opts: o, fn: fn}
}

// Name returns the collector name used in skipped entries.
func (r *Runner[T]) Name() string { return r.name }

// Get starts a run when none is busy and the last run is older than
// Every. It waits for the run until Wait after the run start. Late, it
// gives the last good value with a skipped entry.
func (r *Runner[T]) Get(now time.Time) Result[T] {
	t0 := time.Now()
	res := r.get(now)
	res.Waited = time.Since(t0)
	return res
}

func (r *Runner[T]) get(now time.Time) Result[T] {
	r.mu.Lock()
	fresh := false
	if !r.busy && (!r.has || r.opts.Every <= 0 || now.Sub(r.lastAt) >= r.opts.Every) {
		r.start()
		fresh = true
	}
	if !r.busy {
		res := r.result(nil)
		r.mu.Unlock()
		return res
	}
	done := r.done
	wait := time.Until(r.startedAt.Add(r.opts.Wait))
	r.mu.Unlock()

	timer := time.NewTimer(max(wait, 0))
	defer timer.Stop()
	select {
	case <-done:
	case <-timer.C:
	}

	reason := schema.SkipBusy
	if fresh {
		reason = schema.SkipTimeout
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	// The run can end between the timer and the lock.
	if !r.busy && r.lastOK {
		return r.result(nil)
	}
	skip := &schema.SkippedCollector{Collector: r.name, Reason: reason}
	if r.has {
		skip.LastTS = schema.FormatTS(r.lastAt)
	}
	res := r.result(skip)
	res.Errs = nil
	return res
}

// result must run with mu held.
func (r *Runner[T]) result(skip *schema.SkippedCollector) Result[T] {
	return Result[T]{Value: r.last, Has: r.has, At: r.lastAt, Took: r.lastTook, Errs: r.lastErrs, Skip: skip}
}

// start must run with mu held.
func (r *Runner[T]) start() {
	r.busy = true
	r.startedAt = time.Now()
	done := make(chan struct{})
	r.done = done
	go func() {
		var (
			ctx    context.Context
			cancel context.CancelFunc
		)
		if r.opts.Limit > 0 {
			ctx, cancel = context.WithTimeout(context.Background(), r.opts.Limit)
		} else {
			ctx, cancel = context.WithCancel(context.Background())
		}
		defer cancel()
		v, errs := r.fn(ctx)
		r.mu.Lock()
		r.lastOK = ctx.Err() == nil
		// A cancelled run can hold a partial value. Keep the last good one.
		if r.lastOK {
			r.last, r.lastErrs, r.has = v, errs, true
			r.lastAt = time.Now()
			r.lastTook = r.lastAt.Sub(r.startedAt)
		}
		r.busy = false
		r.mu.Unlock()
		close(done)
	}()
}
