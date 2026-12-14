package main

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/urfave/cli/v3"

	"github.com/towertail/sampler/internal/collect"
	"github.com/towertail/sampler/internal/daemon"
	"github.com/towertail/sampler/internal/tier"
	"github.com/towertail/sampler/internal/version"
	"github.com/towertail/sampler/pkg/schema"
)

func TestRunVersion(t *testing.T) {
	oldV, oldSHA := version.Version, version.SHA
	t.Cleanup(func() { version.Version, version.SHA = oldV, oldSHA })
	version.Version, version.SHA = "1.2.3", "abc1234"

	const want = "towertail-sampler 1.2.3+abc1234\n"
	for _, arg := range []string{"--version", "-V", "version"} {
		t.Run(arg, func(t *testing.T) {
			var out, errb bytes.Buffer
			if code := run([]string{arg}, &out, &errb); code != 0 {
				t.Fatalf("exit = %d, stderr=%s", code, errb.String())
			}
			if out.String() != want {
				t.Errorf("got %q, want %q", out.String(), want)
			}
		})
	}
}

func TestRunSelfCheck(t *testing.T) {
	var out, errb bytes.Buffer
	code := run([]string{"--self-check"}, &out, &errb)
	if code != 0 {
		t.Fatalf("exit = %d, stderr=%s", code, errb.String())
	}
	if strings.TrimSpace(out.String()) != "ok" {
		t.Errorf("expected 'ok', got %q", out.String())
	}
}

func TestRunOnce(t *testing.T) {
	baseKeys := []string{"ts", "host", "cpu", "mem", "swap", "errors"}
	tests := []struct {
		name  string
		args  []string
		check func(t *testing.T, m map[string]any)
	}{
		{"default", nil, func(t *testing.T, m map[string]any) {
			if v, ok := m["v"].(float64); !ok || int(v) != 1 {
				t.Errorf("v != 1: %v", m["v"])
			}
			for _, k := range baseKeys {
				if _, ok := m[k]; !ok {
					t.Errorf("missing key %q", k)
				}
			}
		}},
		{"once", []string{"--once"}, func(t *testing.T, m map[string]any) {
			for _, k := range baseKeys {
				if _, ok := m[k]; !ok {
					t.Errorf("missing key %q", k)
				}
			}
		}},
		{"no-disk-no-net", []string{"--once", "--no-disk", "--no-net"}, func(t *testing.T, m map[string]any) {
			for _, k := range []string{"disks", "net"} {
				if _, ok := m[k]; ok {
					t.Errorf("%q should be omitted", k)
				}
			}
		}},
		{"top-n", []string{"--once", "--top-n", "5"}, func(t *testing.T, m map[string]any) {
			procs, ok := m["procs"].(map[string]any)
			if !ok {
				t.Fatalf("expected procs object, got: %v", m["procs"])
			}
			if procs["top_n"] != float64(5) {
				t.Errorf("top_n: got %v want 5", procs["top_n"])
			}
			items, _ := procs["items"].([]any)
			// Top 5 by CPU, top 5 by RSS and top 10 by I/O.
			if len(items) == 0 || len(items) > 20 {
				t.Errorf("want 1 to 20 items, got %d", len(items))
			}
		}},
		{"top-n-default", []string{"--once"}, func(t *testing.T, m map[string]any) {
			procs, ok := m["procs"].(map[string]any)
			if !ok {
				t.Fatalf("expected procs object, got: %v", m["procs"])
			}
			if procs["top_n"] != float64(collect.DefaultProcTopN) {
				t.Errorf("top_n: got %v want %d", procs["top_n"], collect.DefaultProcTopN)
			}
			items, _ := procs["items"].([]any)
			if len(items) == 0 || len(items) > 2*collect.DefaultProcTopN+collect.DefaultProcTopIO {
				t.Errorf("want 1 to 90 items, got %d", len(items))
			}
		}},
		{"no-proc", []string{"--once", "--no-proc"}, func(t *testing.T, m map[string]any) {
			if _, ok := m["procs"]; ok {
				t.Error("procs should be omitted")
			}
			if _, ok := m["agents"]; ok {
				t.Error("agents should be omitted")
			}
		}},
		{"agents", []string{"--once", "--no-ports"}, func(t *testing.T, m map[string]any) {
			a, ok := m["agents"].(map[string]any)
			if !ok {
				t.Fatalf("expected agents object, got: %v", m["agents"])
			}
			idle, _ := a["idle"].(map[string]any)
			if a["total"] != a["active"].(float64)+idle["count"].(float64) {
				t.Errorf("total %v != active %v + idle %v", a["total"], a["active"], idle["count"])
			}
		}},
		{"no-agents", []string{"--once", "--no-ports", "--no-agents"}, func(t *testing.T, m map[string]any) {
			if _, ok := m["agents"]; ok {
				t.Error("agents should be omitted")
			}
			procs, _ := m["procs"].(map[string]any)
			items, _ := procs["items"].([]any)
			for _, it := range items {
				if _, ok := it.(map[string]any)["agent_pid"]; ok {
					t.Error("agent_pid should be omitted")
				}
			}
		}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			var out, errb bytes.Buffer
			if code := run(tt.args, &out, &errb); code != 0 {
				t.Fatalf("exit = %d, stderr=%s", code, errb.String())
			}
			var m map[string]any
			if err := json.Unmarshal(out.Bytes(), &m); err != nil {
				t.Fatalf("invalid json: %v\n%s", err, out.String())
			}
			tt.check(t, m)
		})
	}
}

