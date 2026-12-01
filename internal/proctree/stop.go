package proctree

import (
	"context"
	"errors"
	"fmt"
	"os"
	"runtime"
	"slices"
	"strconv"
	"time"
)

// ErrRefused means that the stop would touch pid 0, pid 1, the sampler or
// one of its ancestors.
var ErrRefused = errors.New("refused: the target is protected")

// stopPoll is the time between two table reads in the grace wait.
const stopPoll = 100 * time.Millisecond

// StopRequest asks to stop PID. StartMS is the start time that the caller
// knows. 0 skips the check. With Tree, the children stop too. Grace is
// the wait between the soft stop and the hard stop. 0 stops hard at once.
type StopRequest struct {
	PID     int32
	StartMS int64
	Tree    bool
	Grace   time.Duration
}

// StopResult lists the pids by outcome. Termed got the soft stop and
// Killed got the hard stop. Gone ended before a signal.
type StopResult struct {
	Termed, Killed, Gone []int32
}

// Stopper stops a process or a process tree. It checks the start time of
// each pid before each signal, so a reused pid stays alive.
type Stopper struct {
	read   func() (Table, error)
	signal func(pid int32, kill, tree bool) error
	sleep  func(time.Duration)
	self   int32
	// rootOnly is true when the soft stop goes to the root only and the
	// OS ends the tree itself (Windows taskkill /T).
	rootOnly bool
}

// NewStopper returns a Stopper for this host.
func NewStopper() *Stopper {
	return &Stopper{
		read:     Read,
		signal:   signalPID,
		sleep:    time.Sleep,
		self:     int32(os.Getpid()),
		rootOnly: runtime.GOOS == "windows",
	}
}

// Stop stops the target. On an error it returns the result so far.
func (s *Stopper) Stop(ctx context.Context, r StopRequest) (StopResult, error) {
	var res StopResult
	if r.PID <= 1 || r.PID == s.self {
		return res, fmt.Errorf("%w: pid %d", ErrRefused, r.PID)
	}
	tbl, err := s.read()
	if err != nil {
		return res, err
	}
	root, err := tbl.Check(r.PID, r.StartMS)
	if err != nil {
		return res, err
	}
	targets := []Entry{root}
	if r.Tree {
		targets = tbl.Subtree(r.PID)
	}
	if err := s.guard(tbl, targets); err != nil {
		return res, err
	}

	var errs []error
	send := func(e Entry, kill, tree bool, into *[]int32) {
		switch err := s.signal(e.PID, kill, tree); {
		case err == nil:
			*into = append(*into, e.PID)
		case errors.Is(err, ErrGone):
			res.Gone = append(res.Gone, e.PID)
		default:
			errs = append(errs, fmt.Errorf("pid %d: %w", e.PID, err))
		}
	}

	if r.Grace <= 0 {
		for _, e := range targets {
			send(e, true, false, &res.Killed)
		}
		return res, errors.Join(errs...)
	}

	if s.rootOnly {
		send(root, false, r.Tree, &res.Termed)
	} else {
		for _, e := range targets {
			send(e, false, false, &res.Termed)
		}
	}
	survivors, err := s.waitGrace(ctx, targets, r.Grace)
	if err != nil {
		return res, errors.Join(append(errs, err)...)
	}
	for _, e := range survivors {
		send(e, true, false, &res.Killed)
	}
	return res, errors.Join(errs...)
}

// guard refuses a target list that holds a protected pid.
func (s *Stopper) guard(tbl Table, targets []Entry) error {
	protected := map[int32]bool{s.self: true}
	for _, a := range tbl.Ancestors(s.self) {
		protected[a.PID] = true
	}
	for _, e := range targets {
		if e.PID <= 1 || protected[e.PID] {
			return fmt.Errorf("%w: pid %d", ErrRefused, e.PID)
		}
	}
	return nil
}

// waitGrace polls the table until no target runs or grace ends. It
// returns the targets that still run with the same start time, in the
// order of targets. The last read is the re-read before the hard stop.
func (s *Stopper) waitGrace(ctx context.Context, targets []Entry, grace time.Duration) ([]Entry, error) {
	var left []Entry
	for waited := time.Duration(0); waited < grace; {
		step := min(stopPoll, grace-waited)
		s.sleep(step)
		waited += step
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		tbl, err := s.read()
		if err != nil {
			return nil, err
		}
		left = left[:0]
		for _, e := range targets {
			if cur, ok := tbl.Get(e.PID); ok && cur.StartMS == e.StartMS {
				left = append(left, e)
			}
		}
		if len(left) == 0 {
			break
		}
	}
	return slices.Clone(left), nil
}

// taskkillArgs returns the arguments of taskkill.exe for one stop.
func taskkillArgs(pid int32, kill, tree bool) []string {
	args := []string{"/PID", strconv.Itoa(int(pid))}
	if tree {
		args = append(args, "/T")
	}
	if kill {
		args = append(args, "/F")
	}
	return args
}
