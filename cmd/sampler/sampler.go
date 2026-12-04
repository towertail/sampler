package main

import (
	"context"
	"sync"
	"sync/atomic"
	"time"

	"github.com/towertail/sampler/internal/collect"
	"github.com/towertail/sampler/internal/tier"
	"github.com/towertail/sampler/pkg/schema"
)

const (
	// tier2Wait is the longest time that one sample waits for a tier-2 collector.
	tier2Wait = 3 * time.Second
	// portsLimit cancels one ports run.
	portsLimit = 15 * time.Second
)

// procResult is the value of the procs runner. The agents run in it, as
// they need the process table and the CPU window of the procs.
type procResult struct {
	list   schema.ProcList
	agents *schema.AgentList
}

// sampler builds samples. Tier 1 (CPU, load, memory, swap, local disks,
// network totals, uptime) runs in the build call and starts no child
// process. Tier 2 (procs with agents, ports, health) runs in runners that
// never hold a sample for more than tier2Wait.
type sampler struct {
	opts   options
	ag     *agentState
	window atomic.Int64
	noCwd  atomic.Bool

	procs  *tier.Runner[procResult]
	ports  *tier.Runner[schema.PortList]
	health *tier.Runner[schema.HealthInfo]
}

// newSampler returns a sampler. A nil ag leaves out the agents block.
// stream is true for loops: the ports runner then runs every
// opts.portsInterval, and the samples between repeat its last value.
func newSampler(opts options, ag *agentState, stream bool) *sampler {
	s := &sampler{opts: opts, ag: ag}
	o := tier.Options{Wait: tier2Wait}
	if !opts.noProc {
		s.procs = tier.NewRunner("procs", o, s.runProcs)
	}
	if !opts.noPorts {
		po := o
		po.Limit = portsLimit
		if stream {
			po.Every = opts.portsInterval
			if po.Every <= 0 {
				po.Every = collect.DefaultPortsInterval
			}
		}
		s.ports = tier.NewRunner("ports", po, func(ctx context.Context) (schema.PortList, []string) {
			return collect.Ports(ctx, opts.portsMax)
		})
	}
	if !opts.noHealth {
		s.health = tier.NewRunner("health", o, func(context.Context) (schema.HealthInfo, []string) {
			return collect.Health()
		})
	}
	return s
}

func (s *sampler) runProcs(ctx context.Context) (procResult, []string) {
	noCwd := s.noCwd.Load()
	list, use, errs := collect.Proc(collect.ProcOptions{
		Window:  time.Duration(s.window.Load()),
		TopN:    s.opts.topN,
		ScanMax: s.opts.procScanMax,
		NoCwd:   noCwd,
	})
	res := procResult{list: list}
	if s.ag != nil && !s.opts.noAgents && !list.Skipped {
		var aerrs []string
		res.agents, aerrs = s.ag.sample(ctx, &res.list, use, noCwd)
		errs = append(errs, aerrs...)
	}
	return res, errs
}

// build collects one sample. The tier-2 runs start with the tier-1
// collectors, so the CPU and process windows overlap.
func (s *sampler) build(window time.Duration, noProcCwd bool) schema.Sample {
	s.window.Store(int64(window))
	s.noCwd.Store(noProcCwd)
	now := time.Now()

	var (
		wg        sync.WaitGroup
		c         schema.CPUInfo
		dio       schema.DiskIOInfo
		cpuErrs   []string
		ioErrs    []string
		procRes   tier.Result[procResult]
		portsRes  tier.Result[schema.PortList]
		healthRes tier.Result[schema.HealthInfo]
	)
	spawn := func(fn func()) {
		wg.Add(1)
		go func() { defer wg.Done(); fn() }()
	}
	spawn(func() { c, cpuErrs = collect.CPU(window) })
	if !s.opts.noDisk {
		spawn(func() { dio, ioErrs = collect.DiskIO(window) })
	}
	if s.procs != nil {
		spawn(func() { procRes = s.procs.Get(now) })
	}
	if s.ports != nil {
		spawn(func() { portsRes = s.ports.Get(now) })
	}
	if s.health != nil {
		spawn(func() { healthRes = s.health.Get(now) })
	}
	wg.Wait()

	var allErrs []string
	h, errs := collect.Host()
	allErrs = append(allErrs, errs...)
	allErrs = append(allErrs, cpuErrs...)

	m, sw, errs := collect.Mem()
	allErrs = append(allErrs, errs...)

	smp := schema.Sample{
		V:    schema.SchemaVersion,
		TS:   schema.FormatTS(time.Now()),
		Host: h,
		CPU:  c,
		Mem:  m,
		Swap: sw,
	}

	if !s.opts.noDisk {
		ds, errs := collect.Disk()
		allErrs = append(allErrs, errs...)
		smp.Disks = &ds
		allErrs = append(allErrs, ioErrs...)
		smp.DiskIO = &dio
	}

	if !s.opts.noNet {
		n, errs := collect.Net()
		allErrs = append(allErrs, errs...)
		smp.Net = &n
	}

	if s.procs != nil {
		allErrs = append(allErrs, procRes.Errs...)
		if procRes.Has {
			smp.Procs = &procRes.Value.list
			smp.Agents = procRes.Value.agents
		}
		if procRes.Skip != nil {
			smp.Skipped = append(smp.Skipped, *procRes.Skip)
		}
	}
	if s.ports != nil {
		allErrs = append(allErrs, portsRes.Errs...)
		if portsRes.Has {
			smp.Ports = &portsRes.Value
		}
		if portsRes.Skip != nil {
			smp.Skipped = append(smp.Skipped, *portsRes.Skip)
		}
	}
	if s.health != nil {
		allErrs = append(allErrs, healthRes.Errs...)
		if healthRes.Has {
			smp.Health = &healthRes.Value
		}
		if healthRes.Skip != nil {
			smp.Skipped = append(smp.Skipped, *healthRes.Skip)
		}
	}

	if allErrs == nil {
		allErrs = []string{}
	}
	smp.Errors = allErrs
	return smp
}
