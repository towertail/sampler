package push

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"sync"
	"time"

	"github.com/towertail/sampler/pkg/schema"
)

// CleanupFn checks and runs a signed cleanup order. It never fails: a
// refusal is a report with state refused.
type CleanupFn func(ctx context.Context, p schema.DiskCleanupPayload) schema.CleanupReport

// PolicyFn reads the host file and gives the policy for the server.
type PolicyFn func() schema.CleanupPolicyReport

// CleanupRunner runs disk_cleanup orders in a goroutine and PUTs each
// report. The CleanupFn refuses a second order while one runs (busy).
type CleanupRunner struct {
	fn      CleanupFn
	results *resultClient
	stderr  io.Writer
	wg      sync.WaitGroup
}

// NewCleanupRunner returns a runner for cfg.Cleanup. With nil it refuses
// each order with cleanup_off.
func NewCleanupRunner(cfg Config, client *http.Client, stderr io.Writer) *CleanupRunner {
	return &CleanupRunner{fn: cfg.Cleanup, results: newResultClient(cfg, client, stderr), stderr: stderr}
}

// Handle starts the order of a disk_cleanup message and returns.
func (r *CleanupRunner) Handle(ctx context.Context, msg schema.ControlNextResponse) error {
	var p schema.DiskCleanupPayload
	if err := json.Unmarshal(msg.Payload, &p); err != nil {
		return fmt.Errorf("disk_cleanup: bad payload: %w", err)
	}
	if p.Order.ID == "" {
		return errors.New("disk_cleanup: no order id")
	}
	if r.fn == nil {
		fmt.Fprintf(r.stderr, "push: disk_cleanup %s: refused, cleanup is off on this host\n", p.Order.ID)
		return r.put(ctx, schema.CleanupReport{
			V: schema.CleanupReportVersion, OrderID: p.Order.ID, State: schema.CleanupRefused, Code: schema.CleanupOff,
			Reason:    "cleanup is off on this host: no cleanup.yaml when the sampler started",
			Approvers: []string{}, Items: []schema.CleanupItemResult{}, StartedTS: schema.FormatTS(time.Now()),
		})
	}
	r.wg.Add(1)
	go func() {
		defer r.wg.Done()
		rep := r.fn(ctx, p)
		if err := r.put(context.WithoutCancel(ctx), rep); err != nil {
			fmt.Fprintf(r.stderr, "push: disk_cleanup %s: %v\n", p.Order.ID, err)
		}
	}()
	return nil
}

// Wait blocks until the running orders end.
func (r *CleanupRunner) Wait() { r.wg.Wait() }

func (r *CleanupRunner) put(ctx context.Context, rep schema.CleanupReport) error {
	body, err := json.Marshal(rep)
	if err != nil {
		return err
	}
	return r.results.put(ctx, "/v1/cleanup-orders/"+url.PathEscape(rep.OrderID)+"/report", body)
}

// policySender PUTs the policy report when it changes.
type policySender struct {
	fn      PolicyFn
	results *resultClient
	last    []byte
}

// send PUTs the policy at the first call and after each change. A failed
// PUT is sent again at the next call.
func (s *policySender) send(ctx context.Context) error {
	if s.fn == nil {
		return nil
	}
	body, err := json.Marshal(s.fn())
	if err != nil || bytes.Equal(body, s.last) {
		return err
	}
	if err := s.results.put(ctx, "/v1/sampler/cleanup-policy", body); err != nil {
		return err
	}
	s.last = body
	return nil
}