func TestRunOnceNoProcCwdOmitsFolders(t *testing.T) {
	folders := func(args ...string) (withCwd, withRepo int) {
		var out, errb bytes.Buffer
		if code := run(args, &out, &errb); code != 0 {
			t.Fatalf("exit = %d, stderr=%s", code, errb.String())
		}
		var s schema.Sample
		if err := json.Unmarshal(out.Bytes(), &s); err != nil {
			t.Fatalf("invalid json: %v", err)
		}
		for _, it := range s.Procs.Items {
			if it.Cwd != "" {
				withCwd++
			}
			if it.Repo != "" {
				withRepo++
			}
		}
		if s.Agents != nil {
			for _, it := range s.Agents.Items {
				if it.Cwd != "" {
					withCwd++
				}
				if it.Repo != "" {
					withRepo++
				}
			}
		}
		return withCwd, withRepo
	}
	if cwd, repo := folders("--once", "--no-ports", "--no-proc-cwd"); cwd != 0 || repo != 0 {
		t.Errorf("--no-proc-cwd: %d cwd, %d repo, want none", cwd, repo)
	}
	if cwd, repo := folders("once", "--no-ports", "--no-proc-cwd"); cwd != 0 || repo != 0 {
		t.Errorf("once --no-proc-cwd: %d cwd, %d repo, want none", cwd, repo)
	}
	if cwd, _ := folders("--once", "--no-ports"); cwd == 0 {
		t.Skip("no process with a readable working folder")
	}
}

func TestResolveTokenStdin(t *testing.T) {
	resolve := func(in string, args ...string) (string, error) {
		var tok string
		var err error
		cmd := &cli.Command{
			Name:  "x",
			Flags: []cli.Flag{&cli.StringFlag{Name: "token"}, &cli.StringFlag{Name: "token-file"}},
			Action: func(ctx context.Context, c *cli.Command) error {
				tok, err = resolveToken(c, strings.NewReader(in))
				return nil
			},
		}
		if rerr := cmd.Run(context.Background(), append([]string{"x"}, args...)); rerr != nil {
			t.Fatal(rerr)
		}
		return tok, err
	}
	if tok, err := resolve("tt_abc\nmore\n", "--token-file", "-"); err != nil || tok != "tt_abc" {
		t.Errorf("stdin token = %q, %v", tok, err)
	}
	if _, err := resolve("\n", "--token-file", "-"); err == nil {
		t.Error("empty line: want an error")
	}
	if _, err := resolve("", "--token-file", "-"); err == nil {
		t.Error("no input: want an error")
	}
	if tok, err := resolve("", "--token", "tt_x"); err != nil || tok != "tt_x" {
		t.Errorf("flag token = %q, %v", tok, err)
	}
	if _, err := resolve(""); err == nil {
		t.Error("no token: want an error")
	}
	path := t.TempDir() + "/tok"
	_ = os.WriteFile(path, []byte("tt_file\n"), 0o600)
	if tok, err := resolve("", "--token-file", path); err != nil || tok != "tt_file" {
		t.Errorf("file token = %q, %v", tok, err)
	}
}

