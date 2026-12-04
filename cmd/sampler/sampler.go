package main

import (
	"context"
	"os"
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
	// dockerWait, dockerLimit and dockerEvery set the Docker runner.
	dockerWait  = 2 * time.Second
	dockerLimit = 30 * time.Second
	dockerEvery = 60 * time.Second
	// mountsWait is the longest time that one sample waits for the mount count.
	mountsWait = time.Second
)

// procResult is the value of the procs runner. The agents run in it, as
// they need the process table and the CPU window of the procs.
type procResult struct {
	list   schema.ProcList
	agents *schema.AgentList
}

// sampler builds samples. Tier 1 (CPU, load, memory, swap, local disks,
// network totals, uptime) runs in the build call and starts no child
// process. Tier 2 (procs with agents, ports, health, mounts, Docker) runs
// in runners that never hold a sample for more than tier2Wait.
type sampler struct {
	opts   options
	ag     *agentState
	window atomic.Int64
	noCwd  atomic.Bool

	procs  *tier.Runner[procResult]
	ports  *tier.Runner[schema.PortList]
	health *tier.Runner[schema.HealthInfo]
	// mounts and docker fill the health block. docker is nil without a
	// Docker socket.
	mounts *tier.Runner[schema.MountInfo]
	docker *tier.Runner[schema.DockerInfo]
	log    *tier.Log
}

// newSampler returns a sampler. A nil ag leaves out the agents block.
// stream is true for loops: the ports runner then runs every
// opts.portsInterval, and the samples between repeat its last value.
func newSampler(opts options, ag *agentState, stream bool) *sampler {
	s := &sampler{opts: opts, ag: ag, log: tier.NewLog()}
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
		s.mounts = tier.NewRunner("mounts", tier.Options{Wait: mountsWait}, func(context.Context) (schema.MountInfo, []string) {
			return collect.Mounts()
		})
		if !opts.noDocker {
			s.docker = newDockerRunner(stream)
		}
	}
	return s
}

// newDockerRunner returns nil when the host has no Docker socket.
func newDockerRunner(stream bool) *tier.Runner[schema.DockerInfo] {
	home, _ := os.UserHomeDir()
	d, ok := collect.FindDocker(os.Getenv, home, os.Stat)
	if !ok {
		return nil
	}
	o := tier.Options{Wait: dockerWait, Limit: dockerLimit}
	if stream {
		o.Every = dockerEvery
	}
	return tier.NewRunner("docker", o, d.Collect)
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

// track runs one tier-1 collector and records its run.
func (s *sampler) track(name string, fn func() []string) []string {
	t0 := time.Now()
	errs := fn()
	result := schema.RunOK
	if len(errs) > 0 {
		result = schema.RunError
	}
	s.log.Record(name, 1, time.Since(t0), result, time.Now())
	return errs
}

// off records the collectors that a flag turns off.
func (s *sampler) off(name string, tierNo int) {
	s.log.Record(name, tierNo, 0, schema.RunOff, time.Now())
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
		mountsRes tier.Result[schema.MountInfo]
		dockerRes tier.Result[schema.DockerInfo]
	)
	spawn := func(fn func()) {
		wg.Add(1)
		go func() { defer wg.Done(); fn() }()
	}
	spawn(func() { s.track("cpu", func() []string { c, cpuErrs = collect.CPU(window); return cpuErrs }) })
	if !s.opts.noDisk {
		spawn(func() { s.track("disk_io", func() []string { dio, ioErrs = collect.DiskIO(window); return ioErrs }) })
	}
	if s.procs != nil {
		spawn(func() { procRes = s.procs.Get(now) })
	}
	if s.ports != nil {
		spawn(func() { portsRes = s.ports.Get(now) })
	}
	if s.health != nil {
		spawn(func() { healthRes = s.health.Get(now) })
		spawn(func() { mountsRes = s.mounts.Get(now) })
	}
	if s.docker != nil {
		spawn(func() { dockerRes = s.docker.Get(now) })
	}
	wg.Wait()

	var allErrs []string
	var h schema.HostInfo
	allErrs = append(allErrs, s.track("host", func() (errs []string) { h, errs = collect.Host(); return })...)
	allErrs = append(allErrs, cpuErrs...)

	var m, sw schema.MemInfo
	allErrs = append(allErrs, s.track("mem", func() (errs []string) { m, sw, errs = collect.Mem(); return })...)

	smp := schema.Sample{
		V:    schema.SchemaVersion,
		TS:   schema.FormatTS(time.Now()),
		Host: h,
		CPU:  c,
		Mem:  m,
		Swap: sw,
	}

	if !s.opts.noDisk {
		var ds []schema.DiskSample
		allErrs = append(allErrs, s.track("disks", func() (errs []string) { ds, errs = collect.Disk(); return })...)
		smp.Disks = &ds
		allErrs = append(allErrs, ioErrs...)
		smp.DiskIO = &dio
	} else {
		s.off("disks", 1)
		s.off("disk_io", 1)
	}

	if !s.opts.noNet {
		var n schema.NetInfo
		allErrs = append(allErrs, s.track("net", func() (errs []string) { n, errs = collect.Net(); return })...)
		smp.Net = &n
	} else {
		s.off("net", 1)
	}

	if s.procs != nil {
		tier.RecordResult(s.log, "procs", 2, procRes, now)
		allErrs = append(allErrs, procRes.Errs...)
		if procRes.Has {
			smp.Procs = &procRes.Value.list
			smp.Agents = procRes.Value.agents
		}
		if procRes.Skip != nil {
			smp.Skipped = append(smp.Skipped, *procRes.Skip)
		}
	} else {
		s.off("procs", 2)
	}
	if s.ports != nil {
		tier.RecordResult(s.log, "ports", 2, portsRes, now)
		allErrs = append(allErrs, portsRes.Errs...)
		if portsRes.Has {
			smp.Ports = &portsRes.Value
		}
		if portsRes.Skip != nil {
			smp.Skipped = append(smp.Skipped, *portsRes.Skip)
		}
	} else {
		s.off("ports", 2)
	}
	if s.health != nil {
		tier.RecordResult(s.log, "health", 2, healthRes, now)
		tier.RecordResult(s.log, "mounts", 2, mountsRes, now)
		allErrs = append(allErrs, healthRes.Errs...)
		allErrs = append(allErrs, mountsRes.Errs...)
		if healthRes.Skip != nil {
			smp.Skipped = append(smp.Skipped, *healthRes.Skip)
		}
		// The block carries the mount and sampler parts without a health value.
		hv := healthRes.Value
		if mountsRes.Has {
			hv.Mounts = &mountsRes.Value
		}
		if s.docker != nil {
			s.recordDocker(dockerRes, now)
			if dockerRes.Has {
				hv.Docker = &dockerRes.Value
			}
		} else if s.opts.noDocker {
			s.off("docker", 2)
		}
		info := s.log.Info(time.Now(), time.Since(now))
		hv.Sampler = &info
		smp.Health = &hv
	}

	if allErrs == nil {
		allErrs = []string{}
	}
	smp.Errors = allErrs
	return smp
}

// recordDocker marks a run that read no counts as an error.
func (s *sampler) recordDocker(res tier.Result[schema.DockerInfo], now time.Time) {
	if res.Skip == nil && res.Value.Error != "" {
		res.Errs = []string{res.Value.Error}
	}
	tier.RecordResult(s.log, "docker", 2, res, now)
}
