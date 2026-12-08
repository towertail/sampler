package collect

import (
	"errors"
	"math"
	"runtime"
	"time"

	"github.com/shirou/gopsutil/v4/cpu"
	"github.com/shirou/gopsutil/v4/load"
	"github.com/towertail/sampler/pkg/schema"
)

// SampleWindow is the self-sampling interval of CPU%, disk I/O rates and
// per-process CPU%. CPU, DiskIO and Proc wait at the same time, so one
// sample takes about one window. 500ms is short enough for a fast --once
// and long enough that per-process CPU% is not noise.
const SampleWindow = 500 * time.Millisecond

func CPU(window time.Duration) (schema.CPUInfo, []string) {
	var errs []string
	c := schema.CPUInfo{}

	// Pct is the delta over the window, so --once needs no prior sample.
	start, startErr := hostTimes()
	time.Sleep(window)
	end, err := hostTimes()
	if err != nil {
		errs = append(errs, "cpu.Times: "+err.Error())
	} else {
		c.UserMs = secondsToMs(end.User)
		c.SystemMs = secondsToMs(end.System)
		c.IdleMs = secondsToMs(end.Idle)
		c.IowaitMs = secondsToMs(end.Iowait)
		c.IrqMs = secondsToMs(end.Irq) + secondsToMs(end.Softirq)
		c.NiceMs = secondsToMs(end.Nice)
		c.StealMs = secondsToMs(end.Steal)
		c.TotalMs = c.UserMs + c.SystemMs + c.IdleMs + c.IowaitMs + c.IrqMs + c.NiceMs + c.StealMs
		if startErr == nil {
			c.Pct = busyPct(start, end)
		}
	}

	cores, err := cpu.Counts(true)
	if err != nil {
		errs = append(errs, "cpu.Counts: "+err.Error())
	} else {
		c.Cores = cores
	}

	avg, err := load.Avg()
	if err != nil {
		errs = append(errs, "load.Avg: "+err.Error())
	} else if avg != nil {
		c.Load1 = avg.Load1
		c.Load5 = avg.Load5
		c.Load15 = avg.Load15
	}

	return c, errs
}

// hostTimes returns the CPU time counters of all cores together. macOS
// updates its host-wide counter late, so a short window can show no change
// and a 0% sample. The sum of the per-core counters is always current.
func hostTimes() (cpu.TimesStat, error) {
	times, err := cpu.Times(runtime.GOOS == "darwin")
	if err != nil {
		return cpu.TimesStat{}, err
	}
	if len(times) == 0 {
		return cpu.TimesStat{}, errors.New("no CPU times")
	}
	s := cpu.TimesStat{CPU: "cpu-total"}
	for _, t := range times {
		s.User += t.User
		s.System += t.System
		s.Idle += t.Idle
		s.Nice += t.Nice
		s.Iowait += t.Iowait
		s.Irq += t.Irq
		s.Softirq += t.Softirq
		s.Steal += t.Steal
		s.Guest += t.Guest
		s.GuestNice += t.GuestNice
	}
	return s, nil
}

// busyPct is the busy share of the CPU time between two reads, 0–100.
// Guest time is part of user time, so it is not counted.
func busyPct(start, end cpu.TimesStat) float64 {
	all := func(t cpu.TimesStat) float64 {
		return t.User + t.System + t.Idle + t.Nice + t.Iowait + t.Irq + t.Softirq + t.Steal
	}
	idle := func(t cpu.TimesStat) float64 { return t.Idle + t.Iowait }
	dAll := all(end) - all(start)
	if dAll <= 0 {
		return 0
	}
	dBusy := dAll - (idle(end) - idle(start))
	return math.Min(100, math.Max(0, dBusy/dAll*100))
}

func secondsToMs(s float64) int64 {
	return int64(s * 1000.0)
}