func TestBuildSampleOverlapsWindows(t *testing.T) {
	opts := options{noPorts: true, noNet: true, noHealth: true, topN: 5}
	start := time.Now()
	smp := newSampler(opts, nil, false)
	defer smp.close()
	s := smp.build(600*time.Millisecond, false)
	elapsed := time.Since(start)
	for _, e := range s.Errors {
		if strings.HasPrefix(e, "disk.IOCounters") {
			t.Skipf("DiskIO does not wait: %s", e)
		}
	}
	// One after the other, the three waits take 1.8 s or more.
	if elapsed >= 1200*time.Millisecond {
		t.Errorf("build took %v, want under 1.2s", elapsed)
	}
}

func TestBuildSampleSkipsSlowPorts(t *testing.T) {
	opts := options{noNet: true, noHealth: true, noProc: true, topN: 5}
	smp := newSampler(opts, nil, true)
	defer smp.close()
	release := make(chan struct{})
	defer close(release)
	var calls atomic.Int32
	good := schema.PortList{Total: 42, Items: []schema.PortItem{}}
	smp.ports = tier.NewRunner("ports", tier.Options{Wait: 300 * time.Millisecond}, func(context.Context) (schema.PortList, []string) {
		if calls.Add(1) == 1 {
			return good, nil
		}
		<-release
		return schema.PortList{Total: 1}, nil
	})
	first := smp.build(50*time.Millisecond, false)
	if first.Ports == nil || first.Ports.Total != 42 || len(first.Skipped) != 0 {
		t.Fatalf("first: ports = %+v, skipped = %+v", first.Ports, first.Skipped)
	}
	start := time.Now()
	s := smp.build(50*time.Millisecond, false)
	if d := time.Since(start); d > 300*time.Millisecond+time.Second {
		t.Errorf("build took %v, want under Wait+1s", d)
	}
	if s.Ports == nil || s.Ports.Total != 42 {
		t.Errorf("ports = %+v, want the last good block", s.Ports)
	}
	if len(s.Skipped) != 1 || s.Skipped[0].Collector != "ports" || s.Skipped[0].Reason != schema.SkipTimeout {
		t.Fatalf("skipped = %+v", s.Skipped)
	}
	if s.Skipped[0].LastTS == "" {
		t.Error("skipped entry has no last_ts")
	}
	if s.Procs != nil || s.Health != nil {
		t.Error("an off collector gave a block")
	}
}

func TestStartIntervalDefault(t *testing.T) {
	find := func(flags []cli.Flag) time.Duration {
		for _, f := range flags {
			if df, ok := f.(*cli.DurationFlag); ok && df.Name == "interval" {
				return df.Value
			}
		}
		t.Fatal("no interval flag")
		return 0
	}
	if got := find(startFlags()); got != 10*time.Second {
		t.Errorf("start --interval = %v, want 10s", got)
	}
	for _, c := range newCLI(io.Discard, io.Discard).Commands {
		if c.Name == "push" {
			if got := find(c.Flags); got != 10*time.Second {
				t.Errorf("push --interval = %v, want 10s", got)
			}
			return
		}
	}
	t.Fatal("no push command")
}

