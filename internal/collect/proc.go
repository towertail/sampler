package collect

import (
	"errors"
	"os"
	"sort"
	"strings"
	"time"

	"github.com/shirou/gopsutil/v4/cpu"
	"github.com/shirou/gopsutil/v4/process"
	"github.com/towertail/sampler/internal/proctree"
	"github.com/towertail/sampler/pkg/schema"
)

// DefaultProcScanMax is the process count above which Proc skips the
// per-process scan. The scan costs about 0.6 ms per process, so 10k
// processes take about 6 s, close to the client's 10 s timeout.
const DefaultProcScanMax = 10000

// DefaultProcTopN is the default cap of the process list. A sample then
// has 40 to 90 rows.
const DefaultProcTopN = 40

// DefaultProcTopIO is the number of rows that the top by I/O rate adds
// to the top N by CPU% and by RSS.
const DefaultProcTopIO = 10

// DefaultProcTopGPU is the number of rows that the top by GPU% adds to
// the top N by CPU% and by RSS.
const DefaultProcTopGPU = 5

// ProcOptions are the inputs of Proc.
type ProcOptions struct {
	// Window is the time between the two snapshots.
	Window time.Duration
	// TopN caps the list. 0 returns every process.
	TopN int
	// ScanMax is the process count above which Proc skips the scan.
	// 0 or less disables the limit.
	ScanMax int
	// NoCwd skips the working folder and the repo.
	NoCwd bool
}

// procInfo is the part of a process that the scan reads.
type procInfo interface {
	PID() int32
	Name() (string, error)
	Times() (*cpu.TimesStat, error)
	IOCounters() (*process.IOCountersStat, error)
	MemoryInfo() (*process.MemoryInfoStat, error)
	Ppid() (int32, error)
	Username() (string, error)
	Cmdline() (string, error)
	NumThreads() (int32, error)
	CreateTime() (int64, error)
	Cwd() (string, error)
}

type gopsProc struct{ *process.Process }

func (p gopsProc) PID() int32 { return p.Pid }

// Proc enumerates processes and returns the union of the top N by CPU%,
// the top N by RSS, the top DefaultProcTopIO by I/O rate and the top
// DefaultProcTopGPU by GPU%, deduped by PID. The caller should use DefaultProcTopN as the default TopN. When the host has
// more than ScanMax processes, Proc returns only the count with Skipped
// set.
//
// CPU% and the I/O rate need two snapshots, so Proc blocks for roughly
// Window (same pattern as cpu.Percent). The two full passes read only
// what ranks the rows. The detail fields come after the cut, for the kept
// rows only. On macOS, non-root processes outside the user's own only
// return partial info via sysctl kinfo_proc.
//
// The map has the usage of each visible process before the top-N cut. It
// is nil when the scan is skipped or fails.
func Proc(o ProcOptions) (schema.ProcList, map[int32]proctree.Usage, []string) {
	return newProcScan(o, func() ([]procInfo, error) {
		ps, err := process.Processes()
		out := make([]procInfo, len(ps))
		for i, p := range ps {
			out[i] = gopsProc{p}
		}
		return out, err
	}).run()
}

// ProcPIDs scans only the processes in pids, with no top-N cut. It gives
// one error line when no pid is left.
func ProcPIDs(o ProcOptions, pids []int32) (schema.ProcList, []string) {
	o.TopN = 0
	scan := newProcScan(o, func() ([]procInfo, error) {
		var out []procInfo
		for _, pid := range pids {
			if p, err := process.NewProcess(pid); err == nil {
				out = append(out, gopsProc{p})
			}
		}
		if len(out) == 0 {
			return nil, errors.New("no process is left")
		}
		return out, nil
	})
	scan.gpu = nil    // agent detail rows need no GPU
	scan.selfPID = -1 // the caller asked for these pids, so none is hidden
	list, _, errs := scan.run()
	return list, errs
}

func newProcScan(o ProcOptions, list func() ([]procInfo, error)) procScan {
	return procScan{
		opts:    o,
		list:    list,
		now:     time.Now,
		sleep:   time.Sleep,
		repos:   newRepoFinder(repoBudget),
		selfPID: int32(os.Getpid()),
		gpu:     newGPUReader(),
	}
}

type procScan struct {
	opts    ProcOptions
	list    func() ([]procInfo, error)
	now     func() time.Time
	sleep   func(time.Duration)
	repos   *repoFinder
	selfPID int32
	gpu     gpuReader // nil: no GPU data
}

// procSnap is the first snapshot of one process.
type procSnap struct {
	p     procInfo
	cpu   float64
	at    time.Time
	r, w  uint64
	hasIO bool
}

