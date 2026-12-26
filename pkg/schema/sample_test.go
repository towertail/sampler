package schema

import (
	"encoding/json"
	"strings"
	"testing"
	"time"
)

func TestSampleJSONOmit(t *testing.T) {
	zero, zero64, zeroF := 0, int64(0), 0.0
	base := Sample{V: 1, TS: FormatTS(time.Now()), Errors: []string{}}
	withHost := base
	withHost.Host = HostInfo{MachineID: "abc-123"}
	withAgents := base
	withAgents.Agents = &AgentList{Items: []AgentItem{}}
	tests := []struct {
		name   string
		v      any
		has    []string
		hasNot []string
	}{
		{"machine_id empty", base, nil, []string{`"machine_id"`}},
		{"machine_id set", withHost, []string{`"machine_id":"abc-123"`}, nil},
		{"disks and net nil", base, nil, []string{`"disks"`, `"net"`}},
		{"errors empty", base, []string{`"errors":[]`}, nil},
		{"skipped empty", base, nil, []string{`"skipped"`}},
		{"skipped set", Sample{V: 1, Skipped: []SkippedCollector{{Collector: "ports", Reason: SkipTimeout}}, Errors: []string{}}, []string{`"skipped":[{"collector":"ports","reason":"timeout"}]`}, []string{"last_ts"}},
		{"skipped last_ts", SkippedCollector{Collector: "procs", Reason: SkipBusy, LastTS: "t"}, []string{`"last_ts":"t"`, `"reason":"busy"`}, nil},
		{"volumes empty", DiskSample{Mount: "/"}, nil, []string{`"volumes"`}},
		{"volumes set", DiskSample{Mount: "/", Volumes: []string{"/Volumes/VM"}}, []string{`"volumes":["/Volumes/VM"]`}, nil},
		{"mem_pressure_pct nil", HealthInfo{}, nil, []string{"mem_pressure_pct"}},
		{"nfs crashes nil", HealthInfo{}, nil, []string{`"nfs"`, `"crashes"`}},
		{"runtime nil", DockerInfo{}, nil, []string{`"runtime"`}},
		{"nfs sources empty", NFSInfo{}, []string{`"window_s":0`, `"log":false`}, []string{`"sources"`}},
		{"nfs not_responding zero", NFSSource{Source: "OrbStack"}, nil, []string{"not_responding_per_h"}},
		{"crashes empty", CrashInfo{}, []string{`"panics_7d":0`}, []string{`"panics"`, `"error"`}},
		{"panic optional", PanicReport{TS: "t", Message: "m"}, nil, []string{"kext", "uptime_s", "os_version", "incident", "file"}},
		{"runtime socket empty", DockerRuntime{Name: RuntimeOther, State: RuntimeUnknown}, []string{`"answers":false`}, []string{`"socket"`}},
		{"proc empty", ProcSample{PID: 1, Name: "x"}, nil, []string{`"cwd"`, `"repo"`, `"parent"`, `"read_bps"`, `"write_bps"`, "gpu_pct", "agent_pid"}},
		{"proc set", ProcSample{PID: 1, Cwd: "/a", Repo: "/a", Parent: "p", ReadBps: &zero64, WriteBps: &zero64, GPUPct: &zeroF, AgentPID: 62092},
			[]string{`"cwd":"/a"`, `"repo":"/a"`, `"parent":"p"`, `"read_bps":0`, `"write_bps":0`, `"gpu_pct":0`, `"agent_pid":62092`}, nil},
		{"agents nil", base, nil, []string{`"agents"`}},
		{"agents set", withAgents, []string{`"agents"`}, nil},
		{"agent item empty", AgentItem{}, []string{`"headless":false`}, []string{`"parent_pid"`, `"session"`, `"drivers"`, `"cwd"`, `"repo"`, `"top"`}},
		{"mem_pressure_pct zero", HealthInfo{MemPressurePct: &zero}, []string{`"mem_pressure_pct":0`}, nil},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			b, err := json.Marshal(tt.v)
			if err != nil {
				t.Fatal(err)
			}
			for _, k := range tt.has {
				if !strings.Contains(string(b), k) {
					t.Errorf("missing %s: %s", k, b)
				}
			}
			for _, k := range tt.hasNot {
				if strings.Contains(string(b), k) {
					t.Errorf("unexpected %s: %s", k, b)
				}
			}
		})
	}
}

func TestFormatTSIsUTCWithMillis(t *testing.T) {
	// Ensure the format string produces RFC3339 with ms and Z suffix.
	tm := time.Date(2026, 4, 20, 19, 42, 7, 103000000, time.UTC)
	got := FormatTS(tm)
	want := "2026-04-20T19:42:07.103Z"
	if got != want {
		t.Errorf("FormatTS = %q, want %q", got, want)
	}

	// Non-UTC inputs get normalized.
	loc, _ := time.LoadLocation("America/New_York")
	tm2 := time.Date(2026, 4, 20, 15, 42, 7, 103000000, loc)
	got = FormatTS(tm2)
	if got != "2026-04-20T19:42:07.103Z" {
		t.Errorf("FormatTS non-UTC = %q", got)
	}
}