func TestBackgroundOptionsDefaults(t *testing.T) {
	o := backgroundOptions(daemon.StartConfig{NoProcCwd: true, NoAgents: true, NoDocker: true, NoNFSLog: true})
	if !o.noDocker {
		t.Error("noDocker is not set")
	}
	if !o.noNFSLog {
		t.Error("noNFSLog is not set")
	}
	if o.topN != collect.DefaultProcTopN {
		t.Errorf("topN = %d, want %d", o.topN, collect.DefaultProcTopN)
	}
	if o.procScanMax != collect.DefaultProcScanMax {
		t.Errorf("procScanMax = %d", o.procScanMax)
	}
	if o.portsInterval != collect.DefaultPortsInterval {
		t.Errorf("portsInterval = %v", o.portsInterval)
	}
	if o.portsMax != collect.DefaultPortsMaxConn {
		t.Errorf("portsMax = %d", o.portsMax)
	}
	if !o.noProcCwd {
		t.Error("noProcCwd = false, want true")
	}
	if !o.noAgents {
		t.Error("noAgents = false, want true")
	}
	if backgroundOptions(daemon.StartConfig{}).noAgents {
		t.Error("an old config must send the agents")
	}
}

// BenchmarkSampleBytes reports the size of one sample at two top-N values.
// It uses live host data and asserts nothing.
func BenchmarkSampleBytes(b *testing.B) {
	for _, n := range []int{20, 40} {
		b.Run(fmt.Sprintf("top-n=%d", n), func(b *testing.B) {
			var rows, raw, gz int
			for i := 0; i < b.N; i++ {
				smp := newSampler(options{topN: n, procScanMax: collect.DefaultProcScanMax}, nil, false)
				s := smp.build(collect.SampleWindow, false)
				smp.close()
				var buf bytes.Buffer
				if err := writeJSON(&buf, s); err != nil {
					b.Fatal(err)
				}
				var zb bytes.Buffer
				zw := gzip.NewWriter(&zb)
				_, _ = zw.Write(buf.Bytes())
				_ = zw.Close()
				if s.Procs != nil {
					rows = len(s.Procs.Items)
				}
				raw, gz = buf.Len(), zb.Len()
			}
			b.ReportMetric(float64(rows), "rows/sample")
			b.ReportMetric(float64(raw), "bytes/sample")
			b.ReportMetric(float64(gz), "gzip-bytes/sample")
		})
	}
}

// BenchmarkBuildSampleAgents reports the cost of the agents block on live
// host data. It asserts nothing.
func BenchmarkBuildSampleAgents(b *testing.B) {
	for _, on := range []bool{false, true} {
		name := "agents=off"
		if on {
			name = "agents=on"
		}
		b.Run(name, func(b *testing.B) {
			var ag *agentState
			if on {
				ag = newAgentState(true, false)
				defer ag.close()
			}
			smp := newSampler(options{topN: 40, procScanMax: collect.DefaultProcScanMax, noPorts: true}, ag, true)
			defer smp.close()
			smp.build(collect.SampleWindow, false) // warm the cache
			var raw, gz int
			b.ResetTimer()
			for i := 0; i < b.N; i++ {
				s := smp.build(collect.SampleWindow, false)
				var buf bytes.Buffer
				if err := writeJSON(&buf, s); err != nil {
					b.Fatal(err)
				}
				var zb bytes.Buffer
				zw := gzip.NewWriter(&zb)
				_, _ = zw.Write(buf.Bytes())
				_ = zw.Close()
				raw, gz = buf.Len(), zb.Len()
			}
			b.ReportMetric(float64(raw), "bytes/sample")
			b.ReportMetric(float64(gz), "gzip-bytes/sample")
		})
	}
}

