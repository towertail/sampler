package cleanup

import (
	"context"
	"encoding/json"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/towertail/sampler/pkg/cleanup"
	"github.com/towertail/sampler/pkg/cleanup/cleanuptest"
	"github.com/towertail/sampler/pkg/schema"
)

func TestRunnerRefusals(t *testing.T) {
	type tc struct {
		name string
		code string
		// setup changes the host and gives the payload.
		setup func(h *host, target string) schema.DiskCleanupPayload
	}
	signed := func(h *host, target string) schema.DiskCleanupPayload {
		return h.sign(h.order(h.item("node-modules/1", schema.ActionDeleteTree, target)))
	}
	cases := []tc{
		{"runs as root", schema.RunsAsRoot, func(h *host, p string) schema.DiskCleanupPayload { h.euid = 0; return signed(h, p) }},
		{"windows", schema.UnsupportedOS, func(h *host, p string) schema.DiskCleanupPayload { h.r.cfg.GOOS = "windows"; return signed(h, p) }},
		{"no host file", schema.CleanupOff, func(h *host, p string) schema.DiskCleanupPayload {
			must(t, os.Remove(h.th.CleanupPath()))
			return signed(h, p)
		}},
		{"enabled false", schema.CleanupOff, func(h *host, p string) schema.DiskCleanupPayload {
			h.file.Enabled = false
			h.writeFile()
			return signed(h, p)
		}},
		{"host file mode 0644", schema.BadPolicy, func(h *host, p string) schema.DiskCleanupPayload {
			must(t, os.Chmod(h.th.CleanupPath(), 0o644))
			return signed(h, p)
		}},
		{"forged: items changed after signing", schema.BadSignature, func(h *host, p string) schema.DiskCleanupPayload {
			pl := signed(h, p)
			pl.Order.Items[0].Path = h.home
			return pl
		}},
		{"forged: no user verification", schema.BadSignature, func(h *host, p string) schema.DiskCleanupPayload {
			h.auth.Flags = 0x01
			return signed(h, p)
		}},
		{"forged: other origin", schema.BadSignature, func(h *host, p string) schema.DiskCleanupPayload {
			h.auth.Origin = "https://evil.example"
			return signed(h, p)
		}},
		{"no approvals", schema.TooFewApprovers, func(h *host, p string) schema.DiskCleanupPayload {
			pl := signed(h, p)
			pl.Approvals = nil
			return pl
		}},
		{"unknown key", schema.UnknownKey, func(h *host, p string) schema.DiskCleanupPayload {
			o := h.order(h.item("node-modules/1", schema.ActionDeleteTree, p))
			hash := cleanup.OrderHash(o)
			return schema.DiskCleanupPayload{Order: o, Approvals: []schema.CleanupApproval{cleanuptest.New(testRP, testOrigin).Sign(hash[:])}}
		}},
		{"min approvers 2", schema.TooFewApprovers, func(h *host, p string) schema.DiskCleanupPayload {
			h.file.Approvers = append(h.file.Approvers, approverOf(cleanuptest.New(testRP, testOrigin), "second"))
			h.file.MinApprovers = 2
			h.writeFile()
			return signed(h, p)
		}},
		{"wrong node", schema.WrongHost, func(h *host, p string) schema.DiskCleanupPayload {
			o := h.order(h.item("node-modules/1", schema.ActionDeleteTree, p))
			o.NodeID = "other-node"
			return h.sign(o)
		}},
		{"wrong machine", schema.WrongHost, func(h *host, p string) schema.DiskCleanupPayload {
			o := h.order(h.item("node-modules/1", schema.ActionDeleteTree, p))
			o.MachineID = "other-machine"
			return h.sign(o)
		}},
		{"no node id in host file", schema.WrongHost, func(h *host, p string) schema.DiskCleanupPayload {
			h.file.NodeID = ""
			h.writeFile()
			o := h.order(h.item("node-modules/1", schema.ActionDeleteTree, p))
			o.NodeID = ""
			return h.sign(o)
		}},
		{"expired", schema.Expired, func(h *host, p string) schema.DiskCleanupPayload {
			pl := signed(h, p)
			h.now = h.now.Add(15 * time.Minute)
			return pl
		}},
		{"longer than 15 minutes", schema.Expired, func(h *host, p string) schema.DiskCleanupPayload {
			o := h.order(h.item("node-modules/1", schema.ActionDeleteTree, p))
			o.ExpiresTS = o.IssuedTS + int64(16*time.Minute/time.Second)
			return h.sign(o)
		}},
		{"from the future", schema.Expired, func(h *host, p string) schema.DiskCleanupPayload {
			o := h.order(h.item("node-modules/1", schema.ActionDeleteTree, p))
			o.IssuedTS += 600
			o.ExpiresTS += 600
			return h.sign(o)
		}},
		{"short nonce", schema.Replay, func(h *host, p string) schema.DiskCleanupPayload {
			o := h.order(h.item("node-modules/1", schema.ActionDeleteTree, p))
			o.Nonce = "AAAA"
			return h.sign(o)
		}},
		{"replay", schema.Replay, func(h *host, p string) schema.DiskCleanupPayload {
			pl := signed(h, p)
			// The first run uses the order on another folder of the same name.
			o := pl.Order
			o.Items = nil
			first := h.sign(o)
			first.Order.ID = o.ID
			if rep := h.run(first); rep.State != schema.CleanupDone {
				t.Fatalf("first run: %+v", rep)
			}
			o2 := pl.Order
			o2.Nonce = o.Nonce
			o2.ID = "another-id"
			return h.sign(o2)
		}},
		{"same payload two times", schema.Replay, func(h *host, p string) schema.DiskCleanupPayload {
			pl := h.sign(h.order())
			if rep := h.run(pl); rep.State != schema.CleanupDone {
				t.Fatalf("first run: %+v", rep)
			}
			return pl
		}},
		{"counter goes back", schema.BadSignature, func(h *host, p string) schema.DiskCleanupPayload {
			h.auth.Counter = 10
			if rep := h.run(h.sign(h.order())); rep.State != schema.CleanupDone {
				t.Fatalf("first run: %+v", rep)
			}
			h.auth.Counter = 10
			return signed(h, p)
		}},
		{"path outside allow roots", schema.NotAllowed, func(h *host, _ string) schema.DiskCleanupPayload {
			out := filepath.Join(h.home, "outside", "node_modules")
			must(t, os.MkdirAll(out, 0o700))
			return h.sign(h.order(h.item("node-modules/1", schema.ActionDeleteTree, out)))
		}},
		{"path with dot dot", schema.NotAllowed, func(h *host, p string) schema.DiskCleanupPayload {
			it := h.item("node-modules/1", schema.ActionDeleteTree, p)
			it.Path = h.allow + "/../outside"
			return h.sign(h.order(it))
		}},
		{"path on never list", schema.NotAllowed, func(h *host, _ string) schema.DiskCleanupPayload {
			g := h.dir("repo/.git/node_modules", 10)
			return h.sign(h.order(h.item("node-modules/1", schema.ActionDeleteTree, g)))
		}},
		{"action not known", schema.NotAllowed, func(h *host, p string) schema.DiskCleanupPayload {
			it := h.item("node-modules/1", "sh -c 'rm -rf ~'", p)
			return h.sign(h.order(it))
		}},
		{"action not in host file", schema.NotAllowed, func(h *host, p string) schema.DiskCleanupPayload {
			h.file.Actions = []string{schema.ActionDeleteGlob}
			h.writeFile()
			return signed(h, p)
		}},
		{"id with no rule", schema.NotAllowed, func(h *host, p string) schema.DiskCleanupPayload {
			return h.sign(h.order(h.item("not-a-rule/1", schema.ActionDeleteTree, p)))
		}},
		{"path of another rule", schema.NotAllowed, func(h *host, p string) schema.DiskCleanupPayload {
			return h.sign(h.order(h.item("npm-cache/1", schema.ActionDeleteTree, p)))
		}},
		{"folder that the rule does not clean", schema.NotAllowed, func(h *host, _ string) schema.DiskCleanupPayload {
			return h.sign(h.order(h.item("node-modules/1", schema.ActionDeleteTree, h.dir("photos", 10))))
		}},
		{"action of another rule", schema.NotAllowed, func(h *host, p string) schema.DiskCleanupPayload {
			return h.sign(h.order(h.item("node-modules/1", schema.ActionDeleteContents, p)))
		}},
		{"unknown param", schema.NotAllowed, func(h *host, p string) schema.DiskCleanupPayload {
			it := h.item("node-modules/1", schema.ActionDeleteTree, p)
			it.Params = map[string]int64{"until_hours": 1}
			return h.sign(h.order(it))
		}},
		{"glob with separator", schema.NotAllowed, func(h *host, p string) schema.DiskCleanupPayload {
			it := h.item("node-modules/1", schema.ActionDeleteGlob, p)
			it.Glob = "../*"
			return h.sign(h.order(it))
		}},
		{"no fingerprint", schema.NotAllowed, func(h *host, p string) schema.DiskCleanupPayload {
			it := h.item("node-modules/1", schema.ActionDeleteTree, p)
			it.FP = schema.Fingerprint{}
			return h.sign(h.order(it))
		}},
		{"too large", schema.TooLarge, func(h *host, p string) schema.DiskCleanupPayload {
			h.file.MaxBytesPerOrder = "1MB"
			h.writeFile()
			it := h.item("node-modules/1", schema.ActionDeleteTree, p)
			it.Bytes = 2_000_000
			return h.sign(h.order(it))
		}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			h := newHost(t)
			target := h.dir("npm/node_modules", 1000)
			pl := c.setup(h, target)
			before := h.logCount()
			rep := h.run(pl)
			if rep.State != schema.CleanupRefused || rep.Code != c.code {
				t.Fatalf("report = %+v, want refused %s", rep, c.code)
			}
			if !exists(filepath.Join(target, "data.bin")) {
				t.Error("a refused order deleted the file")
			}
			if n := h.logCount() - before; n != 1 {
				t.Errorf("%d log lines, want 1", n)
			}
			var e LogEntry
			lines := h.logLines()
			must(t, json.Unmarshal([]byte(lines[len(lines)-1]), &e))
			if e.Event != EventRefused || e.Code != c.code || e.Reason == "" || e.OrderID != pl.Order.ID {
				t.Errorf("log = %+v", e)
			}
		})
	}
}

