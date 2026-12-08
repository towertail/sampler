package collect

import (
	"testing"
	"time"

	"github.com/shirou/gopsutil/v4/cpu"
)

func TestCPUPlausibleRanges(t *testing.T) {
	c, errs := CPU(50 * time.Millisecond)
	if len(errs) > 0 {
		t.Logf("non-fatal errors: %v", errs)
	}
	if c.Cores <= 0 {
		t.Errorf("cores should be > 0, got %d", c.Cores)
	}
	if c.Pct < 0 || c.Pct > 100*float64(c.Cores+1) {
		t.Errorf("pct out of range: %v (cores=%d)", c.Pct, c.Cores)
	}
	// Load averages can't be negative.
	if c.Load1 < 0 || c.Load5 < 0 || c.Load15 < 0 {
		t.Errorf("negative load avg: %+v", c)
	}
}

func TestBusyPct(t *testing.T) {
	start := cpu.TimesStat{User: 10, System: 5, Idle: 80, Iowait: 5}
	cases := []struct {
		name string
		end  cpu.TimesStat
		want float64
	}{
		{"half busy", cpu.TimesStat{User: 12, System: 6, Idle: 83, Iowait: 5}, 50},
		{"all idle", cpu.TimesStat{User: 10, System: 5, Idle: 84, Iowait: 5}, 0},
		{"iowait is idle", cpu.TimesStat{User: 11, System: 5, Idle: 81, Iowait: 7}, 25},
		{"no change", start, 0},
	}
	for _, tc := range cases {
		if got := busyPct(start, tc.end); got != tc.want {
			t.Errorf("%s: got %v, want %v", tc.name, got, tc.want)
		}
	}
}
