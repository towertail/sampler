package scan

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"sort"
	"strings"
	"testing"
	"time"
)

// dump writes each folder of the full tree as one line, with the
// subfolders in name order.
func dump(t *Tree) string {
	var b strings.Builder
	var walk func(d *Dir)
	walk = func(d *Dir) {
		globs := make([]string, 0, len(d.globs))
		for g, n := range d.globs {
			globs = append(globs, fmt.Sprintf("%s=%d", g, n))
		}
		sort.Strings(globs)
		fmt.Fprintf(&b, "%s own=%d files=%d newest=%d marks=%d noaccess=%v stamp=%d/%d/%d fp=%d/%d big=%v globs=%v\n",
			t.Path(d), d.own, d.ownFiles, d.newest, d.marks, d.noAccess, d.mtimeNs, d.ctimeNs, d.ino, d.dev, d.mtime, d.big, globs)
		kids := append([]*Dir(nil), d.kids...)
		sort.Slice(kids, func(i, j int) bool { return kids[i].name < kids[j].name })
		for _, k := range kids {
			walk(k)
		}
	}
	walk(t.Root)
	return b.String()
}

func TestIndexRoundTrip(t *testing.T) {
	root := tempRoot(t)
	writeFile(t, filepath.Join(root, "a.bin"), 2<<20)
	writeFile(t, filepath.Join(root, "code", "go.mod"), 100)
	writeFile(t, filepath.Join(root, "code", "x", "y.log"), 3000)
	if err := os.Mkdir(filepath.Join(root, "code", ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	opts := Options{Root: root, KeepFileBytes: 1 << 20, Globs: []string{"*.log"}}
	tree, err := NewWalker(opts).Run(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	ts := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	meta := IndexMeta{Root: root, OS: runtime.GOOS, Dev: 7, FullTS: ts, BuiltTS: ts.Add(time.Hour), FSUsed: 42,
		Source: "mtime", KeepFileBytes: 1 << 20, Globs: []string{"*.log"}}

	dir := filepath.Join(tempRoot(t), "scan-index")
	store := NewIndexStore(dir)
	if err := store.Save(tree, meta); err != nil {
		t.Fatal(err)
	}
	got, gotMeta, err := store.Load(root)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(gotMeta, meta) {
		t.Errorf("meta = %+v, want %+v", gotMeta, meta)
	}
	if g, w := dump(got), dump(tree); g != w {
		t.Errorf("tree:\n%s\nwant:\n%s", g, w)
	}
	for i, k := range got.Root.kids {
		if k.top != i || k.depth != 1 {
			t.Errorf("kid %s: top %d depth %d", k.name, k.top, k.depth)
		}
	}
	if runtime.GOOS != "windows" {
		if fi, err := os.Stat(dir); err != nil || fi.Mode().Perm() != 0o700 {
			t.Errorf("folder mode = %v, %v", fi.Mode().Perm(), err)
		}
		if fi, err := os.Stat(store.path(root)); err != nil || fi.Mode().Perm() != 0o600 {
			t.Errorf("file mode = %v, %v", fi.Mode().Perm(), err)
		}
	}
	if entries, _ := os.ReadDir(dir); len(entries) != 1 {
		t.Errorf("index folder has %d files, want 1", len(entries))
	}
	if _, _, err := store.Load(filepath.Join(root, "code")); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("load of a root with no index: %v", err)
	}
}

func TestIndexBad(t *testing.T) {
	root := tempRoot(t)
	writeFile(t, filepath.Join(root, "f"), 100)
	tree, err := NewWalker(Options{Root: root}).Run(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	store := NewIndexStore(tempRoot(t))
	if err := store.Save(tree, IndexMeta{Root: root, OS: runtime.GOOS}); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(store.path(root))
	if err != nil {
		t.Fatal(err)
	}

	if err := os.WriteFile(store.path(root), raw[:len(raw)/2], 0o600); err != nil {
		t.Fatal(err)
	}
	if _, _, err := store.Load(root); !errors.Is(err, ErrIndexBad) {
		t.Errorf("truncated file: err = %v, want ErrIndexBad", err)
	}

	// The index of root, in the file of another root.
	other := filepath.Join(root, "other")
	if err := os.WriteFile(store.path(other), raw, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, _, err := store.Load(other); !errors.Is(err, ErrIndexBad) {
		t.Errorf("other root: err = %v, want ErrIndexBad", err)
	}
}