func TestRunnerDeletesTree(t *testing.T) {
	h := newHost(t)
	a := h.dir("npm/node_modules", 100_000)
	b := h.dir("pip/node_modules", 50_000)
	pl := h.sign(h.order(h.item("node-modules/1", schema.ActionDeleteTree, a), h.item("node-modules/2", schema.ActionDeleteTree, b)))
	rep := h.run(pl)
	if rep.State != schema.CleanupDone || len(rep.Items) != 2 {
		t.Fatalf("report = %+v", rep)
	}
	for _, r := range rep.Items {
		if r.State != schema.CleanupItemDeleted || r.FreedBytes < 50_000 {
			t.Errorf("item = %+v", r)
		}
	}
	if exists(a) || exists(b) || !exists(h.allow) {
		t.Error("the folders are still there, or the allow root is gone")
	}
	if rep.FreedBytes < 150_000 || len(rep.Approvers) != 1 || rep.Approvers[0] != cleanup.Fingerprint(h.auth.SPKI()) {
		t.Errorf("report = %+v", rep)
	}
	var events []string
	for _, l := range h.logLines() {
		var e LogEntry
		must(t, json.Unmarshal([]byte(l), &e))
		events = append(events, e.Event)
	}
	if strings.Join(events, ",") != "accepted,item,item,done" {
		t.Errorf("log events = %v", events)
	}
}

