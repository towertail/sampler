package cleanup

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/towertail/sampler/internal/proctree"
	"github.com/towertail/sampler/pkg/cleanup"
	"github.com/towertail/sampler/pkg/cleanup/cleanuptest"
	"github.com/towertail/sampler/pkg/schema"
)

const testStart = "2026-04-20T19:01:12.000Z"

// fakeStopper records the requests. No test sends a real signal.
type fakeStopper struct {
	reqs []proctree.StopRequest
	res  proctree.StopResult
	err  error
}

func (f *fakeStopper) Stop(_ context.Context, r proctree.StopRequest) (proctree.StopResult, error) {
	f.reqs = append(f.reqs, r)
	return f.res, f.err
}

func (h *host) stopOrder() schema.StopOrder {
	n := make([]byte, 16)
	_, _ = rand.Read(n)
	return schema.StopOrder{
		V: schema.StopOrderVersion, ID: fmt.Sprintf("stop-%x", n[:8]), NodeID: testNode, MachineID: testMach,
		PID: 4242, StartTS: testStart, IssuedTS: h.now.Unix(), ExpiresTS: h.now.Add(2 * time.Minute).Unix(),
		Nonce: base64.RawURLEncoding.EncodeToString(n),
	}
}

func (h *host) signStop(o schema.StopOrder) schema.SignedStopPayload {
	hash := cleanup.StopHash(o)
	return schema.SignedStopPayload{Order: o, Approval: h.auth.Sign(hash[:])}
}

// changed signs a stop after change.
func (h *host) changed(change func(*schema.StopOrder)) schema.SignedStopPayload {
	o := h.stopOrder()
	change(&o)
	return h.signStop(o)
}

func (h *host) stop(p schema.SignedStopPayload) schema.StopReport {
	return h.r.Stop(context.Background(), p)
}

// mustStop runs a stop that the host accepts.
func (h *host) mustStop(p schema.SignedStopPayload) {
	h.t.Helper()
	if rep := h.stop(p); rep.State != schema.StopDone {
		h.t.Fatalf("stop: %+v", rep)
	}
}

