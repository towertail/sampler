package cleanup

import "testing"

func TestNeverListBlocks(t *testing.T) {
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
