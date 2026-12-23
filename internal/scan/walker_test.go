package scan

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"testing"
	"time"

	"github.com/towertail/sampler/pkg/schema"
)

func writeFile(t testing.TB, p string, size int) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, make([]byte, size), 0o644); err != nil {
		t.Fatal(err)
	}
}

func alloc(t testing.TB, p string) int64 {
	t.Helper()
	st, err := lstat(p)
	if err != nil {
		t.Fatal(err)
	}
	return st.alloc
}

// root returns a temp folder with no symlinks in its path.
func tempRoot(t testing.TB) string {
	t.Helper()
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	return root
}

func TestWalkerTotals(t *testing.T) {
	root := tempRoot(t)
	files := map[string]int{
		"a.bin":             3 << 20,
		"docs/b.txt":        10_000,
		"docs/deep/c/d.bin": 2 << 20,
		"code/go.mod":       100,
	}
	var want int64
	for p, n := range files {
		writeFile(t, filepath.Join(root, p), n)
		want += alloc(t, filepath.Join(root, p))
	}
	if err := os.Mkdir(filepath.Join(root, "empty"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(root, "code", ".git"), 0o755); err != nil {
		t.Fatal(err)
	}

	tree, err := NewWalker(Options{Root: root, KeepFileBytes: 1 << 20}).Run(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	tree.rollup()
	if tree.Root.bytes != want {
		t.Errorf("bytes = %d, want %d", tree.Root.bytes, want)
	}
	if tree.Files != 4 {
		t.Errorf("files = %d, want 4", tree.Files)
	}
	// root, docs, deep, c, code, .git, empty
	if tree.Dirs != 7 {
		t.Errorf("dirs = %d, want 7", tree.Dirs)
	}
	code := tree.find(filepath.Join(root, "code"))
	if code == nil || code.marks&markGit == 0 || code.marks&markProject == 0 {
		t.Errorf("code marks = %v, want git and project", code)
	}
	if len(tree.Root.big) != 1 || tree.Root.big[0].name != "a.bin" {
		t.Errorf("big files of root = %v, want a.bin", tree.Root.big)
	}
}

func TestWalkerLinks(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("symlinks need extra rights on Windows")
	}
	root := tempRoot(t)
	p := filepath.Join(root, "data", "big.bin")
	writeFile(t, p, 1<<20)
	if err := os.Link(p, filepath.Join(root, "data", "hard.bin")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(root, filepath.Join(root, "data", "loop")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(p, filepath.Join(root, "soft.bin")); err != nil {
		t.Fatal(err)
	}

	tree, err := NewWalker(Options{Root: root}).Run(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	tree.rollup()
	if tree.Files != 1 {
		t.Errorf("files = %d, want 1: a hard link counts once and symlinks do not count", tree.Files)
	}
	if want := alloc(t, p); tree.Root.bytes != want {
		t.Errorf("bytes = %d, want %d", tree.Root.bytes, want)
	}
}

func TestWalkerNoAccess(t *testing.T) {
	if runtime.GOOS == "windows" || os.Getuid() == 0 {
		t.Skip("needs Unix modes and a user that is not root")
	}
	root := tempRoot(t)
	locked := filepath.Join(root, "locked")
	writeFile(t, filepath.Join(locked, "secret"), 1000)
	writeFile(t, filepath.Join(root, "open", "f"), 1000)
	if err := os.Chmod(locked, 0); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.Chmod(locked, 0o755) })

	tree, err := NewWalker(Options{Root: root}).Run(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	if tree.NoAccessCount != 1 || len(tree.NoAccess) != 1 || tree.NoAccess[0] != locked {
		t.Errorf("no access = %v (%d), want [%s]", tree.NoAccess, tree.NoAccessCount, locked)
	}
	if tree.Files != 1 {
		t.Errorf("files = %d, want 1", tree.Files)
	}

	if _, err := NewWalker(Options{Root: locked}).Run(context.Background(), nil); err == nil {
		t.Error("walk of a root with no access: got no error")
	}
}

func TestWalkerRootNotFolder(t *testing.T) {
	root := tempRoot(t)
	writeFile(t, filepath.Join(root, "f"), 10)
	if _, err := NewWalker(Options{Root: filepath.Join(root, "f")}).Run(context.Background(), nil); err == nil {
		t.Error("walk of a file: got no error")
	}
	if _, err := NewWalker(Options{Root: filepath.Join(root, "missing")}).Run(context.Background(), nil); err == nil {
		t.Error("walk of a missing folder: got no error")
	}
}

func TestWalkerSkip(t *testing.T) {
	root := tempRoot(t)
	writeFile(t, filepath.Join(root, "keep", "f"), 1000)
	writeFile(t, filepath.Join(root, "skip", "f"), 1000)
	tree, err := NewWalker(Options{Root: root, Skip: []string{filepath.Join(root, "skip")}}).Run(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	if tree.Files != 1 || tree.find(filepath.Join(root, "skip")) != nil {
		t.Errorf("files = %d, want 1 and no skip folder", tree.Files)
	}
}

// makeTree writes n empty files in folders of 100 files.
func makeTree(t testing.TB, n int) string {
	t.Helper()
	root := tempRoot(t)
	for i := 0; i < n; i += 100 {
		dir := filepath.Join(root, fmt.Sprintf("d%03d", i/10000), fmt.Sprintf("e%04d", i/100))
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		for j := 0; j < 100 && i+j < n; j++ {
			f, err := os.Create(filepath.Join(dir, fmt.Sprintf("f%02d", j)))
			if err != nil {
				t.Fatal(err)
			}
			f.Close()
		}
	}
	return root
}

func TestWalkerCancel(t *testing.T) {
	root := makeTree(t, 3_000)
	ctx, cancel := context.WithCancel(context.Background())
	var at time.Time
	w := NewWalker(Options{Root: root, Workers: 2, ProgressInterval: time.Millisecond})
	_, err := w.Run(ctx, func(schema.ScanProgress) {
		if at.IsZero() {
			at = time.Now()
			cancel()
		}
	})
	if err == nil {
		t.Skip("the walk ended before the first progress line")
	}
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v, want context.Canceled", err)
	}
	if d := time.Since(at); d > 500*time.Millisecond {
		t.Errorf("walk stopped %v after cancel, want < 500ms", d)
	}
}

// blockedOpen is os.Open, but the open of path does not return before
// the test ends. It closes started at that open.
func blockedOpen(t *testing.T, path string) (open func(string) (dirReader, error), started chan struct{}) {
	started, release := make(chan struct{}), make(chan struct{})
	t.Cleanup(func() { close(release) })
	return func(p string) (dirReader, error) {
		if p == path {
			close(started)
			<-release
			return nil, fs.ErrClosed
		}
		return os.Open(p)
	}, started
}

func TestWalkerBlockedDir(t *testing.T) {
	root := tempRoot(t)
	writeFile(t, filepath.Join(root, "ok", "a"), 1<<20)
	writeFile(t, filepath.Join(root, "stuck", "b"), 1<<20)
	stuck := filepath.Join(root, "stuck")
	open, _ := blockedOpen(t, stuck)

	tree, err := NewWalker(Options{Root: root, DirTimeout: 200 * time.Millisecond, open: open}).Run(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	tree.rollup()
	if want := alloc(t, filepath.Join(root, "ok", "a")); tree.Root.bytes != want {
		t.Errorf("bytes = %d, want %d", tree.Root.bytes, want)
	}
	if !slices.Equal(tree.Blocked, []string{stuck}) || !slices.Equal(tree.NoAccess, []string{stuck}) || tree.NoAccessCount != 1 {
		t.Errorf("blocked = %v, no access = %v (%d), want %s", tree.Blocked, tree.NoAccess, tree.NoAccessCount, stuck)
	}
}

func TestWalkerCancelBlocked(t *testing.T) {
	root := tempRoot(t)
	stuck := filepath.Join(root, "stuck")
	writeFile(t, filepath.Join(stuck, "b"), 100)
	open, started := blockedOpen(t, stuck)
	ctx, cancel := context.WithCancel(context.Background())
	go func() {
		<-started
		cancel()
	}()

	start := time.Now()
	_, err := NewWalker(Options{Root: root, DirTimeout: time.Minute, open: open}).Run(ctx, nil)
	if !errors.Is(err, context.Canceled) || time.Since(start) > 10*time.Second {
		t.Errorf("err = %v after %s, want a quick cancel", err, time.Since(start))
	}
}

func TestWalkerProgress(t *testing.T) {
	root := makeTree(t, 3000)
	var lines []schema.ScanProgress
	w := NewWalker(Options{Root: root, ProgressInterval: time.Millisecond, UsedBytes: 42})
	if _, err := w.Run(context.Background(), func(p schema.ScanProgress) { lines = append(lines, p) }); err != nil {
		t.Fatal(err)
	}
	p := w.progress(time.Now())
	if p.T != schema.ScanLineProgress || p.Files != 3000 || p.UsedBytes != 42 || p.Top == nil {
		t.Errorf("progress = %+v", p)
	}
}

// ageDirs sets the mtime of each folder below root to one hour ago, so
// that no folder change is racy.
func ageDirs(t testing.TB, root string) {
	t.Helper()
	old := time.Now().Add(-time.Hour)
	err := filepath.WalkDir(root, func(p string, e fs.DirEntry, err error) error {
		if err != nil || !e.IsDir() {
			return err
		}
		return os.Chtimes(p, old, old)
	})
	if err != nil {
		t.Fatal(err)
	}
}

// updateFixture writes a small tree, ages it and walks it.
func updateFixture(t *testing.T) (string, Options, *Tree) {
	t.Helper()
	root := tempRoot(t)
	writeFile(t, filepath.Join(root, "a", "big.bin"), 2<<20)
	writeFile(t, filepath.Join(root, "a", "b", "small"), 1000)
	writeFile(t, filepath.Join(root, "a", "b", "c", "x.log"), 5000)
	writeFile(t, filepath.Join(root, "d", "y"), 3000)
	ageDirs(t, root)
	opts := Options{Root: root, KeepFileBytes: 1 << 20, Globs: []string{"*.log", "*.bin"}}
	base, err := NewWalker(opts).Run(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	return root, opts, base
}

// checkUpdate runs Walker.Update on base and checks that the tree is equal
// to the tree of a new full walk.
func checkUpdate(t *testing.T, opts Options, base *Tree) (*Tree, UpdateStats) {
	t.Helper()
	got, stats, err := NewWalker(opts).Update(context.Background(), base, nil)
	if err != nil {
		t.Fatal(err)
	}
	full, err := NewWalker(opts).Run(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	if g, w := dump(got), dump(full); g != w {
		t.Errorf("update:\n%s\nfull walk:\n%s", g, w)
	}
	if got.Files != full.Files || got.Dirs != full.Dirs {
		t.Errorf("files/dirs = %d/%d, want %d/%d", got.Files, got.Dirs, full.Files, full.Dirs)
	}
	return got, stats
}

func TestWalkerUpdateUnchanged(t *testing.T) {
	_, opts, base := updateFixture(t)
	want := dump(base)
	got, stats := checkUpdate(t, opts, base)
	if stats.DirsRead != 0 || stats.DirsChecked != 5 || stats.FilesChecked != 1 {
		t.Errorf("stats = %+v, want 0 read, 5 checked, 1 file", stats)
	}
	if dump(got) != want {
		t.Error("the tree differs from the base")
	}
}

func TestWalkerUpdateNewFolder(t *testing.T) {
	root, opts, base := updateFixture(t)
	writeFile(t, filepath.Join(root, "d", "new", "f1"), 4000)
	writeFile(t, filepath.Join(root, "d", "new", "f2.log"), 2<<20)
	got, stats := checkUpdate(t, opts, base)
	if stats.DirsRead != 2 {
		t.Errorf("dirs read = %d, want 2", stats.DirsRead)
	}
	if got.find(filepath.Join(root, "d", "new")) == nil {
		t.Error("no new folder in the tree")
	}
}

func TestWalkerUpdateRemoved(t *testing.T) {
	root, opts, base := updateFixture(t)
	base.rollup()
	before := base.find(filepath.Join(root, "a")).bytes
	if err := os.RemoveAll(filepath.Join(root, "a", "b")); err != nil {
		t.Fatal(err)
	}
	got, stats := checkUpdate(t, opts, base)
	got.rollup()
	if got.find(filepath.Join(root, "a", "b")) != nil {
		t.Error("the removed folder is in the tree")
	}
	if after := got.find(filepath.Join(root, "a")).bytes; after >= before {
		t.Errorf("bytes of a = %d, want less than %d", after, before)
	}
	if stats.DirsRead != 1 {
		t.Errorf("dirs read = %d, want 1", stats.DirsRead)
	}
}

func TestWalkerUpdateGrowInPlace(t *testing.T) {
	root, opts, base := updateFixture(t)
	p := filepath.Join(root, "a", "big.bin")
	f, err := os.OpenFile(p, os.O_APPEND|os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.Write(make([]byte, 5<<20)); err != nil {
		t.Fatal(err)
	}
	f.Close()
	got, stats := checkUpdate(t, opts, base)
	if stats.DirsRead != 0 || stats.FilesChecked != 1 {
		t.Errorf("stats = %+v, want 0 read and 1 file", stats)
	}
	a := got.find(filepath.Join(root, "a"))
	if len(a.big) != 1 || a.big[0].bytes != alloc(t, p) || a.globs["*.bin"] != alloc(t, p) {
		t.Errorf("big = %v, globs = %v, want %d bytes", a.big, a.globs, alloc(t, p))
	}
}

func TestWalkerUpdateRacy(t *testing.T) {
	root := tempRoot(t)
	writeFile(t, filepath.Join(root, "a", "f"), 100)
	opts := Options{Root: root}
	base, err := NewWalker(opts).Run(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	// The folders changed just now: an update reads them again.
	_, stats := checkUpdate(t, opts, base)
	if stats.DirsRead != 2 {
		t.Errorf("dirs read = %d, want 2", stats.DirsRead)
	}
}

func BenchmarkWalk200k(b *testing.B) {
	root := makeTree(b, 200_000)
	b.ResetTimer()
	for range b.N {
		tree, err := NewWalker(Options{Root: root}).Run(context.Background(), nil)
		if err != nil {
			b.Fatal(err)
		}
		if tree.Files != 200_000 {
			b.Fatalf("files = %d", tree.Files)
		}
		tree.Prune(DefaultMinBytes, DefaultMinFrac, DefaultMaxDepth)
	}
}

// BenchmarkWalkerUpdate compares a full walk and an update with no
// change of a tree of 200 000 files.
func BenchmarkWalkerUpdate(b *testing.B) {
	root := makeTree(b, 200_000)
	ageDirs(b, root)
	opts := Options{Root: root, KeepFileBytes: 1 << 20}
	base, err := NewWalker(opts).Run(context.Background(), nil)
	if err != nil {
		b.Fatal(err)
	}
	b.Run("Run", func(b *testing.B) {
		for range b.N {
			if _, err := NewWalker(opts).Run(context.Background(), nil); err != nil {
				b.Fatal(err)
			}
		}
	})
	b.Run("Update", func(b *testing.B) {
		for range b.N {
			t, stats, err := NewWalker(opts).Update(context.Background(), base, nil)
			if err != nil {
				b.Fatal(err)
			}
			if t.Files != 200_000 || stats.DirsRead != 0 {
				b.Fatalf("files = %d, stats = %+v", t.Files, stats)
			}
		}
	})
}

// TestWalkerFingerprint checks that the walk keeps the dev, inode and
// mtime of each folder, also for a racy change.
func TestWalkerFingerprint(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("no device and inode on Windows")
	}
	root := tempRoot(t)
	writeFile(t, filepath.Join(root, "a", "f"), 100)
	tree, err := NewWalker(Options{Root: root}).Run(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{root, filepath.Join(root, "a")} {
		st, err := lstat(p)
		if err != nil {
			t.Fatal(err)
		}
		want := schema.Fingerprint{Dev: st.dev, Ino: st.ino, Kind: schema.FingerprintDir, Mtime: st.mtimeNs / int64(time.Second)}
		if got := tree.fingerprint(tree.find(p)); got != want || got.Ino == 0 || got.Mtime == 0 {
			t.Errorf("%s: fingerprint %+v, want %+v", p, got, want)
		}
	}
}
