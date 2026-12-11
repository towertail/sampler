package cleanup

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

func TestNeverListBlocks(t *testing.T) {
	skipOnWindows(t)
	n := BuiltinNever("darwin", "/Users/dev")
	for _, p := range []string{"/", "/Users", "/Users/dev", "/Users/dev/", "/Users/dev/Documents/x", "/usr/lib", "/usr",
		"a/.git/b", "/Users/dev/p/.git/objects", "/Users/dev/Library", "/System/Library", "/opt/homebrew", "/private/var/x",
		"/Users/dev/.ssh/id", "/Users/dev/.towertail/cleanup.yaml", "/Users/dev/Library/Keychains/x", "/Users/dev/.Trash/x", ""} {
		if !n.Blocks(p) {
			t.Errorf("%q is not blocked", p)
		}
	}
	for _, p := range []string{"/Users/dev/Library/Caches/x", "/Users/dev/Library/Developer/Xcode/DerivedData", "/Users/dev/.npm/_cacache", "/Users/dev/code/app/node_modules"} {
		if n.Blocks(p) {
			t.Errorf("%q is blocked", p)
		}
	}
	l := BuiltinNever("linux", "/home/dev")
	for _, p := range []string{"/home", "/home/dev", "/etc/passwd", "/var", "/var/lib/docker", "/root/x", "/proc/1"} {
		if !l.Blocks(p) {
			t.Errorf("linux: %q is not blocked", p)
		}
	}
	if l.Blocks("/home/dev/.cache/pip") {
		t.Error("linux: pip cache is blocked")
	}
	w := BuiltinNever("windows", `C:\Users\dev`)
	for _, p := range []string{`C:\`, `c:\windows\system32`, `C:\Program Files\x`, `C:\Users\dev`, `C:\Users`} {
		if !w.Blocks(p) {
			t.Errorf("windows: %q is not blocked", p)
		}
	}
	if w.Blocks(`C:\Users\dev\AppData\Local\npm-cache\_cacache`) {
		t.Error("windows: npm cache is blocked")
	}
}

// macOS compares names without case and in one Unicode form, so the list
// must too.
func TestNeverListFold(t *testing.T) {
	skipOnWindows(t)
	n := BuiltinNever("darwin", "/Users/Dev")
	for _, p := range []string{"/users/dev", "/USERS/DEV", "/USERS/DEV/.SSH/x", "/Users/Dev/p/.GIT/x", "/Users/dev/.\u212Aube/config",
		"/users/dev/library", "/Users/Dev/Library/Caches/cafe\u0301", "/SYSTEM/x"} {
		if !n.Blocks(p) {
			t.Errorf("%q is not blocked", p)
		}
	}
	if n.Blocks("/Users/Dev/Library/Caches/caf\u00e9") {
		t.Error("an NFC name in an allowed folder is blocked")
	}
	l := BuiltinNever("linux", "/home/dev")
	if l.Blocks("/home/dev/.cache/A\u0301") || l.Blocks("/home/dev/.SSH/x") {
		t.Error("linux: the list is not case-sensitive")
	}
}

func TestNeverListNoHome(t *testing.T) {
	for _, home := range []string{"", "rel/home"} {
		for _, goos := range []string{"linux", "darwin"} {
			n := BuiltinNever(goos, home)
			if !n.Blocks("/tmp/x/y") || !n.Blocks("/home/dev/.cache/pip") {
				t.Errorf("%s, home %q: a path is not blocked", goos, home)
			}
		}
	}
}

// Another spelling of a never path (a link, or a case variant on a file
// system that compares without case) is blocked by its identity.
func TestNeverListIdentity(t *testing.T) {
	skipOnWindows(t)
	base, err := filepath.EvalSymlinks(t.TempDir())
	must(t, err)
	d := filepath.Join(base, "Never")
	must(t, os.MkdirAll(filepath.Join(d, "a", "b"), 0o700))
	link := filepath.Join(base, "alias")
	must(t, os.Symlink(d, link))
	n := NeverList{exact: []string{filepath.Join(d, "a", "b")}, tree: []string{d}}
	for _, p := range []string{filepath.Join(link, "x"), filepath.Join(link, "a")} {
		if !n.Blocks(p) {
			t.Errorf("%q is not blocked", p)
		}
	}
	if _, err := os.Stat(filepath.Join(base, "NEVER")); err != nil {
		t.Skip("the file system compares names with case")
	}
	e := NeverList{exact: []string{filepath.Join(d, "a", "b")}}
	for _, c := range []struct {
		n NeverList
		p string
	}{{n, filepath.Join(base, "NEVER", "x")}, {e, filepath.Join(base, "NEVER", "A")}} {
		if !c.n.Blocks(c.p) {
			t.Errorf("%q is not blocked", c.p)
		}
	}
	if e.Blocks(filepath.Join(base, "NEVER", "A", "B", "c")) {
		t.Error("a path below an exact entry is blocked")
	}
}

// Cleanup refuses all orders on Windows, so the Unix path and mode checks do not apply there.
func skipOnWindows(t *testing.T) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("cleanup is not supported on Windows")
	}
}
