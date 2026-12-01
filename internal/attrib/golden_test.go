package attrib

import (
	"bytes"
	"context"
	"encoding/json"
	"flag"
	"io/fs"
	"os"
	"path/filepath"
	"testing"
	"testing/fstest"
	"time"

	"github.com/towertail/sampler/internal/proctree"
)

var update = flag.Bool("update", false, "write the golden agent fixtures in testdata")

type goldenProc struct {
	PID     int32    `json:"pid"`
	PPID    int32    `json:"ppid"`
	Name    string   `json:"name"`
	StartMS int64    `json:"start_ms"`
	UID     int32    `json:"uid"`
	Args    []string `json:"args"`
	Cwd     string   `json:"cwd"`
}

type goldenChain struct {
	Now   time.Time    `json:"now"`
	MTime time.Time    `json:"mtime"`
	Procs []goldenProc `json:"procs"`
}

type goldenWant struct {
	PID     int32  `json:"pid"`
	Name    string `json:"name"`
	Match   bool   `json:"match"`
	Session *Agent `json:"session,omitempty"`
	Detail  *Agent `json:"detail,omitempty"`
}

// homeFS loads the files of dir into a map FS with one fixed mtime.
func homeFS(t *testing.T, dir string, mtime time.Time) fs.FS {
	t.Helper()
	m := fstest.MapFS{}
	if _, err := os.Stat(dir); err != nil {
		return m
	}
	err := filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		b, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(dir, p)
		m[filepath.ToSlash(rel)] = &fstest.MapFile{Data: b, ModTime: mtime}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return m
}

func goldenProfile(kind string, home fs.FS, now time.Time) AgentProfile {
	switch kind {
	case "claude":
		return NewClaude(home)
	case "codex":
		c := NewCodex(home)
		c.now = func() time.Time { return now }
		return c
	case "opencode":
		return NewOpenCode(home)
	case "gemini":
		return NewGemini(home)
	}
	return NewGeneric(nil)
}

func TestAgentGoldens(t *testing.T) {
	kinds, err := os.ReadDir("testdata/agents")
	if err != nil {
		t.Fatal(err)
	}
	for _, k := range kinds {
		kind := k.Name()
		t.Run(kind, func(t *testing.T) {
			dir := filepath.Join("testdata", "agents", kind)
			raw, err := os.ReadFile(filepath.Join(dir, "chain.json"))
			if err != nil {
				t.Fatal(err)
			}
			var chain goldenChain
			if err := json.Unmarshal(raw, &chain); err != nil {
				t.Fatal(err)
			}
			prof := goldenProfile(kind, homeFS(t, filepath.Join(dir, "home"), chain.MTime), chain.Now)

			var got []goldenWant
			for _, gp := range chain.Procs {
				args, cwd := gp.Args, gp.Cwd
				p := Proc{
					Entry: proctree.Entry{PID: gp.PID, PPID: gp.PPID, Name: gp.Name, StartMS: gp.StartMS, UID: gp.UID},
					args:  func() []string { return args },
					cwd:   func() string { return cwd },
				}
				w := goldenWant{PID: gp.PID, Name: gp.Name, Match: prof.Match(p)}
				if w.Match {
					s := prof.Session(p, nil)
					s.PID, s.StartMS = gp.PID, gp.StartMS
					if s.Cwd == "" {
						s.Cwd = cwd
					}
					d := prof.Detail(context.Background(), s)
					w.Session, w.Detail = &s, &d
				}
				got = append(got, w)
			}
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
			if !bytes.Equal(b, want) {
				t.Errorf("golden mismatch for %s (run with -update)\ngot:\n%s", kind, b)
			}
		})
	}
}
