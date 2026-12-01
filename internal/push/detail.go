package push

import (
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

// Messages of the error bodies that the runner makes itself.
const (
	msgDetailOff  = "agent detail is off on this host: run the sampler without --no-agents"
	msgDetailBusy = "an agent detail job already runs"
)

// detailTimeout is the longest run of one AgentDetailFn call.
const detailTimeout = 10 * time.Second

// AgentDetailFn reads the detail of the agent that owns pid. The caller
// of Run injects it, so push does not import collect or attrib.
type AgentDetailFn func(ctx context.Context, pid int32, startTS string) (schema.AgentDetail, error)

// DetailRunner runs agent_detail jobs, one at a time, and sends the
// results to the server.
type DetailRunner struct {
	fn      AgentDetailFn
	results *resultClient
	stderr  io.Writer

	mu      sync.Mutex
	running bool
	wg      sync.WaitGroup
}

// NewDetailRunner returns a runner for the server in cfg. It refuses all
// jobs when cfg.AgentDetail is nil.
func NewDetailRunner(cfg Config, client *http.Client, stderr io.Writer) *DetailRunner {
	return &DetailRunner{
		fn:      cfg.AgentDetail,
		results: newResultClient(cfg, client, stderr),
		stderr:  stderr,
	}
}

// Handle starts the job of an agent_detail message in a new goroutine and
// returns. It sends an error body for the job when it cannot start it.
func (r *DetailRunner) Handle(ctx context.Context, msg schema.ControlNextResponse) error {
	var job schema.AgentDetailPayload
	if err := json.Unmarshal(msg.Payload, &job); err != nil {
		return fmt.Errorf("agent_detail: bad payload: %w", err)
	}
	if job.JobID == "" {
		return errors.New("agent_detail: no job_id")
	}
	if r.fn == nil {
		return r.putError(ctx, job.JobID, msgDetailOff)
	}
	if !r.acquire() {
		return r.putError(ctx, job.JobID, msgDetailBusy)
	}
	r.wg.Add(1)
	go func() {
		defer r.wg.Done()
		defer r.release()
		r.run(ctx, job)
	}()
	return nil
}

// Wait blocks until the running job ends.
func (r *DetailRunner) Wait() { r.wg.Wait() }

func (r *DetailRunner) acquire() bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.running {
		return false
	}
	r.running = true
	return true
}

func (r *DetailRunner) release() {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.running = false
}

func (r *DetailRunner) run(ctx context.Context, job schema.AgentDetailPayload) {
	fctx, cancel := context.WithTimeout(ctx, detailTimeout)
	defer cancel()
	d, err := r.fn(fctx, job.PID, job.StartTS)
	if err != nil {
		d = schema.AgentDetail{
			V: schema.AgentDetailVersion, TS: schema.FormatTS(time.Now()),
			PID: job.PID, StartTS: job.StartTS, Error: err.Error(),
		}
	}
	body, err := json.Marshal(d)
	if err != nil {
		r.logErr(job.JobID, err)
		return
	}
	r.logErr(job.JobID, r.put(ctx, job.JobID, body))
}

func (r *DetailRunner) putError(ctx context.Context, jobID, message string) error {
	body, err := json.Marshal(struct {
		Error string `json:"error"`
	}{message})
	if err != nil {
		return err
	}
	return r.put(ctx, jobID, body)
}

func (r *DetailRunner) put(ctx context.Context, jobID string, body []byte) error {
	return r.results.put(ctx, "/v1/agents/"+url.PathEscape(jobID)+"/detail", body)
}

func (r *DetailRunner) logErr(jobID string, err error) {
	if err != nil {
		fmt.Fprintf(r.stderr, "push: agent detail %s: %v\n", jobID, err)
	}
}
