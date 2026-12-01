package attrib

import (
	"context"
	"encoding/json"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"testing/fstest"

	"github.com/towertail/sampler/internal/proctree"
	"github.com/towertail/sampler/pkg/schema"
)

// tp is one process of a test chain. The env belongs to the process.
type tp struct {
	pid, ppid int32
	name, tty string
	env       Env
}

// chainRunner answers a command from a map. The key is the name and
// the args, joined by a space. It counts the calls.
type chainRunner struct {
	mu    sync.Mutex
	out   map[string]string
	calls []string
}

func (r *chainRunner) Output(_ context.Context, name string, args ...string) ([]byte, error) {
	key := strings.Join(append([]string{name}, args...), " ")
	r.mu.Lock()
	r.calls = append(r.calls, key)
	r.mu.Unlock()
	if o, ok := r.out[key]; ok {
		return []byte(o), nil
	}
	return nil, os.ErrNotExist
}

func (r *chainRunner) count() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return len(r.calls)
}

// chainEngine returns the engine with the default profiles. The Service
// profile runs as on Linux.
func chainEngine(ps []tp, sys Sys) (*Attributor, proctree.Table, map[int32]proctree.Usage) {
	es := []proctree.Entry{ent(1, 0, "launchd")}
	envs := map[int32]Env{}
	use := map[int32]proctree.Usage{}
	for _, p := range ps {
		e := ent(p.pid, p.ppid, p.name)
		e.TTY = p.tty
		es = append(es, e)
		envs[p.pid] = p.env
		if p.name == "claude" {
			use[p.pid] = proctree.Usage{Name: p.name, CPUPct: 50, RSS: 1}
		}
	}
	agents, drivers := DefaultProfiles(sys)
	for _, d := range drivers {
		if s, ok := d.(*Service); ok {
			s.goos = "linux"
		}
	}
	for i, d := range drivers {
		if d.Kind() == "ssh" {
			drivers[i] = newSSH(func(uid int32) string { return fmt.Sprintf("u%d", uid) })
		}
	}
	agents = []AgentProfile{NewGeneric(map[string]string{"claude": "claude"})}
	eng := NewAttributor(agents, drivers, Options{
		Env: fakeEnv(func(pid int32, _ []string) Env { return envs[pid] }),
		UID: testUID,
	})
	return eng, proctree.NewTable(es), use
}

// chainDrivers runs the engine on a chain and returns the drivers of
// the first item.
func chainDrivers(t *testing.T, ps []tp, sys Sys) []schema.AgentDriver {
	t.Helper()
	eng, tbl, use := chainEngine(ps, sys)
	res := eng.Sample(context.Background(), tbl, use, false)
	eng.Wait()
	if len(res.List.Items) != 1 {
		t.Fatalf("got %d items, want 1", len(res.List.Items))
	}
	return res.List.Items[0].Drivers
}

func driverKinds(ds []schema.AgentDriver) []string {
	var out []string
	for _, d := range ds {
		out = append(out, d.Kind)
	}
	return out
}

func primaryOf(ds []schema.AgentDriver) string {
	for _, d := range ds {
		if d.Primary {
			return d.Kind
		}
	}
	return ""
}

func driverOf(ds []schema.AgentDriver, kind string) schema.AgentDriver {
	for _, d := range ds {
		if d.Kind == kind {
			return d
		}
	}
	return schema.AgentDriver{}
}

// ---- golden chains

type driverChain struct {
	Procs []struct {
		PID     int32  `json:"pid"`
		PPID    int32  `json:"ppid"`
		Name    string `json:"name"`
		TTY     string `json:"tty"`
		Env     Env    `json:"env"`
		StartMS int64  `json:"start_ms"`
	} `json:"procs"`
	// Cgroup maps a pid to the content of its proc/<pid>/cgroup.
	Cgroup map[string]string `json:"cgroup"`
	// Runs maps a command to its output. "@name" reads testdata/drivers/<kind>/name.
	Runs map[string]string `json:"runs"`
}

func TestDriverGoldens(t *testing.T) {
	kinds, err := os.ReadDir("testdata/drivers")
	if err != nil {
		t.Fatal(err)
	}
	for _, k := range kinds {
		dir := filepath.Join("testdata", "drivers", k.Name())
		t.Run(k.Name(), func(t *testing.T) {
			raw, err := os.ReadFile(filepath.Join(dir, "chain.json"))
			if err != nil {
				t.Fatal(err)
			}
			var chain driverChain
			if err := json.Unmarshal(raw, &chain); err != nil {
				t.Fatal(err)
			}
			var ps []tp
			for _, p := range chain.Procs {
				ps = append(ps, tp{pid: p.PID, ppid: p.PPID, name: p.Name, tty: p.TTY, env: p.Env})
			}
			root := fstest.MapFS{}
			for pid, c := range chain.Cgroup {
				root["proc/"+pid+"/cgroup"] = &fstest.MapFile{Data: []byte(c)}
			}
			run := &chainRunner{out: map[string]string{}}
			for cmd, out := range chain.Runs {
				if f, ok := strings.CutPrefix(out, "@"); ok {
					b, err := os.ReadFile(filepath.Join(dir, f))
					if err != nil {
						t.Fatal(err)
					}
					out = string(b)
				}
				run.out[cmd] = out
			}
			got := chainDrivers(t, ps, Sys{Root: fs.FS(root), Run: run})
			b, err := json.MarshalIndent(got, "", "  ")
			if err != nil {
				t.Fatal(err)
			}
			b = append(b, '\n')
			wantPath := filepath.Join(dir, "want.json")
			if *update {
				if err := os.WriteFile(wantPath, b, 0o644); err != nil {
					t.Fatal(err)
				}
				return
			}
			want, err := os.ReadFile(wantPath)
			if err != nil {
				t.Fatal(err)
			}
			if string(b) != string(want) {
				t.Errorf("golden mismatch (run with -update)\ngot:\n%s", b)
			}
		})
	}
}