func TestRunnerAllowRootItself(t *testing.T) {
	h := newHost(t)
	h.allow = filepath.Join(h.home, ".npm", "_cacache")
	h.file.Allow = []string{"~/.npm/_cacache"}
	h.writeFile()
	h.dir("x", 100)
	pl := h.sign(h.order(h.item("npm-cache/1", schema.ActionDeleteTree, h.allow)))
	rep := h.run(pl)
	if rep.Items[0].State != schema.CleanupItemDeleted || exists(filepath.Join(h.allow, "x")) || !exists(h.allow) {
		t.Errorf("report = %+v", rep)
	}
}

func TestRunnerSkipsSwappedLink(t *testing.T) {
	h := newHost(t)
	a := h.dir("npm/node_modules", 100)
	b := h.dir("pip/node_modules", 100)
	outside := filepath.Join(h.home, "precious")
	must(t, os.MkdirAll(outside, 0o700))
	must(t, os.WriteFile(filepath.Join(outside, "keep"), []byte("x"), 0o600))
	pl := h.sign(h.order(h.item("node-modules/1", schema.ActionDeleteTree, a), h.item("node-modules/2", schema.ActionDeleteTree, b)))
	// After the scan, the folder becomes a link to a folder outside.
	must(t, os.RemoveAll(a))
	must(t, os.Symlink(outside, a))
	rep := h.run(pl)
	if rep.Items[0].State != schema.CleanupItemSkipped || rep.Items[1].State != schema.CleanupItemDeleted {
		t.Fatalf("report = %+v", rep)
	}
	if !exists(filepath.Join(outside, "keep")) || exists(b) {
		t.Error("the target outside is gone, or the other item stays")
	}
}