func TestRunnerStop(t *testing.T) {
	signed := func(h *host) schema.SignedStopPayload { return h.signStop(h.stopOrder()) }
	with := func(change func(*schema.StopOrder)) func(*host) schema.SignedStopPayload {
		return func(h *host) schema.SignedStopPayload { return h.changed(change) }
	}
	cases := []struct {
		name, code string
		setup      func(h *host) schema.SignedStopPayload
		// signals is the number of calls of the stopper.
		signals int
	}{
		{"windows", schema.UnsupportedOS, func(h *host) schema.SignedStopPayload { h.r.cfg.GOOS = "windows"; return signed(h) }, 0},
		{"no host file", schema.StopOff, func(h *host) schema.SignedStopPayload {
			must(t, os.Remove(h.th.CleanupPath()))
			return signed(h)
		}, 0},
		{"host file mode 0644", schema.BadPolicy, func(h *host) schema.SignedStopPayload {
			must(t, os.Chmod(h.th.CleanupPath(), 0o644))
			return signed(h)
		}, 0},
		{"stop_enabled false, cleanup on", schema.StopOff, func(h *host) schema.SignedStopPayload {
			h.file.StopEnabled = false
			h.writeFile()
			return signed(h)
		}, 0},
		{"key not pinned", schema.UnknownKey, func(h *host) schema.SignedStopPayload {
			h.auth = cleanuptest.New(testRP, testOrigin)
			return signed(h)
		}, 0},
		{"order changed after signing", schema.BadSignature, func(h *host) schema.SignedStopPayload {
			p := signed(h)
			p.Order.PID = 4243
			return p
		}, 0},
		{"no user verification", schema.BadSignature, func(h *host) schema.SignedStopPayload {
			h.auth.Flags = 0x01
			return signed(h)
		}, 0},
		{"other node", schema.WrongHost, with(func(o *schema.StopOrder) { o.NodeID = "x" }), 0},
		{"other machine", schema.WrongHost, with(func(o *schema.StopOrder) { o.MachineID = "x" }), 0},
		{"life of 121 s", schema.Expired, with(func(o *schema.StopOrder) { o.ExpiresTS++ }), 0},
		{"no life", schema.Expired, with(func(o *schema.StopOrder) { o.ExpiresTS = o.IssuedTS }), 0},
		{"from the future", schema.Expired, with(func(o *schema.StopOrder) { o.IssuedTS += 121; o.ExpiresTS += 121 }), 0},
		{"expired", schema.Expired, with(func(o *schema.StopOrder) { o.IssuedTS -= 120; o.ExpiresTS -= 120 }), 0},
		{"version", schema.NotAllowed, with(func(o *schema.StopOrder) { o.V = 2 }), 0},
		{"no id", schema.NotAllowed, with(func(o *schema.StopOrder) { o.ID = "" }), 0},
		{"pid 1", schema.NotAllowed, with(func(o *schema.StopOrder) { o.PID = 1 }), 0},
		{"no start_ts", schema.NotAllowed, with(func(o *schema.StopOrder) { o.StartTS = "" }), 0},
		{"start_ts of 0", schema.NotAllowed, with(func(o *schema.StopOrder) { o.StartTS = "1970-01-01T00:00:00.000Z" }), 0},
		{"start_ts without decimals", schema.NotAllowed, with(func(o *schema.StopOrder) { o.StartTS = "2026-04-20T19:01:12Z" }), 0},
		{"start_ts with 4 decimals", schema.NotAllowed, with(func(o *schema.StopOrder) { o.StartTS = "2026-04-20T19:01:12.0001Z" }), 0},
		{"start_ts with an offset", schema.NotAllowed, with(func(o *schema.StopOrder) { o.StartTS = "2026-04-20T19:01:12.000+00:00" }), 0},
		{"short nonce", schema.Replay, with(func(o *schema.StopOrder) { o.Nonce = "AAAA" }), 0},
		{"same order again", schema.Replay, func(h *host) schema.SignedStopPayload {
			p := signed(h)
			h.mustStop(p)
			return p
		}, 1},
		{"nonce of a cleanup", schema.Replay, func(h *host) schema.SignedStopPayload {
			o := h.order()
			h.run(h.sign(o))
			return h.changed(func(s *schema.StopOrder) { s.Nonce = o.Nonce })
		}, 0},
		{"counter of a cleanup", schema.BadSignature, func(h *host) schema.SignedStopPayload {
			h.auth.Counter = 10
			h.run(h.sign(h.order()))
			return signed(h)
		}, 0},
		{"sixth stop in one hour", schema.RateLimited, func(h *host) schema.SignedStopPayload {
			for range MaxStopsPerHour {
				h.mustStop(signed(h))
			}
			return signed(h)
		}, MaxStopsPerHour},
		{"log not writable", schema.BadPolicy, func(h *host) schema.SignedStopPayload {
			must(t, os.Remove(h.th.CleanupLogPath()))
			must(t, os.Mkdir(h.th.CleanupLogPath(), 0o700))
			return signed(h)
		}, 0},
		{"process gone", schema.ProcessGone, func(h *host) schema.SignedStopPayload { h.stops.err = proctree.ErrGone; return signed(h) }, 1},
		{"pid reused", schema.ProcessGone, func(h *host) schema.SignedStopPayload { h.stops.err = proctree.ErrReused; return signed(h) }, 1},
		{"sampler or its parent", schema.Protected, func(h *host) schema.SignedStopPayload {
			h.stops.err = fmt.Errorf("%w: pid 4242", proctree.ErrRefused)
			return signed(h)
		}, 1},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			h := newHost(t)
			p := c.setup(h)
			rep := h.stop(p)
			if rep.State != schema.StopRefused || rep.Code != c.code || rep.Reason == "" || rep.OrderID != p.Order.ID {
				t.Fatalf("report = %+v, want refused %s", rep, c.code)
			}
			if len(h.stops.reqs) != c.signals {
				t.Errorf("%d calls of the stopper, want %d", len(h.stops.reqs), c.signals)
			}
			if c.name == "log not writable" {
				return
			}
			var e LogEntry
			lines := h.logLines()
			must(t, json.Unmarshal([]byte(lines[len(lines)-1]), &e))
			if e.Event != EventRefused || e.Code != c.code || e.OrderID != p.Order.ID || e.PID != p.Order.PID {
				t.Errorf("log = %+v", e)
			}
		})
	}
}

