package attrib

import (
	"maps"
	"math"
	"slices"

	"github.com/towertail/sampler/internal/proctree"
	"github.com/towertail/sampler/pkg/schema"
)

// session is a top-level root with its sub-agents.
type session struct {
	roots []*root
	cpu   float64
	rss   int64
}

// build makes the list: items for the active sessions, idle sums and
// idle rows for the others.
func (t *Attributor) build(s *scanned, noCwd bool) Result {
	t.mu.Lock()
	for _, r := range s.order {
		if e := t.cache[r.key()]; e != nil {
			t.applyEntry(r, e)
		}
	}
	t.mu.Unlock()

	list := schema.AgentList{Items: []schema.AgentItem{}}
	var idleRows []schema.AgentIdleItem
	for _, ss := range s.sessions() {
		list.Total++
		cpu, rss, procs := 0.0, int64(0), 0
		for _, r := range ss.roots {
			cpu += r.cpu
			rss += r.rss
			procs += r.procs
		}
		list.CPUPct += cpu
		list.RSS += rss
		list.Procs += procs
		if cpu >= t.opts.MinCPU || rss >= t.opts.MinRSS {
			list.Active++
			for _, r := range ss.roots {
				list.Items = append(list.Items, t.item(s, r, noCwd))
			}
			continue
		}
		list.Idle.Count++
		list.Idle.CPUPct += cpu
		list.Idle.RSS += rss
		for _, r := range ss.roots {
			idleRows = append(idleRows, t.idleItem(s, r))
		}
	}
	slices.SortFunc(list.Items, func(a, b schema.AgentItem) int {
		return cmpDesc(a.CPUPct, b.CPUPct, a.PID, b.PID)
	})
	slices.SortFunc(idleRows, func(a, b schema.AgentIdleItem) int {
		return cmpDesc(a.CPUPct, b.CPUPct, a.PID, b.PID)
	})
	if len(idleRows) > MaxIdleItems {
		idleRows = idleRows[:MaxIdleItems]
	}
	list.Idle.Items = idleRows
	list.CPUPct = round2(list.CPUPct)
	list.Idle.CPUPct = round2(list.Idle.CPUPct)

	owner := make(map[int32]int32, len(s.owner))
	maps.Copy(owner, s.owner)
	return Result{List: list, Owner: owner}
}

// cmpDesc sorts by value, highest first, then by pid.
func cmpDesc(a, b float64, pa, pb int32) int {
	switch {
	case a > b:
		return -1
	case a < b:
		return 1
	}
	return int(pa) - int(pb)
}

func round2(v float64) float64 { return math.Round(v*100) / 100 }

// sessions groups the roots by top-level root, in pid order.
func (s *scanned) sessions() []*session {
	var out []*session
	at := map[int32]*session{}
	for _, r := range s.order {
		if r.parent == 0 {
			ss := &session{}
			at[r.e.PID] = ss
			out = append(out, ss)
		}
	}
	for _, r := range s.order {
		if ss := at[r.top]; ss != nil {
			ss.roots = append(ss.roots, r)
		}
	}
	return out
}

// applyEntry merges the cached detail of a root into its fresh data.
func (t *Attributor) applyEntry(r *root, e *entry) {
	if e.at.IsZero() {
		return
	}
	r.agent = mergeAgent(r.agent, e.agent)
	if len(r.stack.layers) > 0 {
		r.stack.layers = mergeLayers(r.stack.layers, e.layers)
	}
}

// item makes the full item of a root.
func (t *Attributor) item(s *scanned, r *root, noCwd bool) schema.AgentItem {
	a := r.agent
	it := schema.AgentItem{
		PID:       r.e.PID,
		StartTS:   proctree.FormatStart(r.e.StartMS),
		Kind:      a.Kind,
		Headless:  a.Headless,
		ParentPID: r.parent,
		Session:   sessionOf(a, false),
		CPUPct:    round2(r.cpu),
		RSS:       r.rss,
		Procs:     r.procs,
	}
	if r.best != nil {
		top := *r.best
		it.Top = &top
	}
	if !noCwd {
		it.Cwd = a.Cwd
		if a.Cwd != "" && t.opts.Repo != nil {
			it.Repo = t.opts.Repo(a.Cwd)
		}
	}
	st := s.roots[r.top].stack
	for i, l := range st.layers {
		d := schema.AgentDriver{Kind: l.Kind, PID: l.PID, Primary: i == st.primary, Ctx: l.Ctx}
		if l.StartMS != 0 {
			d.StartTS = proctree.FormatStart(l.StartMS)
		}
		it.Drivers = append(it.Drivers, d)
	}
	return it
}

// idleItem makes the short row of an idle root.
func (t *Attributor) idleItem(s *scanned, r *root) schema.AgentIdleItem {
	a := r.agent
	row := schema.AgentIdleItem{
		PID:       r.e.PID,
		StartTS:   proctree.FormatStart(r.e.StartMS),
		Kind:      a.Kind,
		Headless:  a.Headless,
		ParentPID: r.parent,
		Session:   sessionOf(a, true),
		CPUPct:    round2(r.cpu),
		RSS:       r.rss,
	}
	st := s.roots[r.top].stack
	if st.primary >= 0 {
		row.Driver = st.layers[st.primary].Kind
	}
	return row
}

// sessionOf returns the wire session, or nil when it has no value. A
// short session has only the id, the title and the status.
func sessionOf(a Agent, short bool) *schema.AgentSession {
	ss := schema.AgentSession{ID: a.SessionID, Title: a.Title, Status: a.Status}
	if !short {
		ss.Version, ss.Model = a.Version, a.Model
	}
	if ss == (schema.AgentSession{}) {
		return nil
	}
	return &ss
}
