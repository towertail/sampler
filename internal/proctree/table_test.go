package proctree

import (
	"errors"
	"os"
	"runtime"
	"slices"
	"testing"

	"github.com/shirou/gopsutil/v4/process"
)

func pids(es []Entry) []int32 {
	var out []int32
	for _, e := range es {
		out = append(out, e.PID)
	}
	return out
}

func chain(pairs ...int32) Table {
	var es []Entry
	for i := 0; i < len(pairs); i += 2 {
		es = append(es, Entry{PID: pairs[i], PPID: pairs[i+1], StartMS: int64(pairs[i]) * 1000})
	}
	return NewTable(es)
}

func TestTableAncestors(t *testing.T) {
	tbl := chain(1, 0, 10, 1, 20, 10, 30, 20)
	got := pids(tbl.Ancestors(30))
	if want := []int32{20, 10, 1}; !slices.Equal(got, want) {
		t.Errorf("Ancestors(30) = %v, want %v", got, want)
	}
	if got := tbl.Ancestors(99); got != nil {
		t.Errorf("Ancestors(99) = %v, want nil", got)
	}
}

func TestTableAncestorsLoop(t *testing.T) {
	tbl := chain(5, 6, 6, 5)
	got := pids(tbl.Ancestors(5))
	if want := []int32{6}; !slices.Equal(got, want) {
		t.Errorf("Ancestors(5) = %v, want %v", got, want)
	}
}

func TestTableAncestorsMissingParent(t *testing.T) {
	tbl := chain(30, 20, 40, 30)
	if got := pids(tbl.Ancestors(40)); !slices.Equal(got, []int32{30}) {
		t.Errorf("Ancestors(40) = %v, want [30]", got)
	}
}

func TestTableSubtreeDeepestFirst(t *testing.T) {
	//	1 > 2 > 4 > 6
	//	  > 3 > 5
	//	      > 7
	tbl := chain(1, 0, 2, 1, 3, 1, 4, 2, 5, 3, 6, 4, 7, 3)
	got := tbl.Subtree(1)
	if len(got) != 7 {
		t.Fatalf("Subtree(1) has %d entries, want 7", len(got))
	}
	pos := map[int32]int{}
	for i, e := range got {
		pos[e.PID] = i
	}
	for _, e := range got {
		if e.PID == 1 {
			continue
		}
		if pos[e.PID] > pos[e.PPID] {
			t.Errorf("child %d comes after parent %d: %v", e.PID, e.PPID, pids(got))
		}
	}
	if got[len(got)-1].PID != 1 {
		t.Errorf("the root is not last: %v", pids(got))
	}
}

func TestTableSubtreeLoop(t *testing.T) {
	tbl := chain(5, 6, 6, 5)
	if got := tbl.Subtree(5); len(got) != 2 {
		t.Errorf("Subtree(5) = %v, want 2 entries", pids(got))
	}
}

func TestTableCheck(t *testing.T) {
	tbl := chain(1, 0, 10, 1)
	if _, err := tbl.Check(99, 0); !errors.Is(err, ErrGone) {
		t.Errorf("missing pid: err = %v, want ErrGone", err)
	}
	if _, err := tbl.Check(10, 5); !errors.Is(err, ErrReused) {
		t.Errorf("wrong start: err = %v, want ErrReused", err)
	}
	if e, err := tbl.Check(10, 10000); err != nil || e.PID != 10 {
		t.Errorf("match: got %v, %v", e, err)
	}
	if e, err := tbl.Check(10, 0); err != nil || e.PID != 10 {
		t.Errorf("start 0: got %v, %v", e, err)
	}
}

func TestStartRoundTrip(t *testing.T) {
	for _, ms := range []int64{0, 1, 1764576000123, 1764576000999} {
		got, err := ParseStart(FormatStart(ms))
		if err != nil || got != ms {
			t.Errorf("round trip of %d = %d, %v", ms, got, err)
		}
	}
	if _, err := ParseStart("nope"); err == nil {
		t.Error("ParseStart accepted a bad value")
	}
}

func TestReadTableLive(t *testing.T) {
	tbl, err := Read()
	if err != nil {
		t.Fatal(err)
	}
	e, ok := tbl.Get(int32(os.Getpid()))
	if !ok {
		t.Fatal("the test process is not in the table")
	}
	if e.PPID != int32(os.Getppid()) {
		t.Errorf("PPID = %d, want %d", e.PPID, os.Getppid())
	}
	p, err := process.NewProcess(e.PID)
	if err != nil {
		t.Fatal(err)
	}
	want, err := p.CreateTime()
	if err != nil {
		t.Fatal(err)
	}
	if e.StartMS != want {
		t.Errorf("StartMS = %d, gopsutil CreateTime = %d", e.StartMS, want)
	}
	if e.Name == "" {
		t.Error("empty name")
	}
	if runtime.GOOS != "windows" && e.UID != int32(os.Getuid()) {
		t.Errorf("UID = %d, want %d", e.UID, os.Getuid())
	}
}

func TestReadTableHasOtherUsers(t *testing.T) {
	if runtime.GOOS != "darwin" && runtime.GOOS != "linux" {
		t.Skip("unix only")
	}
	tbl, err := Read()
	if err != nil {
		t.Fatal(err)
	}
	e, ok := tbl.Get(1)
	if !ok {
		t.Fatal("pid 1 is not in the table")
	}
	if e.PPID != 0 {
		t.Errorf("pid 1 PPID = %d, want 0", e.PPID)
	}
}

func BenchmarkReadTable(b *testing.B) {
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		if _, err := Read(); err != nil {
			b.Fatal(err)
		}
	}
}