func TestRunnerSkipsLinkInPath(t *testing.T) {
	h := newHost(t)
	inner := h.dir("real/node_modules", 100)
	outside := filepath.Join(h.home, "precious")
	must(t, os.MkdirAll(filepath.Join(outside, "node_modules"), 0o700))
	must(t, os.WriteFile(filepath.Join(outside, "node_modules", "keep"), []byte("x"), 0o600))
	it := h.item("node-modules/1", schema.ActionDeleteTree, inner)
	// The parent becomes a link to outside, and the inode is copied from
	// the target, so only the link check stops it.
	must(t, os.RemoveAll(filepath.Join(h.allow, "real")))
	must(t, os.Symlink(outside, filepath.Join(h.allow, "real")))
	it.FP = fpOf(t, filepath.Join(outside, "node_modules"))
	rep := h.run(h.sign(h.order(it)))
	if rep.Items[0].State != schema.CleanupItemSkipped || !exists(filepath.Join(outside, "node_modules", "keep")) {
		t.Errorf("report = %+v", rep)
	}
}

func TestRunnerSkipsChangedInode(t *testing.T) {
	h := newHost(t)
	a := h.dir("npm/node_modules", 100)
	pl := h.sign(h.order(h.item("node-modules/1", schema.ActionDeleteTree, a)))
	must(t, os.RemoveAll(a))
	// A new folder with the same name has a new inode. Keep the old one
	// open so the inode is not used again.
	must(t, os.MkdirAll(filepath.Join(h.home, "hold"), 0o700))
	h.dir("npm/node_modules", 100)
	rep := h.run(pl)
	if rep.Items[0].State != schema.CleanupItemSkipped || !strings.Contains(rep.Items[0].Reason, "inode") || !exists(a) {
		t.Errorf("report = %+v", rep)
	}
}

func TestRunnerFolderMtime(t *testing.T) {
	h := newHost(t)
	h.file.Allow = append(h.file.Allow, "~/.npm")
	h.writeFile()
	cache := h.dir("../.npm/_cacache", 100)
	arch := h.dir("releases/20260512-0931", 100)
	pl := h.sign(h.order(h.item("npm-cache/1", schema.ActionDeleteTree, cache), h.item("old-releases/1", schema.ActionDeleteTree, arch)))
	old := time.Now().Add(-time.Hour)
	must(t, os.Chtimes(cache, old, old))
	must(t, os.Chtimes(arch, old, old))
	rep := h.run(pl)
	if rep.Items[0].State != schema.CleanupItemDeleted {
		t.Errorf("cache item: %+v", rep.Items[0])
	}
	if rep.Items[1].State != schema.CleanupItemSkipped || !strings.Contains(rep.Items[1].Reason, "mtime") || !exists(arch) {
		t.Errorf("archive item: %+v", rep.Items[1])
	}
}

func TestRunnerFileItem(t *testing.T) {
	h := newHost(t)
	f := filepath.Join(h.dir("a", 0), "node_modules")
	must(t, os.WriteFile(f, []byte("12345"), 0o600))
	g := filepath.Join(h.dir("b", 0), "node_modules")
	must(t, os.WriteFile(g, []byte("12345"), 0o600))
	pl := h.sign(h.order(h.item("node-modules/1", schema.ActionDeleteTree, f), h.item("node-modules/2", schema.ActionDeleteTree, g)))
	must(t, os.WriteFile(g, []byte("123456"), 0o600))
	rep := h.run(pl)
	if rep.Items[0].State != schema.CleanupItemDeleted || exists(f) {
		t.Errorf("same file: %+v", rep.Items[0])
	}
	if rep.Items[1].State != schema.CleanupItemSkipped || !strings.Contains(rep.Items[1].Reason, "size") || !exists(g) {
		t.Errorf("changed file: %+v", rep.Items[1])
	}
}

