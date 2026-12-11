package cleanup

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	"github.com/towertail/sampler/pkg/schema"
)

func TestFdPath(t *testing.T) {
	if runtime.GOOS != "darwin" && runtime.GOOS != "linux" {
		t.Skip("no fd path on this OS")
	}
	d := filepath.Join(t.TempDir(), "a")
	must(t, os.MkdirAll(d, 0o700))
	r, err := os.OpenRoot(d)
	must(t, err)
	defer r.Close()
	p, err := fdPath(r)
	must(t, err)
	a, err := os.Stat(p)
	must(t, err)
	b, err := os.Stat(d)
	must(t, err)
	if !os.SameFile(a, b) || !filepath.IsAbs(p) {
		t.Errorf("fd path %q is not %q", p, d)
	}
}

// devTree makes d/f, d/sub/g and gives the device of d.
func devTree(t *testing.T) (string, uint64) {
	t.Helper()
	d := t.TempDir()
	must(t, os.MkdirAll(filepath.Join(d, "sub"), 0o700))
	must(t, os.WriteFile(filepath.Join(d, "f"), []byte("x"), 0o600))
	must(t, os.WriteFile(filepath.Join(d, "sub", "g"), []byte("x"), 0o600))
	fi, err := os.Lstat(d)
	must(t, err)
	dev, _, ok := fileID(fi)
	if !ok {
		t.Skip("no device")
	}
	return d, dev
}

// The walk does not go into another device (a mount point below the item).
func TestDevWalkOtherDevice(t *testing.T) {
	d, dev := devTree(t)
	r, err := os.OpenRoot(d)
	must(t, err)
	defer r.Close()
	it := schema.CleanupItem{Action: schema.ActionDeleteContents}
	w := devWalk{dev: dev + 1}
	if _, err := measure(w, r, "", it, time.Now(), 1<<40); !errors.Is(err, ErrOtherDevice) {
		t.Errorf("measure: err = %v", err)
	}
	if _, err := deleteItem(w, r, ".", r, "", it, time.Now()); !errors.Is(err, ErrOtherDevice) {
		t.Errorf("delete: err = %v", err)
	}
	if !exists(filepath.Join(d, "f")) || !exists(filepath.Join(d, "sub", "g")) {
		t.Error("an entry on another device is gone")
	}
}

// A folder of the never list below the item (a bind mount) stays.
func TestDevWalkNeverBelow(t *testing.T) {
	d, dev := devTree(t)
	fi, err := os.Lstat(filepath.Join(d, "sub"))
	must(t, err)
	k, _ := keyOf(fi)
	r, err := os.OpenRoot(d)
	must(t, err)
	defer r.Close()
	w := devWalk{dev: dev, never: map[fileKey]bool{k: true}}
	_, err = deleteItem(w, r, ".", r, "", schema.CleanupItem{Action: schema.ActionDeleteContents}, time.Now())
	if !errors.Is(err, ErrNeverBelow) {
		t.Errorf("err = %v", err)
	}
	if exists(filepath.Join(d, "f")) || !exists(filepath.Join(d, "sub", "g")) {
		t.Error("the walk went into the never folder, or did not delete the rest")
	}
}

func TestSafeText(t *testing.T) {
	in := "a\x1b[2Kb\nc\rd\x07e\u009bf‮g\x7fh\xffi é"
	if got := SafeText(in); got != "a[2Kbcdefghi é" {
		t.Errorf("SafeText = %q", got)
	}
	if !HasControl(in) || HasControl("Fritz MacBook (Touch ID) é") {
		t.Error("HasControl is wrong")
	}
}
