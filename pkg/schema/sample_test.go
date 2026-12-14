package schema

import (
	"encoding/json"
	"strings"
	"testing"
	"time"
)

func TestSampleJSONOmit(t *testing.T) {
	zero := 0
	base := Sample{V: 1, TS: FormatTS(time.Now()), Errors: []string{}}
	withHost := base
	withHost.Host = HostInfo{MachineID: "abc-123"}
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

func TestProcSampleFolderKeysOmitWhenEmpty(t *testing.T) {
	b, err := json.Marshal(ProcSample{PID: 1, Name: "x"})
	if err != nil {
		t.Fatal(err)
	}
	for _, k := range []string{"cwd", "repo", "parent", "read_bps", "write_bps"} {
		if strings.Contains(string(b), `"`+k+`"`) {
			t.Errorf("empty sample has key %q: %s", k, b)
		}
	}
	zero := int64(0)
	b, err = json.Marshal(ProcSample{PID: 1, Cwd: "/a", Repo: "/a", Parent: "p", ReadBps: &zero, WriteBps: &zero})
	if err != nil {
		t.Fatal(err)
	}
	for _, k := range []string{`"cwd":"/a"`, `"repo":"/a"`, `"parent":"p"`, `"read_bps":0`, `"write_bps":0`} {
		if !strings.Contains(string(b), k) {
			t.Errorf("sample misses %s: %s", k, b)
		}
	}
}

func TestProcSampleGPUPctOmit(t *testing.T) {
	b, _ := json.Marshal(ProcSample{PID: 1, Name: "x"})
	if strings.Contains(string(b), "gpu_pct") {
		t.Errorf("nil GPUPct has a key: %s", b)
	}
	zero := 0.0
	b, _ = json.Marshal(ProcSample{PID: 1, Name: "x", GPUPct: &zero})
	if !strings.Contains(string(b), `"gpu_pct":0`) {
		t.Errorf("zero GPUPct has no key: %s", b)
	}
}

func TestProcSampleAgentPIDOmit(t *testing.T) {
	b, _ := json.Marshal(ProcSample{PID: 1, Name: "x"})
	if strings.Contains(string(b), "agent_pid") {
		t.Errorf("zero agent_pid is in the output: %s", b)
	}
	b, _ = json.Marshal(ProcSample{PID: 1, Name: "x", AgentPID: 62092})
	if !strings.Contains(string(b), `"agent_pid":62092`) {
		t.Errorf("agent_pid is missing: %s", b)
	}
}

func TestSampleAgentsOmit(t *testing.T) {
	s := Sample{V: 1, Errors: []string{}}
	b, _ := json.Marshal(s)
	if strings.Contains(string(b), `"agents"`) {
		t.Errorf("nil Agents gives the key: %s", b)
	}
	s.Agents = &AgentList{Items: []AgentItem{}}
	b, _ = json.Marshal(s)
	if !strings.Contains(string(b), `"agents"`) {
		t.Errorf("Agents key is missing: %s", b)
	}
}
