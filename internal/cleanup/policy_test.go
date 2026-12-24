package cleanup

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/towertail/sampler/pkg/cleanup/cleanuptest"
)

func (h *host) load() (Policy, error) {
	return LoadPolicy(h.th.CleanupPath(), h.home, os.Geteuid(), h.never)
}

func TestLoadPolicyGood(t *testing.T) {
	h := newHost(t)
	p, err := h.load()
	must(t, err)
	if !p.Enabled || p.NodeID != testNode || len(p.Keys) != 1 || p.MaxBytesPerOrder != 10_000_000_000 || p.MinApprovers != 1 {
		t.Errorf("policy = %+v", p)
	}
	if len(p.Allow) != 1 || p.Allow[0] != h.allow {
		t.Errorf("allow = %v", p.Allow)
	}
	if root, ok := p.Root(filepath.Join(h.allow, "a", "b")); !ok || root != h.allow {
		t.Errorf("root = %q, %v", root, ok)
	}
	if _, ok := p.Root(h.allow + "x/y"); ok {
		t.Error("a sibling with the same prefix is in the root")
	}
	rep := p.Report("darwin", 501, nil)
	if !rep.Enabled || len(rep.Approvers) != 1 || rep.Approvers[0].Fingerprint != p.Keys[0].Fingerprint || rep.RunsAsRoot {
		t.Errorf("report = %+v", rep)
	}
}

func TestLoadPolicyNone(t *testing.T) {
	h := newHost(t)
	must(t, os.Remove(h.th.CleanupPath()))
	if _, err := h.load(); !errors.Is(err, ErrNoPolicy) {
		t.Errorf("err = %v", err)
	}
}

func TestLoadPolicyPerm(t *testing.T) {
	cases := map[string]func(h *host){
		"mode 0644": func(h *host) { must(t, os.Chmod(h.th.CleanupPath(), 0o644)) },
		"mode 0640": func(h *host) { must(t, os.Chmod(h.th.CleanupPath(), 0o640)) },
		"mode 0700": func(h *host) { must(t, os.Chmod(h.th.CleanupPath(), 0o700)) },
		"symlink": func(h *host) {
			real := filepath.Join(h.home, "real.yaml")
			must(t, os.Rename(h.th.CleanupPath(), real))
			must(t, os.Symlink(real, h.th.CleanupPath()))
		},
		"folder others can write": func(h *host) { must(t, os.Chmod(h.th.Dir, 0o777)) },
	}
	for name, change := range cases {
		t.Run(name, func(t *testing.T) {
			h := newHost(t)
			change(h)
			if _, err := h.load(); !errors.Is(err, ErrPolicyPerm) {
				t.Errorf("err = %v, want ErrPolicyPerm", err)
			}
		})
	}
	t.Run("other owner", func(t *testing.T) {
		h := newHost(t)
		if _, err := LoadPolicy(h.th.CleanupPath(), h.home, os.Geteuid()+1, h.never); !errors.Is(err, ErrPolicyPerm) {
			t.Errorf("err = %v, want ErrPolicyPerm", err)
		}
	})
	t.Run("mode 0400 is fine", func(t *testing.T) {
		h := newHost(t)
		must(t, os.Chmod(h.th.CleanupPath(), 0o400))
		if _, err := h.load(); err != nil {
			t.Error(err)
		}
	})
}

func TestLoadPolicyBad(t *testing.T) {
	cases := map[string]func(h *host){
		"unknown action":  func(h *host) { h.file.Actions = []string{"rm -rf /"} },
		"bad fingerprint": func(h *host) { h.file.Approvers[0].Fingerprint = "SHA256:AAAA" },
		"key of another": func(h *host) {
			h.file.Approvers[0].Fingerprint = approverOf(cleanuptest.New(testRP, testOrigin), "x").Fingerprint
		},
		"allow ~":            func(h *host) { h.file.Allow = []string{"~"} },
		"allow /":            func(h *host) { h.file.Allow = []string{"/"} },
		"allow never tree":   func(h *host) { h.file.Allow = []string{"~/.ssh"} },
		"allow above never":  func(h *host) { h.file.Allow = []string{h.home} },
		"allow relative":     func(h *host) { h.file.Allow = []string{"caches"} },
		"no max bytes":       func(h *host) { h.file.MaxBytesPerOrder = "" },
		"bad max bytes":      func(h *host) { h.file.MaxBytesPerOrder = "lots" },
		"negative min":       func(h *host) { h.file.MinApprovers = -1 },
		"http origin":        func(h *host) { h.file.Approvers[0].Origins = []string{"http://app.towertail.com"} },
		"no rp id":           func(h *host) { h.file.Approvers[0].RPID = "" },
		"same key two times": func(h *host) { h.file.Approvers = append(h.file.Approvers, h.file.Approvers[0]) },
		"allow symlink to ssh": func(h *host) {
			must(t, os.MkdirAll(filepath.Join(h.home, ".ssh"), 0o700))
			must(t, os.Symlink(filepath.Join(h.home, ".ssh"), filepath.Join(h.home, "sneaky")))
			h.file.Allow = []string{"~/sneaky"}
		},
	}
	for name, change := range cases {
		t.Run(name, func(t *testing.T) {
			h := newHost(t)
			change(h)
			h.writeFile()
			if _, err := h.load(); !errors.Is(err, ErrPolicyBad) {
				t.Errorf("err = %v, want ErrPolicyBad", err)
			}
		})
	}
	t.Run("unknown key", func(t *testing.T) {
		h := newHost(t)
		b, _ := os.ReadFile(h.th.CleanupPath())
		must(t, os.WriteFile(h.th.CleanupPath(), append(b, []byte("run: rm -rf /\n")...), 0o600))
		if _, err := h.load(); !errors.Is(err, ErrPolicyBad) || !strings.Contains(err.Error(), "line") {
			t.Errorf("err = %v, want ErrPolicyBad with the line", err)
		}
	})
}

func TestTemplate(t *testing.T) {
	h := newHost(t)
	must(t, os.WriteFile(h.th.CleanupPath(), newTemplate(t), 0o600))
	p, err := h.load()
	must(t, err)
	if p.Enabled || len(p.Keys) != 0 || len(p.Allow) != 0 || p.MaxBytesPerOrder != 50_000_000_000 {
		t.Errorf("template policy = %+v", p)
	}
	if !strings.HasPrefix(string(newTemplate(t)), "# Towertail cleanup host file") {
		t.Error("no header")
	}
	fi, _ := os.Stat(h.th.CleanupPath())
	h.writeFile()
	if fi, _ = os.Stat(h.th.CleanupPath()); fi.Mode().Perm() != 0o600 {
		t.Errorf("mode %v", fi.Mode().Perm())
	}
}

func newTemplate(t *testing.T) []byte {
	b, err := NewFile().Marshal()
	must(t, err)
	return b
}
