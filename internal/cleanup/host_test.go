package cleanup

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/base64"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/towertail/sampler/internal/daemon"
	"github.com/towertail/sampler/pkg/cleanup"
	"github.com/towertail/sampler/pkg/cleanup/cleanuptest"
	"github.com/towertail/sampler/pkg/schema"
)

const (
	testRP     = "towertail.com"
	testOrigin = "https://app.towertail.com"
	testNode   = "7f3c0000-0000-4000-8000-000000000001"
	testMach   = "machine-1"
)

type fakeTools struct {
	mu    sync.Mutex
	calls []string
}

func (f *fakeTools) Run(_ context.Context, action string, params map[string]int64) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, action)
	return "", nil
}

// host is a temp host with a host file, an allow root and one key.
type host struct {
	t     *testing.T
	home  string
	th    daemon.Home
	allow string
	auth  *cleanuptest.Authenticator
	file  File
	euid  int
	goos  string
	now   time.Time
	tools *fakeTools
	stops *fakeStopper
	never NeverList
	r     *Runner
}

func approverOf(a *cleanuptest.Authenticator, name string) FileApprover {
	return FileApprover{
		Name: name, Key: base64.StdEncoding.EncodeToString(a.SPKI()), Fingerprint: cleanup.Fingerprint(a.SPKI()),
		CredentialID: a.CredentialID(), RPID: testRP, Origins: []string{testOrigin},
	}
}

func allActions() []string {
	var out []string
	for a := range schema.KnownActions {
		out = append(out, a)
	}
	return out
}

func newHost(t *testing.T) *host {
	t.Helper()
	if runtime.GOOS != "darwin" && runtime.GOOS != "linux" {
		t.Skip("cleanup runs only on macOS and Linux")
	}
	home, err := filepath.EvalSymlinks(t.TempDir())
	must(t, err)
	h := &host{
		t: t, home: home, th: daemon.Home{Dir: filepath.Join(home, ".towertail")}, allow: filepath.Join(home, "caches"),
		auth: cleanuptest.New(testRP, testOrigin), euid: os.Geteuid(), goos: runtime.GOOS,
		now: time.Unix(1790000000, 0), tools: &fakeTools{}, stops: &fakeStopper{},
	}
	h.never = NeverList{exact: []string{"/", home}, tree: []string{filepath.Join(home, ".ssh"), filepath.Join(home, ".towertail")}}
	must(t, os.MkdirAll(h.th.Dir, 0o700))
	must(t, os.MkdirAll(h.allow, 0o700))
	h.file = File{
		Enabled: true, StopEnabled: true, NodeID: testNode, Approvers: []FileApprover{approverOf(h.auth, "test key")},
		MinApprovers: 1, Allow: []string{"~/caches"}, Actions: allActions(), MaxBytesPerOrder: "10GB",
	}
	h.writeFile()
	r, err := NewRunner(Config{
		Home: h.th, UserHome: home, MachineID: testMach, GOOS: h.goos,
		Euid: func() int { return h.euid }, Now: func() time.Time { return h.now },
		Tools: h.tools, Never: &h.never, Stopper: h.stops,
	})
	must(t, err)
	h.r = r
	return h
}

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func (h *host) writeFile() { must(h.t, h.file.Write(h.th.CleanupPath())) }

// dir makes a folder with one file of n bytes and returns its path.
func (h *host) dir(rel string, n int) string {
	p := filepath.Join(h.allow, rel)
	must(h.t, os.MkdirAll(p, 0o700))
	if n > 0 {
		b := make([]byte, n)
		_, _ = rand.Read(b)
		must(h.t, os.WriteFile(filepath.Join(p, "data.bin"), b, 0o600))
	}
	return p
}

func fpOf(t *testing.T, p string) schema.Fingerprint {
	t.Helper()
	fi, err := os.Lstat(p)
	must(t, err)
	dev, ino, _ := fileID(fi)
	f := schema.Fingerprint{Dev: dev, Ino: ino, Kind: schema.FingerprintDir, Mtime: fi.ModTime().Unix()}
	if fi.Mode().IsRegular() {
		f.Kind, f.Size = schema.FingerprintFile, fi.Size()
	}
	return f
}

func (h *host) item(id, action, p string) schema.CleanupItem {
	return schema.CleanupItem{ID: id, Action: action, Path: p, Bytes: 4096, FP: fpOf(h.t, p)}
}

// dockerItem is a tool item. Only the macOS rule gives one.
func (h *host) dockerItem() schema.CleanupItem {
	h.r.cfg.GOOS = "darwin"
	return schema.CleanupItem{
		ID: "docker-images/1", Action: schema.ActionDockerPruneImages,
		Path: filepath.Join(h.home, "Library/Containers/com.docker.docker/Data/vms/0/data"),
	}
}

func (h *host) order(items ...schema.CleanupItem) schema.CleanupOrder {
	n := make([]byte, 16)
	_, _ = rand.Read(n)
	id := make([]byte, 8)
	_, _ = rand.Read(id)
	return schema.CleanupOrder{
		V: schema.CleanupOrderVersion, ID: base64.RawURLEncoding.EncodeToString(id), PlanID: "plan-1",
		NodeID: testNode, MachineID: testMach, IssuedTS: h.now.Unix(), ExpiresTS: h.now.Add(15 * time.Minute).Unix(),
		Nonce: base64.RawURLEncoding.EncodeToString(n), PlanDigest: "d", Items: items,
	}
}

func (h *host) sign(o schema.CleanupOrder) schema.DiskCleanupPayload {
	hash := cleanup.OrderHash(o)
	return schema.DiskCleanupPayload{Order: o, Approvals: []schema.CleanupApproval{h.auth.Sign(hash[:])}}
}

func (h *host) run(p schema.DiskCleanupPayload) schema.CleanupReport {
	return h.r.Run(context.Background(), p)
}

func (h *host) logLines() []string {
	b, err := os.ReadFile(h.th.CleanupLogPath())
	must(h.t, err)
	return strings.Split(strings.TrimSpace(string(b)), "\n")
}

func (h *host) logCount() int {
	b, _ := os.ReadFile(h.th.CleanupLogPath())
	return bytes.Count(b, []byte("\n"))
}

func exists(p string) bool { _, err := os.Lstat(p); return err == nil }
