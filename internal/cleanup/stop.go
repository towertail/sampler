package cleanup

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/towertail/sampler/internal/proctree"
	"github.com/towertail/sampler/pkg/cleanup"
	"github.com/towertail/sampler/pkg/schema"
)

// stopGrace is the wait between SIGTERM and SIGKILL of a signed stop.
const stopGrace = 5 * time.Second

// Stopper stops a process or a tree. proctree.Stopper is the real one.
type Stopper interface {
	Stop(ctx context.Context, r proctree.StopRequest) (proctree.StopResult, error)
}

// Stop checks a signed stop and stops its process. The first check that
// fails gives the code, and no signal goes out. Each stop writes
// cleanup.log.
func (r *Runner) Stop(ctx context.Context, p schema.SignedStopPayload) schema.StopReport {
	o := p.Order
	rep := schema.StopReport{
		V: schema.StopOrderVersion, OrderID: o.ID, Termed: []int32{}, Killed: []int32{}, Gone: []int32{},
		StartedTS: schema.FormatTS(r.cfg.Now()),
	}
	entry := func(event string) LogEntry {
		e := LogEntry{Event: event, PID: o.PID, Tree: o.Tree}
		if rep.Approver != "" {
			e.Approvers = []string{rep.Approver}
		}
		return e
	}
	refuse := func(code, reason string) schema.StopReport {
		rep.State, rep.Code, rep.Reason = schema.StopRefused, code, reason
		e := entry(EventRefused)
		e.Code, e.Reason = code, reason
		_ = r.write(o.ID, e)
		fmt.Fprintf(r.cfg.Stderr, "stop: order %s refused: %s: %s\n", SafeText(o.ID), code, reason)
		return rep
	}

	// The expiry check runs after this wait.
	r.stopping.Lock()
	defer r.stopping.Unlock()

	if r.cfg.GOOS != "darwin" && r.cfg.GOOS != "linux" {
		return refuse(schema.UnsupportedOS, "signed stops run only on macOS and Linux")
	}
	pol, err := r.loadPolicy()
	switch {
	case errors.Is(err, ErrNoPolicy):
		return refuse(schema.StopOff, "no cleanup.yaml: web stops are off")
	case err != nil:
		return refuse(schema.BadPolicy, err.Error())
	case !pol.StopEnabled:
		return refuse(schema.StopOff, "cleanup.yaml does not have stop_enabled: true")
	}
	// One signature is enough. min_approvers is for cleanup only.
	key, err := cleanup.VerifyStop(o, p.Approval, pol.Keys)
	switch {
	case errors.Is(err, cleanup.ErrUnknownKey):
		return refuse(schema.UnknownKey, err.Error())
	case err != nil:
		return refuse(schema.BadSignature, err.Error())
	}
	rep.Approver = key.Fingerprint
	if code, reason := r.envelope(pol, envelope{o.NodeID, o.MachineID, o.IssuedTS, o.ExpiresTS, cleanup.MaxStopTTL}); code != "" {
		return refuse(code, reason)
	}
	switch {
	case o.V != schema.StopOrderVersion:
		return refuse(schema.NotAllowed, fmt.Sprintf("order version %d is not known", o.V))
	case o.ID == "":
		return refuse(schema.NotAllowed, "the order has no id")
	case o.PID <= 1:
		return refuse(schema.NotAllowed, fmt.Sprintf("pid %d is not a process to stop", o.PID))
	}
	// A start time of 0 would skip the check for a reused pid.
	startMS, err := proctree.ParseStart(o.StartTS)
	if err != nil || startMS <= 0 || proctree.FormatStart(startMS) != o.StartTS {
		return refuse(schema.NotAllowed, "start_ts is not a time like 2026-04-20T19:01:12.000Z")
	}
	if !validNonce(o.Nonce) {
		return refuse(schema.Replay, "the nonce is not 16 bytes of base64url")
	}
	counters, err := signCounters(pol.Keys, []schema.CleanupApproval{p.Approval})
	if err != nil {
		return refuse(schema.BadSignature, err.Error())
	}
	switch err := r.state.UseStop(o.ID, o.Nonce, o.ExpiresTS, r.cfg.Now(), counters); {
	case errors.Is(err, ErrReplay):
		return refuse(schema.Replay, err.Error())
	case errors.Is(err, ErrCounter):
		return refuse(schema.BadSignature, err.Error())
	case errors.Is(err, ErrStopLimit):
		return refuse(schema.RateLimited, err.Error())
	case err != nil:
		return refuse(schema.BadPolicy, "cannot save the cleanup state: "+err.Error())
	}
	if err := r.write(o.ID, entry(EventAccepted)); err != nil {
		return refuse(schema.BadPolicy, "cannot write cleanup.log: "+err.Error())
	}

	res, err := r.cfg.Stopper.Stop(ctx, proctree.StopRequest{PID: o.PID, StartMS: startMS, Tree: o.Tree, Grace: stopGrace})
	switch {
	case errors.Is(err, proctree.ErrGone), errors.Is(err, proctree.ErrReused):
		return refuse(schema.ProcessGone, err.Error())
	case errors.Is(err, proctree.ErrRefused):
		return refuse(schema.Protected, err.Error())
	}
	rep.State = schema.StopDone
	if err != nil {
		rep.State, rep.Reason = schema.StopFailed, shortReason(err.Error())
	}
	rep.Termed = append(rep.Termed, res.Termed...)
	rep.Killed = append(rep.Killed, res.Killed...)
	rep.Gone = append(rep.Gone, res.Gone...)
	e := entry(EventDone)
	e.State, e.Reason = rep.State, rep.Reason
	_ = r.write(o.ID, e)
	fmt.Fprintf(r.cfg.Stderr, "stop: order %s: %s: pid %d: termed %v, killed %v, gone %v\n", SafeText(o.ID), rep.State, o.PID, rep.Termed, rep.Killed, rep.Gone)
	return rep
}