func TestRunnerSizeBound(t *testing.T) {
	h := newHost(t)
	a := h.dir("npm", 100_000)
	it := h.item("npm-cache/1", schema.ActionDeleteTree, a)
	it.Bytes = 0
	// 0 × 1.5 + 1 GB is the limit; lower the slack to test the bound.
	if maxFolderBytes(1000) != 1000+500+sizeSlack {
		t.Fatalf("bound = %d", maxFolderBytes(1000))
	}
	root, err := os.OpenRoot(a)
	must(t, err)
	defer root.Close()
	fi, err := root.Lstat(".")
	must(t, err)
	dev, _, _ := fileID(fi)
	w := devWalk{dev: dev}
	if _, err := measure(w, root, "", it, h.now, 50_000); err != ErrTooBig {
		t.Errorf("err = %v, want ErrTooBig", err)
	}
	if n, err := measure(w, root, "", it, h.now, 1<<30); err != nil || n < 100_000 {
		t.Errorf("n = %d, %v", n, err)
	}
}

// After the check, a parent folder becomes a link to another folder in
// the root. The delete must not go to the other folder.
func TestRunnerParentSwap(t *testing.T) {
	for _, file := range []bool{false, true} {
		h := newHost(t)
		mk := func(parent string) string {
			if !file {
				return h.dir(parent+"/node_modules", 100)
			}
			p := filepath.Join(h.dir(parent, 0), "node_modules")
			must(t, os.WriteFile(p, []byte("x"), 0o600))
			return p
		}
		item, other := mk("real"), mk("other")
		pl := h.sign(h.order(h.item("node-modules/1", schema.ActionDeleteTree, item)))
		h.r.afterCheck = func() {
			must(t, os.Rename(filepath.Join(h.allow, "real"), filepath.Join(h.allow, "real-old")))
			must(t, os.Symlink("other", filepath.Join(h.allow, "real")))
		}
		rep := h.run(pl)
		if rep.Items[0].State != schema.CleanupItemSkipped || !strings.Contains(rep.Items[0].Reason, "not the checked") {
			t.Errorf("file %v: report = %+v", file, rep)
		}
		if !exists(other) || !exists(filepath.Join(h.allow, "real-old", "node_modules")) {
			t.Errorf("file %v: a file is gone", file)
		}
	}
}

// Counters are kept by key fingerprint, and a credential id must be
// canonical base64url.
func TestRunnerCounterKeys(t *testing.T) {
	h := newHost(t)
	h.auth.Counter = 5
	if rep := h.run(h.sign(h.order())); rep.State != schema.CleanupDone {
		t.Fatalf("report = %+v", rep)
	}
	fp := cleanup.Fingerprint(h.auth.SPKI())
	if len(h.r.state.Counters) != 1 || h.r.state.Counters[fp] != 5 {
		t.Errorf("counters = %v, want %s", h.r.state.Counters, fp)
	}
	// The same id with other unused bits decodes to the same bytes with a
	// lax decoder.
	h.auth.Counter = 6
	pl := h.sign(h.order())
	id := pl.Approvals[0].CredentialID
	const abc = "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789-_"
	last := strings.IndexByte(abc, id[len(id)-1])
	pl.Approvals[0].CredentialID = id[:len(id)-1] + string(abc[last^1])
	if rep := h.run(pl); rep.Code != schema.BadSignature {
		t.Errorf("non-canonical id: report = %+v", rep)
	}
}

func TestRunnerNoHome(t *testing.T) {
	for _, home := range []string{"", "rel/home"} {
		h := newHost(t)
		a := h.dir("npm", 100)
		h.r.cfg.UserHome = home
		rep := h.run(h.sign(h.order(h.item("npm-cache/1", schema.ActionDeleteTree, a))))
		if rep.Code != schema.BadPolicy || !exists(a) {
			t.Errorf("home %q: report = %+v", home, rep)
		}
	}
}

func TestRunnerSumOverflow(t *testing.T) {
	h := newHost(t)
	a, b := h.dir("a/node_modules", 10), h.dir("b/node_modules", 10)
	x := h.item("node-modules/1", schema.ActionDeleteTree, a)
	x.Bytes = 5_000_000_000
	y := h.item("node-modules/2", schema.ActionDeleteTree, b)
	y.Bytes = math.MaxInt64 - 1_000_000_000
	rep := h.run(h.sign(h.order(x, y)))
	if rep.Code != schema.TooLarge || !exists(a) || !exists(b) {
		t.Errorf("report = %+v", rep)
	}
}