func TestBuildSampleHealthHasSampler(t *testing.T) {
	opts := options{noNet: true, noDisk: true, noDocker: true, topN: 5}
	smp := newSampler(opts, nil, false)
	defer smp.close()
	s := smp.build(50*time.Millisecond, false)
	if s.Health == nil || s.Health.Sampler == nil {
		t.Fatalf("health = %+v, want a sampler block", s.Health)
	}
	got := map[string]schema.CollectorRun{}
	for _, c := range s.Health.Sampler.Collectors {
		got[c.Name] = c
	}
	for _, name := range []string{"cpu", "procs", "ports", "health", "mounts"} {
		if c, ok := got[name]; !ok || c.Result == "" {
			t.Errorf("collector %q missing in %+v", name, got)
		}
	}
	if got["disks"].Result != schema.RunOff || got["docker"].Result != schema.RunOff {
		t.Errorf("disks = %+v, docker = %+v, want off", got["disks"], got["docker"])
	}
	if got["cpu"].Tier != 1 || got["procs"].Tier != 2 {
		t.Errorf("tiers: cpu %d, procs %d", got["cpu"].Tier, got["procs"].Tier)
	}
	if s.Health.Mounts == nil {
		t.Error("health.mounts is missing")
	}
	if s.Health.Docker != nil {
		t.Error("health.docker is set with noDocker")
	}
}

func TestBuildSampleHealthLate(t *testing.T) {
	opts := options{noNet: true, noDisk: true, noProc: true, noPorts: true, noDocker: true}
	smp := newSampler(opts, nil, false)
	defer smp.close()
	release := make(chan struct{})
	defer close(release)
	smp.health = tier.NewRunner("health", tier.Options{Wait: 50 * time.Millisecond}, func(context.Context) (schema.HealthInfo, []string) {
		<-release
		return schema.HealthInfo{}, nil
	})
	s := smp.build(50*time.Millisecond, false)
	if s.Health == nil || s.Health.Sampler == nil || s.Health.Mounts == nil {
		t.Fatalf("health = %+v, want mounts and sampler without a health value", s.Health)
	}
	if s.Health.Sampler.Timeouts10m != 1 || s.Health.Sampler.TimeoutCollectors[0] != "health" {
		t.Errorf("sampler = %+v, want the health timeout", s.Health.Sampler)
	}
}

func TestBuildSampleDockerBlock(t *testing.T) {
	opts := options{noNet: true, noDisk: true, noProc: true, noPorts: true, noDocker: true}
	smp := newSampler(opts, nil, false)
	defer smp.close()
	smp.docker = tier.NewRunner("docker", tier.Options{Wait: time.Second}, func(context.Context) (schema.DockerInfo, []string) {
		rt := schema.DockerRuntime{Name: schema.RuntimeOrbStack, State: schema.RuntimeStopped}
		return schema.DockerInfo{Error: "permission denied", Runtime: &rt}, nil
	})
	s := smp.build(50*time.Millisecond, false)
	if s.Health == nil || s.Health.Docker == nil || s.Health.Docker.Error != "permission denied" {
		t.Fatalf("docker = %+v", s.Health)
	}
	if rt := s.Health.Docker.Runtime; rt == nil || rt.Name != schema.RuntimeOrbStack || rt.State != schema.RuntimeStopped {
		t.Errorf("runtime = %+v, want orbstack stopped", rt)
	}
	for _, c := range s.Health.Sampler.Collectors {
		if c.Name == "docker" && c.Result != schema.RunError {
			t.Errorf("docker run = %+v, want error", c)
		}
	}
}

func TestRunOnceNoHealthOmitsSampler(t *testing.T) {
	var out, errb bytes.Buffer
	if code := run([]string{"--once", "--no-ports", "--no-health"}, &out, &errb); code != 0 {
		t.Fatalf("exit = %d, stderr=%s", code, errb.String())
	}
	var s schema.Sample
	if err := json.Unmarshal(out.Bytes(), &s); err != nil {
		t.Fatal(err)
	}
	if s.Health != nil {
		t.Errorf("health = %+v, want none", s.Health)
	}
}
