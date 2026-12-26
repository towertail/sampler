package push

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"sync"
	"time"

	"github.com/towertail/sampler/pkg/schema"
)

// StopFn checks a signed stop and runs it. It never fails: a refusal is a
// report with state refused.
type StopFn func(ctx context.Context, p schema.SignedStopPayload) schema.StopReport

// StopRunner runs each signed_stop message in a goroutine, so a grace
// wait does not block the heartbeat, and PUTs the report.
type StopRunner struct {
	fn      StopFn
	results *resultClient
	wg      sync.WaitGroup
}

// refuseStop is the StopFn of a host with no Config.Stop.
func refuseStop(_ context.Context, p schema.SignedStopPayload) schema.StopReport {
	return schema.StopReport{
		V: schema.StopOrderVersion, OrderID: p.Order.ID, State: schema.StopRefused, Code: schema.StopOff,
		Reason: "web stops are off on this host: no cleanup.yaml when the sampler started",
		Termed: []int32{}, Killed: []int32{}, Gone: []int32{}, StartedTS: schema.FormatTS(time.Now()),
	}
}

// Handle starts the stop of a signed_stop message and returns.
func (r *StopRunner) Handle(ctx context.Context, msg schema.ControlNextResponse) error {
	var p schema.SignedStopPayload
	if err := json.Unmarshal(msg.Payload, &p); err != nil {
		return fmt.Errorf("signed_stop: bad payload: %w", err)
	}
	if p.Order.ID == "" {
		return errors.New("signed_stop: no order id")
	}
	r.wg.Add(1)
	go func() {
		defer r.wg.Done()
		rep := r.fn(ctx, p)
		body, err := json.Marshal(rep)
		if err == nil {
			err = r.results.put(context.WithoutCancel(ctx), "/v1/stop-orders/"+url.PathEscape(rep.OrderID)+"/report", body)
		}
		if err != nil {
			fmt.Fprintf(r.results.stderr, "push: signed_stop %q: %v\n", p.Order.ID, err)
		}
	}()
	return nil
}

// Wait blocks until the running stops end.
func (r *StopRunner) Wait() { r.wg.Wait() }