func (s procScan) run() (schema.ProcList, map[int32]proctree.Usage, []string) {
	var errs []string
	list := schema.ProcList{
		Root: isElevated(),
		TopN: s.opts.TopN,
	}

	procs, err := s.list()
	if err != nil {
		errs = append(errs, "process.Processes: "+err.Error())
		list.Items = []schema.ProcSample{}
		return list, nil, errs
	}
	list.Total = len(procs)
	if s.opts.ScanMax > 0 && list.Total > s.opts.ScanMax {
		list.Skipped = true
		list.Items = []schema.ProcSample{}
		return list, nil, errs
	}

	// The GPU reads surround the CPU window. A failed read leaves GPUPct nil.
	var gpuA gpuReading
	gpuOK := s.gpu != nil
	if gpuOK {
		if gpuA, gpuOK = s.readGPU(&errs); !gpuOK {
			gpuA = gpuReading{}
		}
	}

	// First pass: snapshot CPU times and I/O counters. The sampler hides
	// itself: it would always rank near the top for the work it does in
	// the window. The filter matches the PID and the name, so a stray
	// sibling `towertail-sampler` does not show either.
	names := make(map[int32]string, len(procs))
	firsts := make([]procSnap, 0, len(procs))
	for _, p := range procs {
		name, nameErr := p.Name()
		if nameErr == nil {
			names[p.PID()] = name
		}
		if p.PID() == s.selfPID || strings.TrimSuffix(name, ".exe") == "towertail-sampler" {
			continue
		}
		t, err := p.Times()
		if err != nil {
			// The process may have died, or may be closed to us
			// (macOS). Skip it: one error line each would flood errors[].
			continue
		}
		f := procSnap{p: p, cpu: t.Total(), at: s.now()}
		if io, err := p.IOCounters(); err == nil && io != nil {
			f.r, f.w, f.hasIO = io.ReadBytes, io.WriteBytes, true
		}
		firsts = append(firsts, f)
	}

	s.sleep(s.opts.Window)

	var gpuPct map[int32]float64
	if gpuOK {
		if gpuB, ok := s.readGPU(&errs); ok {
			gpuPct = gpuPercents(gpuA, gpuB)
		}
	}

	items := make([]schema.ProcSample, 0, len(firsts))
	byPID := make(map[int32]procInfo, len(firsts))
	for _, f := range firsts {
		t, err := f.p.Times()
		if err != nil {
			continue
		}
		io, ioErr := f.p.IOCounters()
		dt := s.now().Sub(f.at).Seconds()
		if dt <= 0 {
			dt = s.opts.Window.Seconds()
		}
		busy := t.Total() - f.cpu
		cpuPct := 0.0
		if busy > 0 && dt > 0 {
			cpuPct = (busy / dt) * 100.0
		}

		item := schema.ProcSample{
			PID:    f.p.PID(),
			Name:   names[f.p.PID()],
			CPUPct: cpuPct,
		}
		if v, ok := gpuPct[f.p.PID()]; ok {
			item.GPUPct = &v
		}
		if mi, err := f.p.MemoryInfo(); err == nil && mi != nil {
			item.RSS = int64(mi.RSS)
		}
		// Per-process disk I/O: requires /proc/<pid>/io read access on
		// Linux (owning-user or CAP_SYS_PTRACE). Unimplemented on Darwin
		// in gopsutil. When unavailable, leave fields nil so the Mac
		// app can distinguish "truly zero" from "no visibility."
		if ioErr == nil && io != nil {
			rb := int64(io.ReadBytes)
			wb := int64(io.WriteBytes)
			item.ReadBytes = &rb
			item.WriteBytes = &wb
			if f.hasIO && io.ReadBytes >= f.r && io.WriteBytes >= f.w {
				rbps := int64(float64(io.ReadBytes-f.r) / dt)
				wbps := int64(float64(io.WriteBytes-f.w) / dt)
				item.ReadBps = &rbps
				item.WriteBps = &wbps
			}
		}

		items = append(items, item)
		byPID[item.PID] = f.p
	}
	list.Visible = len(items)
	use := make(map[int32]proctree.Usage, len(items))
	for _, it := range items {
		use[it.PID] = proctree.Usage{Name: it.Name, CPUPct: it.CPUPct, RSS: it.RSS}
	}

	if s.opts.TopN > 0 && len(items) > s.opts.TopN {
		items = unionTopN(items, s.opts.TopN, DefaultProcTopIO, DefaultProcTopGPU)
	}

	// Detail pass: best-effort fields for the kept rows only. Do not grow
	// errors[] for each failure: there can be hundreds.
	//
	// NOTE: intentionally NOT calling p.Status() here. On macOS gopsutil
	// shells out to /bin/ps per PID for Status(), which spawns hundreds
	// of short-lived subprocesses per sample and makes the sampler flicker
	// all over Activity Monitor. We don't surface process state in the
	// UI, so pay the cost only if that changes.
	var cwds []string
	for i := range items {
		it := &items[i]
		p := byPID[it.PID]
		if ppid, err := p.Ppid(); err == nil {
			it.PPID = ppid
			it.Parent = names[ppid]
		}
		if user, err := p.Username(); err == nil {
			it.User = user
		}
		if cmd, err := p.Cmdline(); err == nil {
			it.Cmd = cmd
		}
		if n, err := p.NumThreads(); err == nil {
			it.Threads = n
		}
		if ct, err := p.CreateTime(); err == nil && ct > 0 {
			it.StartTS = schema.FormatTS(time.UnixMilli(ct))
		}
		if s.opts.NoCwd {
			continue
		}
		if cwd, err := p.Cwd(); err == nil {
			it.Cwd = cwd
			cwds = append(cwds, cwd)
		}
	}
	if !s.opts.NoCwd {
		roots := s.repos.Roots(cwds)
		for i := range items {
			items[i].Repo = roots[items[i].Cwd]
		}
	}

	// Stable presentation order: CPU% desc, tiebreak RSS desc, then PID.
	sort.SliceStable(items, func(i, j int) bool {
		if items[i].CPUPct != items[j].CPUPct {
			return items[i].CPUPct > items[j].CPUPct
		}
		if items[i].RSS != items[j].RSS {
			return items[i].RSS > items[j].RSS
		}
		return items[i].PID < items[j].PID
	})

	list.Items = items
	return list, use, errs
}

