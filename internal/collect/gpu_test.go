package collect

import (
	"errors"
	"math"
	"os"
	"reflect"
	"testing"
	"time"

	"github.com/towertail/sampler/pkg/schema"
)

func TestParseIORegGPU(t *testing.T) {
	raw, err := os.ReadFile("testdata/ioreg-accelerator.plist")
	if err != nil {
		t.Fatal(err)
	}
	got, err := parseIORegGPU(raw)
	if err != nil {
		t.Fatal(err)
	}
	want := []gpuClient{
		{ID: 4294971351, PID: 421, NS: 0}, // WindowServer, empty AppUsage
		{ID: 4294971355, PID: 421, NS: 0 + 13994552447333 + 26240666},
		{ID: 4294971658, PID: 708, NS: 246176750},
		{ID: 4294971903, PID: 690, NS: 1109825083 + 74030996708},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %+v\nwant %+v", got, want)
	}
}

func TestParseIORegGPUSkipsClientWithoutCreator(t *testing.T) {
	const doc = `<?xml version="1.0" encoding="UTF-8"?>
<plist version="1.0"><array><dict>
<key>IORegistryEntryChildren</key><array>
<dict><key>IORegistryEntryID</key><integer>1</integer><key>AppUsage</key><array/></dict>
<dict><key>IORegistryEntryID</key><integer>2</integer><key>IOUserClientCreator</key><string>pid 7, x</string></dict>
<dict><key>IORegistryEntryID</key><integer>3</integer><key>IOUserClientCreator</key><string>kernel_task</string><key>AppUsage</key><array/></dict>
<dict><key>IORegistryEntryID</key><integer>4</integer><key>IOUserClientCreator</key><string>pid 9, y</string><key>AppUsage</key><array/></dict>
</array></dict></array></plist>`
	got, err := parseIORegGPU([]byte(doc))
	if err != nil {
		t.Fatal(err)
	}
	if want := []gpuClient{{ID: 4, PID: 9}}; !reflect.DeepEqual(got, want) {
		t.Fatalf("got %+v, want %+v", got, want)
	}
}

func TestParseIORegGPUBadXML(t *testing.T) {
	for _, doc := range []string{"", "not xml", "<plist><array><dict>"} {
		if _, err := parseIORegGPU([]byte(doc)); err == nil {
			t.Errorf("no error for %q", doc)
		}
	}
}

func TestGPUPercents(t *testing.T) {
	t0 := time.Unix(1000, 0)
	a := gpuReading{At: t0, Clients: []gpuClient{
		{ID: 1, PID: 10, NS: 1000},
		{ID: 2, PID: 10, NS: 5000},
		{ID: 3, PID: 20, NS: 100}, // missing in b
		{ID: 4, PID: 30, NS: 900}, // counter goes down
	}}
	const ms = uint64(time.Millisecond)
	b := gpuReading{At: t0.Add(time.Second), Clients: []gpuClient{
		{ID: 1, PID: 10, NS: 1000 + 500*ms},
		{ID: 2, PID: 10, NS: 5000 + 500*ms},
		{ID: 4, PID: 30, NS: 100},
		{ID: 5, PID: 40, NS: 999 * ms}, // new in b
	}}
	got := gpuPercents(a, b)
	if len(got) != 1 || math.Abs(got[10]-100) > 1e-9 {
		t.Fatalf("got %v, want only pid 10 at 100", got)
	}
}

func TestGPUPercentsNoWall(t *testing.T) {
	r := gpuReading{At: time.Unix(1, 0), Clients: []gpuClient{{ID: 1, PID: 1, NS: 5}}}
	if got := gpuPercents(r, r); len(got) != 0 {
		t.Fatalf("got %v, want none", got)
	}
}

// fakeGPU returns one reading for each call. A call after the last one
// repeats the last.
type fakeGPU struct {
	reads [][]gpuClient
	err   error
	calls int
}

func (f *fakeGPU) ReadGPU() ([]gpuClient, error) {
	i := min(f.calls, len(f.reads)-1)
	f.calls++
	if f.err != nil {
		return nil, f.err
	}
	return f.reads[i], nil
}

func gpuScanProcs() []*fakeProc {
	var procs []*fakeProc
	for _, pid := range []int32{10, 20} {
		p := newFakeProc(pid, "p")
		p.reads = []uint64{0, 0}
		procs = append(procs, p)
	}
	return procs
}

func TestProcScanGPUFromTwoReadings(t *testing.T) {
	scan := fakeScan(ProcOptions{Window: 200 * time.Millisecond}, gpuScanProcs()...)
	scan.gpu = &fakeGPU{reads: [][]gpuClient{
		{{ID: 1, PID: 10, NS: 1000}},
		{{ID: 1, PID: 10, NS: 1000 + uint64(20*time.Millisecond)}},
	}}
	list, _, errs := scan.run()
	if len(errs) != 0 {
		t.Fatalf("errs = %v", errs)
	}
	for _, it := range list.Items {
		switch it.PID {
		case 10:
			if it.GPUPct == nil || math.Abs(*it.GPUPct-10) > 1e-6 {
				t.Errorf("pid 10: GPUPct = %v, want 10", it.GPUPct)
			}
		case 20:
			if it.GPUPct != nil {
				t.Errorf("pid 20: GPUPct = %v, want nil", *it.GPUPct)
			}
		}
	}
}

func TestProcScanNoGPUReader(t *testing.T) {
	list, _, errs := fakeScan(ProcOptions{Window: time.Millisecond}, gpuScanProcs()...).run()
	if len(errs) != 0 {
		t.Fatalf("errs = %v", errs)
	}
	for _, it := range list.Items {
		if it.GPUPct != nil {
			t.Errorf("pid %d: GPUPct = %v, want nil", it.PID, *it.GPUPct)
		}
	}
}

func TestProcScanGPUReadError(t *testing.T) {
	scan := fakeScan(ProcOptions{Window: time.Millisecond}, gpuScanProcs()...)
	scan.gpu = &fakeGPU{err: errors.New("boom")}
	list, _, errs := scan.run()
	if len(errs) != 1 || errs[0] != "gpu: boom" {
		t.Fatalf("errs = %v, want one gpu line", errs)
	}
	for _, it := range list.Items {
		if it.GPUPct != nil {
			t.Errorf("pid %d: GPUPct = %v, want nil", it.PID, *it.GPUPct)
		}
	}
}

func TestUnionTopNAddsTopGPU(t *testing.T) {
	f := func(v float64) *float64 { return &v }
	items := []schema.ProcSample{
		{PID: 1, CPUPct: 90, RSS: 100},
		{PID: 2, CPUPct: 80, RSS: 90},
		{PID: 3, CPUPct: 1, RSS: 1, GPUPct: f(40)},
		{PID: 4, CPUPct: 1, RSS: 1, GPUPct: f(0)},
		{PID: 5, CPUPct: 1, RSS: 1},
		{PID: 6, CPUPct: 1, RSS: 1, GPUPct: f(2)},
	}
	out := unionTopN(items, 1, 0, 1)
	got := map[int32]bool{}
	for _, p := range out {
		got[p.PID] = true
	}
	if len(out) != 2 || !got[1] || !got[3] {
		t.Fatalf("want PIDs 1,3, got %+v", out)
	}
	if out = unionTopN(items, 1, 0, 0); len(out) != 1 {
		t.Fatalf("gpuN 0 must add no row, got %+v", out)
	}
}