func TestRunnerBudget(t *testing.T) {
	h := newHost(t)
	h.file.MaxBytesPerOrder = "1MB"
	h.writeFile()
	a := h.dir("a/node_modules", 600_000)
	b := h.dir("b/node_modules", 600_000)
	c := h.dir("c/node_modules", 10)
	mk := func(id, p string) schema.CleanupItem {
		it := h.item(id, schema.ActionDeleteTree, p)
		it.Bytes = 1
		return it
	}
	rep := h.run(h.sign(h.order(mk("node-modules/1", a), mk("node-modules/2", b), mk("node-modules/3", c))))
	if rep.State != schema.CleanupDone {
		t.Fatalf("report = %+v", rep)
	}
	if rep.Items[0].State != schema.CleanupItemDeleted || rep.Items[1].Reason != "budget" || rep.Items[2].Reason != "budget" {
		t.Errorf("items = %+v", rep.Items)
	}
	if exists(a) || !exists(b) || !exists(c) {
		t.Error("budget did not stop the next items")
	}
}

func TestRunnerToolAction(t *testing.T) {
	h := newHost(t)
	it := h.dockerItem()
	it.Bytes, it.Params = 1000, map[string]int64{schema.ParamUntilHours: 168}
	rep := h.run(h.sign(h.order(it)))
	if rep.State != schema.CleanupDone || rep.Items[0].State != schema.CleanupItemDeleted || len(h.tools.calls) != 1 || h.tools.calls[0] != schema.ActionDockerPruneImages {
		t.Errorf("report = %+v, calls = %v", rep, h.tools.calls)
	}
}

func TestRunnerBusy(t *testing.T) {
	h := newHost(t)
	h.r.busy.Lock()
	rep := h.run(h.sign(h.order()))
	h.r.busy.Unlock()
	if rep.Code != schema.Busy || h.logCount() != 1 {
		t.Errorf("report = %+v", rep)
	}
}

// The rules with delete_contents need admin rights, so an order cannot
// hold one on this host.
func TestDeleteContentsKeepsFolder(t *testing.T) {
	h := newHost(t)
	d := h.dir("tmp", 100)
	h.dir("tmp/sub", 100)
	it := h.item("temp/1", schema.ActionDeleteContents, d)
	root, err := os.OpenRoot(h.allow)
	must(t, err)
	defer root.Close()
	dir, name, err := openItem(root, "tmp", it)
	must(t, err)
	defer dir.Close()
	if _, err := deleteItem(devWalk{dev: it.FP.Dev}, root, "tmp", dir, name, it, h.now); err != nil {
		t.Fatal(err)
	}
	if ents, _ := os.ReadDir(d); !exists(d) || len(ents) != 0 {
		t.Errorf("entries = %v", ents)
	}
}

func TestDeleteGlobOnlyMatches(t *testing.T) {
	h := newHost(t)
	// The *.dmg rule is a macOS rule.
	h.r.cfg.GOOS = "darwin"
	h.file.Allow = []string{"~/Downloads"}
	h.writeFile()
	d := h.dir("../Downloads", 0)
	for _, n := range []string{"a.dmg", "b.dmg", "c.txt"} {
		must(t, os.WriteFile(filepath.Join(d, n), []byte("x"), 0o600))
	}
	must(t, os.MkdirAll(filepath.Join(d, "d.dmg"), 0o700))
	outside := filepath.Join(h.home, "e.dmg")
	must(t, os.WriteFile(outside, []byte("x"), 0o600))
	must(t, os.Symlink(outside, filepath.Join(d, "e.dmg")))
	it := h.item("installers/1", schema.ActionDeleteGlob, d)
	it.Glob = "*.dmg"
	rep := h.run(h.sign(h.order(it)))
	if rep.Items[0].State != schema.CleanupItemDeleted {
		t.Fatalf("report = %+v", rep)
	}
	for n, want := range map[string]bool{"a.dmg": false, "b.dmg": false, "c.txt": true, "d.dmg": true, "e.dmg": true} {
		if exists(filepath.Join(d, n)) != want {
			t.Errorf("%s exists = %v, want %v", n, !want, want)
		}
	}
	if !exists(outside) {
		t.Error("the link target is gone")
	}
}