func TestRunnerStopGood(t *testing.T) {
	h := newHost(t)
	h.file.MinApprovers = 2 // for cleanup only
	h.writeFile()
	h.stops.res = proctree.StopResult{Termed: []int32{4242, 4243}, Killed: []int32{4243}}
	rep := h.stop(h.changed(func(o *schema.StopOrder) { o.Tree = true }))
	if rep.State != schema.StopDone || rep.Code != "" || rep.Approver != cleanup.Fingerprint(h.auth.SPKI()) ||
		!slices.Equal(rep.Termed, []int32{4242, 4243}) || !slices.Equal(rep.Killed, []int32{4243}) || rep.Gone == nil {
		t.Fatalf("report = %+v", rep)
	}
	ms, err := proctree.ParseStart(testStart)
	must(t, err)
	want := proctree.StopRequest{PID: 4242, StartMS: ms, Tree: true, Grace: 5 * time.Second}
	if len(h.stops.reqs) != 1 || h.stops.reqs[0] != want {
		t.Errorf("requests = %+v, want %+v", h.stops.reqs, want)
	}
	var events []string
	for _, l := range h.logLines() {
		var e LogEntry
		must(t, json.Unmarshal([]byte(l), &e))
		events = append(events, e.Event)
	}
	if strings.Join(events, ",") != "accepted,done" {
		t.Errorf("log events = %v", events)
	}

	h.stops.err = errors.New("pid 4242: operation not permitted")
	if rep := h.stop(h.signStop(h.stopOrder())); rep.State != schema.StopFailed || rep.Code != "" || rep.Reason == "" {
		t.Errorf("signal error: report = %+v", rep)
	}
}

func TestRunnerStopSaveFails(t *testing.T) {
	h := newHost(t)
	// A folder at the state path makes the save fail.
	path := h.th.CleanupStatePath()
	must(t, os.MkdirAll(filepath.Join(path, "x"), 0o700))
	p := h.signStop(h.stopOrder())
	if rep := h.stop(p); rep.State != schema.StopRefused || rep.Code != schema.BadPolicy || len(h.stops.reqs) != 0 {
		t.Fatalf("report = %+v, requests = %v", rep, h.stops.reqs)
	}
	// Nothing changed, so the same order works after the fix.
	must(t, os.RemoveAll(path))
	h.mustStop(p)
}

func TestRunnerStopAsRoot(t *testing.T) {
	old := fileOwner
	t.Cleanup(func() { fileOwner = old })
	h := newHost(t)
	h.euid = 0
	// The host file of a root sampler belongs to root.
	fileOwner = func(os.FileInfo) (int, bool) { return 0, true }
	h.mustStop(h.signStop(h.stopOrder()))
}

type blockingTools struct{ started, release chan struct{} }

func (b blockingTools) Run(context.Context, string, map[string]int64) (string, error) {
	close(b.started)
	<-b.release
	return "", nil
}

func TestRunnerStopDuringCleanup(t *testing.T) {
	h := newHost(t)
	tools := blockingTools{make(chan struct{}), make(chan struct{})}
	h.r.cfg.Tools = tools
	pl := h.sign(h.order(schema.CleanupItem{ID: "docker-images/1", Action: schema.ActionDockerPruneImages, Path: "/x"}))
	done := make(chan schema.CleanupReport)
	go func() { done <- h.run(pl) }()
	<-tools.started
	h.mustStop(h.signStop(h.stopOrder()))
	close(tools.release)
	if rep := <-done; rep.State != schema.CleanupDone {
		t.Errorf("cleanup: %+v", rep)
	}
}

func TestStateUseStopLimit(t *testing.T) {
	p := filepath.Join(t.TempDir(), "state.json")
	s, err := LoadState(p)
	must(t, err)
	now := time.Unix(1790000000, 0)
	n := 0
	use := func(s *State, at time.Time) error {
		n++
		id := fmt.Sprint(n)
		return s.UseStop(id, id, at.Unix()+120, at, nil)
	}
	for range MaxStopsPerHour {
		must(t, use(s, now))
	}
	if err := use(s, now.Add(59*time.Minute)); !errors.Is(err, ErrStopLimit) {
		t.Errorf("sixth stop: %v", err)
	}
	s2, err := LoadState(p)
	must(t, err)
	if err := use(s2, now.Add(time.Minute)); !errors.Is(err, ErrStopLimit) {
		t.Errorf("after reload: %v", err)
	}
	if err := use(s2, now.Add(-2*time.Hour)); !errors.Is(err, ErrStopLimit) {
		t.Errorf("clock goes back: %v", err)
	}
	// A cleanup does not count and is not limited.
	must(t, s2.Use("c", "c", now.Unix()+900, now, nil))
	must(t, use(s2, now.Add(time.Hour)))
}

func TestStateCounterShared(t *testing.T) {
	s, err := LoadState(filepath.Join(t.TempDir(), "state.json"))
	must(t, err)
	now := time.Unix(1790000000, 0)
	must(t, s.Use("o1", "n1", now.Unix()+900, now, map[string]uint32{"k": 5}))
	if err := s.UseStop("o2", "n2", now.Unix()+120, now, map[string]uint32{"k": 5}); !errors.Is(err, ErrCounter) {
		t.Errorf("stop with the counter of a cleanup: %v", err)
	}
}
