package attrib

import (
	"context"
	"maps"
	"time"
)

// detailJob is one Detail run for a session root: the agent and the
// layers of its stack.
type detailJob struct {
	e      *entry
	r      *root
	doProf bool
	layers []Layer
	profs  []DriverProfile
	done   chan struct{}
}

// refresh starts Detail for new roots and for roots with an old cache
// entry. In sync mode it waits up to Budget for the results.
func (t *Attributor) refresh(ctx context.Context, s *scanned) {
	now := t.opts.Now()
	var jobs []*detailJob
	t.mu.Lock()
	for _, r := range s.order {
		e := t.cache[r.key()]
		if e == nil {
			e = &entry{}
		}
		if e.busy || (!e.at.IsZero() && now.Sub(e.at) < t.opts.TTL) {
			continue
		}
		j := t.newJob(r)
		if j == nil {
			continue
		}
		j.e = e
		t.cache[r.key()] = e
		e.busy = true
		jobs = append(jobs, j)
	}
	t.mu.Unlock()

	jctx := ctx
	if t.opts.Async {
		jctx = context.WithoutCancel(ctx)
	}
	for _, j := range jobs {
		j.done = make(chan struct{})
		t.wg.Add(1)
		go func() {
			defer t.wg.Done()
			defer close(j.done)
			t.runJob(jctx, j)
		}()
	}
	if t.opts.Async || len(jobs) == 0 {
		return
	}
	timer := time.NewTimer(t.opts.Budget)
	defer timer.Stop()
	for _, j := range jobs {
		select {
		case <-j.done:
		case <-timer.C:
			return
		case <-ctx.Done():
			return
		}
	}
}

// newJob returns the Detail job of a root, or nil when no process of the
// session belongs to the user of the sampler.
func (t *Attributor) newJob(r *root) *detailJob {
	j := &detailJob{r: r, doProf: r.e.UID == t.opts.UID}
	for i, l := range r.stack.layers {
		if r.stack.profs[i] != nil && r.stack.uids[i] == t.opts.UID {
			j.layers = append(j.layers, l)
			j.profs = append(j.profs, r.stack.profs[i])
		}
	}
	if !j.doProf && len(j.layers) == 0 {
		return nil
	}
	return j
}

// runJob runs the Detail calls of a job and stores the result. A panic or
// a timeout counts as a failure. The next try comes after the TTL.
func (t *Attributor) runJob(ctx context.Context, j *detailJob) {
	agent, layers, ok := t.callDetail(ctx, j)
	t.mu.Lock()
	defer t.mu.Unlock()
	j.e.busy = false
	j.e.at = t.opts.Now()
	j.e.failed = !ok
	if ok {
		j.e.agent, j.e.layers = agent, layers
	}
}

func (t *Attributor) callDetail(ctx context.Context, j *detailJob) (a Agent, ls []Layer, ok bool) {
	defer func() {
		if recover() != nil {
			ok = false
		}
	}()
	a = j.r.agent
	if j.doProf {
		c, cancel := context.WithTimeout(ctx, DefaultDetailTimeout)
		defer cancel()
		a = j.r.prof.Detail(c, j.r.agent)
		if c.Err() != nil {
			return a, nil, false
		}
	}
	for i, l := range j.layers {
		c, cancel := context.WithTimeout(ctx, DefaultDetailTimeout)
		l = j.profs[i].Detail(c, l)
		err := c.Err()
		cancel()
		if err != nil {
			return a, nil, false
		}
		ls = append(ls, l)
	}
	return a, ls, true
}

// detailNow runs Detail for the session of r at once, with no cache. The
// result goes into a temporary entry that build reads.
func (t *Attributor) detailNow(ctx context.Context, s *scanned, r *root) {
	top := s.roots[r.top]
	todo := []*root{top}
	if r != top {
		todo = append(todo, r)
	}
	for _, x := range todo {
		j := t.newJob(x)
		if j == nil {
			continue
		}
		if x != top {
			j.layers, j.profs = nil, nil
		}
		a, ls, ok := t.callDetail(ctx, j)
		if ok {
			x.agent = mergeAgent(x.agent, a)
			if x == top {
				x.stack.layers = mergeLayers(x.stack.layers, ls)
			}
		}
	}
}

// mergeAgent keeps the fresh value of each field and fills the empty
// fields from the cached detail.
func mergeAgent(fresh, cached Agent) Agent {
	fill := func(dst *string, src string) {
		if *dst == "" {
			*dst = src
		}
	}
	fill(&fresh.SessionID, cached.SessionID)
	fill(&fresh.Title, cached.Title)
	fill(&fresh.Status, cached.Status)
	fill(&fresh.Version, cached.Version)
	fill(&fresh.Model, cached.Model)
	fill(&fresh.Cwd, cached.Cwd)
	fill(&fresh.Ref, cached.Ref)
	fresh.Headless = fresh.Headless || cached.Headless
	return fresh
}

// mergeLayers adds the Ctx of the cached layers to the fresh layers. A
// fresh key wins. The result is a copy.
func mergeLayers(fresh, cached []Layer) []Layer {
	out := make([]Layer, len(fresh))
	for i, l := range fresh {
		out[i] = l
		for _, c := range cached {
			if c.Kind != l.Kind || c.PID != l.PID || c.StartMS != l.StartMS || len(c.Ctx) == 0 {
				continue
			}
			ctx := maps.Clone(c.Ctx)
			maps.Copy(ctx, l.Ctx)
			out[i].Ctx = ctx
			break
		}
	}
	return out
}