func TestGoCacheTrimAge(t *testing.T) {
	h := newHost(t)
	h.r.cfg.GOOS = "linux"
	h.file.Allow = []string{"~/.cache"}
	h.writeFile()
	d := h.dir("../.cache/go-build", 0)
	h.dir("../.cache/go-build/ab", 0)
	oldF, newF := filepath.Join(d, "ab", "old-d"), filepath.Join(d, "ab", "new-d")
	must(t, os.WriteFile(oldF, []byte("x"), 0o600))
	must(t, os.WriteFile(newF, []byte("x"), 0o600))
	old := h.now.Add(-10 * 24 * time.Hour)
	must(t, os.Chtimes(oldF, old, old))
	recent := h.now.Add(-time.Hour)
	must(t, os.Chtimes(newF, recent, recent))
	it := h.item("go-build-cache/1", schema.ActionGoCacheTrim, d)
	it.Params = map[string]int64{schema.ParamUnusedDays: 7}
	rep := h.run(h.sign(h.order(it)))
	if rep.Items[0].State != schema.CleanupItemDeleted || exists(oldF) || !exists(newF) {
		t.Errorf("report = %+v", rep)
	}
}

func TestExecToolsNoShell(t *testing.T) {
	skipOnWindows(t)
	bin := filepath.Join(t.TempDir(), "docker")
	must(t, os.WriteFile(bin, []byte("#!/bin/sh\n"), 0o700))
	var got []string
	tools := &execTools{paths: []string{"/no/such/docker", bin}, timeout: time.Minute, exec: func(_ context.Context, b string, args []string) (string, error) {
		got = append([]string{b}, args...)
		return "", nil
	}}
	cases := map[string]string{
		schema.ActionDockerPruneImages:  bin + " image prune -a -f --filter until=168h",
		schema.ActionDockerBuilderPrune: bin + " builder prune -f --filter until=24h",
	}
	params := map[string]map[string]int64{schema.ActionDockerBuilderPrune: {schema.ParamUntilHours: 24}}
	for action, want := range cases {
		if _, err := tools.Run(context.Background(), action, params[action]); err != nil {
			t.Fatal(err)
		}
		if strings.Join(got, " ") != want {
			t.Errorf("%s: argv %q, want %q", action, got, want)
		}
	}
	for _, a := range []string{schema.ActionDeleteTree, "sh", "docker_prune_images; rm -rf /"} {
		if _, err := tools.Run(context.Background(), a, nil); err != ErrNoTool {
			t.Errorf("%s: err = %v, want ErrNoTool", a, err)
		}
	}
	if _, err := tools.Run(context.Background(), schema.ActionDockerPruneImages, map[string]int64{schema.ParamUntilHours: -1}); err == nil {
		t.Error("a negative param runs")
	}
	none := &execTools{paths: []string{"/no/such/docker"}, exec: tools.exec}
	if _, err := none.Run(context.Background(), schema.ActionDockerPruneImages, nil); err == nil || !strings.Contains(err.Error(), ErrNoTool.Error()) {
		t.Errorf("no binary: err = %v", err)
	}
}

func TestStateReplay(t *testing.T) {
	skipOnWindows(t)
	p := filepath.Join(t.TempDir(), "state.json")
	s, err := LoadState(p)
	must(t, err)
	now := time.Unix(1790000000, 0)
	must(t, s.Use("o1", "n1", now.Unix()+900, now, nil))
	if err := s.Use("o2", "n1", now.Unix()+900, now, nil); err != ErrReplay {
		t.Errorf("same nonce: %v", err)
	}
	if err := s.Use("o1", "n2", now.Unix()+900, now, nil); err != ErrReplay {
		t.Errorf("same order: %v", err)
	}
	// The file keeps the nonce for a new runner.
	s2, err := LoadState(p)
	must(t, err)
	if err := s2.Use("o3", "n1", now.Unix()+900, now, nil); err != ErrReplay {
		t.Errorf("after reload: %v", err)
	}
	// Past its expiry and the keep time, an entry is dropped.
	later := now.Add(keepUsed + time.Hour)
	must(t, s2.Use("o4", "n4", later.Unix()+900, later, nil))
	if _, ok := s2.Nonces["n1"]; ok {
		t.Error("an old nonce is still there")
	}
	// Counters must go up, unless both are 0.
	must(t, s2.Use("o5", "n5", later.Unix()+900, later, map[string]uint32{"k": 0}))
	must(t, s2.Use("o6", "n6", later.Unix()+900, later, map[string]uint32{"k": 5}))
	if err := s2.Use("o7", "n7", later.Unix()+900, later, map[string]uint32{"k": 5}); err != ErrCounter {
		t.Errorf("same counter: %v", err)
	}
	if err := s2.Use("o8", "n8", later.Unix()+900, later, map[string]uint32{"k": 0}); err != ErrCounter {
		t.Errorf("counter back to 0: %v", err)
	}
	fi, _ := os.Stat(p)
	if fi.Mode().Perm() != 0o600 {
		t.Errorf("mode %v", fi.Mode().Perm())
	}
	must(t, os.WriteFile(p, []byte("{bad"), 0o600))
	if _, err := LoadState(p); err == nil {
		t.Error("a bad state file loads")
	}
}