// readGPU reads the GPU clients and stamps the reading. A failure adds
// one line to errs.
func (s procScan) readGPU(errs *[]string) (gpuReading, bool) {
	clients, err := s.gpu.ReadGPU()
	if err != nil {
		*errs = append(*errs, "gpu: "+err.Error())
		return gpuReading{}, false
	}
	return gpuReading{At: s.now(), Clients: clients}, true
}

// unionTopN returns the union of the top n by CPU%, the top n by RSS, the
// top ioN by I/O rate and the top gpuN by GPU%, deduped by PID. A row
// without a rate, or with a zero rate, does not count for the I/O or GPU
// ranking. Size is between n and 2n+ioN+gpuN.
func unionTopN(items []schema.ProcSample, n, ioN, gpuN int) []schema.ProcSample {
	byCPU := make([]schema.ProcSample, len(items))
	byRSS := make([]schema.ProcSample, len(items))
	copy(byCPU, items)
	copy(byRSS, items)
	sort.SliceStable(byCPU, func(i, j int) bool { return byCPU[i].CPUPct > byCPU[j].CPUPct })
	sort.SliceStable(byRSS, func(i, j int) bool { return byRSS[i].RSS > byRSS[j].RSS })
	if n > len(byCPU) {
		n = len(byCPU)
	}
	seen := make(map[int32]struct{}, 2*n+ioN+gpuN)
	out := make([]schema.ProcSample, 0, 2*n+ioN+gpuN)
	add := func(p schema.ProcSample) {
		if _, dup := seen[p.PID]; dup {
			return
		}
		seen[p.PID] = struct{}{}
		out = append(out, p)
	}
	for _, p := range byCPU[:n] {
		add(p)
	}
	for _, p := range byRSS[:n] {
		add(p)
	}
	if ioN > 0 {
		byIO := make([]schema.ProcSample, 0, len(items))
		for _, p := range items {
			if ioRate(p) > 0 {
				byIO = append(byIO, p)
			}
		}
		sort.SliceStable(byIO, func(i, j int) bool { return ioRate(byIO[i]) > ioRate(byIO[j]) })
		for _, p := range byIO[:min(ioN, len(byIO))] {
			add(p)
		}
	}
	if gpuN > 0 {
		byGPU := make([]schema.ProcSample, 0, len(items))
		for _, p := range items {
			if p.GPUPct != nil && *p.GPUPct > 0 {
				byGPU = append(byGPU, p)
			}
		}
		sort.SliceStable(byGPU, func(i, j int) bool { return *byGPU[i].GPUPct > *byGPU[j].GPUPct })
		for _, p := range byGPU[:min(gpuN, len(byGPU))] {
			add(p)
		}
	}
	return out
}

// ioRate is ReadBps+WriteBps. A missing rate counts as 0.
func ioRate(p schema.ProcSample) int64 {
	var sum int64
	if p.ReadBps != nil {
		sum += *p.ReadBps
	}
	if p.WriteBps != nil {
		sum += *p.WriteBps
	}
	return sum
}