func TestLogModeAndRotate(t *testing.T) {
	skipOnWindows(t)
	p := filepath.Join(t.TempDir(), "cleanup.log")
	l, err := OpenLog(p)
	must(t, err)
	must(t, l.Write(LogEntry{Event: EventRefused, Code: "x"}))
	fi, _ := os.Stat(p)
	if fi.Mode().Perm() != 0o600 {
		t.Errorf("mode %v", fi.Mode().Perm())
	}
	must(t, os.WriteFile(p, make([]byte, logMax), 0o600))
	must(t, l.Write(LogEntry{Event: EventDone}))
	b, _ := os.ReadFile(p)
	if !exists(p+".1") || strings.Count(string(b), "\n") != 1 {
		t.Errorf("no rotate")
	}
}

// An unsigned order must not push the old lines out of the log.
func TestRunnerLogCapsServerText(t *testing.T) {
	h := newHost(t)
	pl := h.sign(h.order())
	pl.Order.ID = strings.Repeat("x", logMax)
	if rep := h.run(pl); rep.Code != schema.BadSignature {
		t.Fatalf("report = %+v", rep)
	}
	if n := len(h.logLines()[0]); n > 2000 {
		t.Errorf("the line has %d bytes", n)
	}
}

func TestPolicyReportOfRunner(t *testing.T) {
	h := newHost(t)
	rep := h.r.PolicyReport()
	if !rep.Enabled || len(rep.Approvers) != 1 || rep.Error != "" {
		t.Errorf("report = %+v", rep)
	}
	must(t, os.Chmod(h.th.CleanupPath(), 0o644))
	if rep := h.r.PolicyReport(); rep.Enabled || rep.Error == "" {
		t.Errorf("bad file: report = %+v", rep)
	}
}

// TestRunnerProjectDir runs a project item with the real Git.
func TestRunnerProjectDir(t *testing.T) {
	// The project rules and the Git binary paths are macOS only.
	if runtime.GOOS != "darwin" {
		t.Skip("macOS only")
	}
	cases := map[string]struct {
		change func(repo, target string, at time.Time) error
		// want is a part of the skip reason. Empty means deleted.
		want string
	}{
		"idle": {func(string, string, time.Time) error { return nil }, ""},
		"source changed": {func(repo, _ string, at time.Time) error {
			return os.Chtimes(filepath.Join(repo, "main.swift"), at, at)
		}, "changed in the last 30 days"},
		"folder mtime changed": {func(_, target string, at time.Time) error {
			return os.Chtimes(target, at, at)
		}, "mtime"},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			git, err := exec.LookPath("git")
			if err != nil {
				t.Skip("no git")
			}
			h := newHost(t)
			t.Setenv("HOME", h.home)
			t.Setenv("XDG_CONFIG_HOME", h.home)
			// The project rules are macOS rules.
			h.r.cfg.GOOS = "darwin"
			repo := h.dir("app", 0)
			must(t, exec.Command(git, "init", "-q", repo).Run())
			target := h.dir("app/.build", 100_000)
			must(t, os.WriteFile(filepath.Join(repo, ".gitignore"), []byte(".build/\n"), 0o600))
			must(t, os.WriteFile(filepath.Join(repo, "main.swift"), []byte("x"), 0o600))
			old := h.now.Add(-60 * 24 * time.Hour)
			for _, f := range []string{".gitignore", "main.swift", ".build/data.bin"} {
				must(t, os.Chtimes(filepath.Join(repo, f), old, old))
			}
			pl := h.sign(h.order(h.item("project-build/1", schema.ActionDeleteTree, target)))
			must(t, c.change(repo, target, h.now.Add(-time.Hour)))
			it := h.run(pl).Items[0]
			if c.want == "" {
				if it.State != schema.CleanupItemDeleted || exists(target) {
					t.Errorf("item = %+v, want deleted", it)
				}
				return
			}
			if it.State != schema.CleanupItemSkipped || !strings.Contains(it.Reason, c.want) || !exists(target) {
				t.Errorf("item = %+v, want skipped: %s", it, c.want)
			}
		})
	}
}
