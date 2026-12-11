// Package cleanup runs signed cleanup orders on the host. It checks the
// signature, the host file, the never list and the fingerprint of each
// item, and deletes only inside an os.Root of an allow root.
package cleanup

import (
	"os"
	"path"
	"path/filepath"
	"strings"
	"unicode"

	"github.com/towertail/sampler/internal/scan"
)

// NeverList holds the paths that cleanup never deletes. It wins over the
// host file.
type NeverList struct {
	// fold compares paths with case folding (macOS and Windows).
	fold bool
	// nfd refuses a path with a combining mark (macOS: APFS compares
	// names in one Unicode form, so such a path can name a never path).
	nfd     bool
	windows bool
	// noHome blocks each path: the home folder is not known.
	noHome bool
	// exact: the path and each folder above it are blocked.
	exact []string
	// tree: the path, each folder above it and all below it are blocked.
	tree []string
}

// BuiltinNever returns the never list of an OS. home is the home folder.
// An empty or relative home blocks each path.
func BuiltinNever(goos, home string) NeverList {
	n := NeverList{windows: goos == "windows", fold: goos == "windows" || goos == "darwin", nfd: goos == "darwin"}
	if home == "" || !(filepath.IsAbs(home) || n.abs(n.norm(home))) {
		n.noHome = true
		return n
	}
	h := func(p string) string { return home + "/" + p }
	switch goos {
	case "windows":
		n.exact = []string{`C:\`, home, h("AppData"), h("AppData/Local"), h("AppData/Roaming"), `C:\Users`}
		n.tree = []string{
			`C:\Windows`, `C:\Program Files`, `C:\Program Files (x86)`, `C:\ProgramData`, `C:\Recovery`, `C:\System Volume Information`,
			h("Documents"), h("Desktop"), h("Pictures"), h("Videos"), h("Music"), h("OneDrive"), h(".ssh"), h(".gnupg"), h(".towertail"),
		}
	default:
		n.exact = []string{"/", home, "/home", "/var", "/tmp", "/opt", "/srv", "/mnt", "/media"}
		n.tree = []string{
			"/usr", "/bin", "/sbin", "/etc", "/dev",
			h("Documents"), h("Desktop"), h("Pictures"), h("Movies"), h("Music"), h("Videos"),
			h(".ssh"), h(".gnupg"), h(".towertail"), h(".config"), h(".kube"), h(".aws"),
		}
		switch goos {
		case "darwin":
			n.exact = append(n.exact, "/Users", "/Volumes", h("Library"), h("Library/Application Support"), h("Library/Containers"))
			n.tree = append(n.tree, "/System", "/private", "/Library", "/Applications", "/cores", "/opt/homebrew/var",
				h("Library/Keychains"), h("Library/Mobile Documents"), h("Library/Mail"), h("Library/Messages"))
		case "linux":
			n.exact = append(n.exact, "/nix")
			n.tree = append(n.tree, "/boot", "/proc", "/sys", "/run", "/root", "/lib", "/lib32", "/lib64", "/var/lib", "/var/db", "/nix/store", "/snap")
		}
	}
	for _, p := range scan.RulesFor(goos).Never {
		if rest, ok := strings.CutPrefix(p, "~/"); ok {
			p = h(rest)
		}
		n.tree = append(n.tree, p)
	}
	for i := range n.exact {
		n.exact[i] = filepath.Clean(n.exact[i])
	}
	for i := range n.tree {
		n.tree[i] = filepath.Clean(n.tree[i])
	}
	return n
}

// norm gives a clean path with "/" as the separator, case folded when
// the file system compares names without case.
func (n NeverList) norm(p string) string {
	if n.windows {
		p = strings.ReplaceAll(p, `\`, "/")
	}
	if n.fold {
		p = strings.Map(foldRune, p)
	}
	return path.Clean(p)
}

// foldRune maps r to one rune of its case class: the lower case of the
// smallest rune of its simple fold orbit. So K, k and U+212A (Kelvin
// sign) give k. Two singletons that APFS maps to ASCII are mapped too.
func foldRune(r rune) rune {
	switch r {
	case 0x037E:
		return ';'
	case 0x1FEF:
		return '`'
	}
	m := r
	for f := unicode.SimpleFold(r); f != r; f = unicode.SimpleFold(f) {
		m = min(m, f)
	}
	return unicode.ToLower(m)
}

func (n NeverList) abs(p string) bool {
	if n.windows {
		return len(p) >= 2 && p[1] == ':' && (len(p) == 2 || p[2] == '/')
	}
	return strings.HasPrefix(p, "/")
}

// within is true when p is base or below base.
func within(p, base string) bool {
	if p == base {
		return true
	}
	if !strings.HasSuffix(base, "/") {
		base += "/"
	}
	return strings.HasPrefix(p, base)
}

// Blocks is true for a path that cleanup must not delete: a path that is
// not absolute, a path with a .git segment, a path on or above a list
// entry, and a path below a tree entry. It compares the text (case folded
// on macOS and Windows) and, for paths that exist, the file identity
// (device and inode) after symlinks, so another spelling of a never path
// is blocked too.
func (n NeverList) Blocks(p string) bool {
	if n.noHome || n.blocksText(p) {
		return true
	}
	real, err := filepath.EvalSymlinks(p)
	if err == nil && real != p && n.blocksText(real) {
		return true
	}
	return n.blocksID(p)
}

func (n NeverList) blocksText(p string) bool {
	if n.nfd && strings.IndexFunc(p, func(r rune) bool { return unicode.Is(unicode.Mn, r) }) >= 0 {
		return true
	}
	q := n.norm(p)
	if q == "" || !n.abs(q) {
		return true
	}
	for _, seg := range strings.Split(q, "/") {
		if seg == ".git" {
			return true
		}
	}
	for _, e := range n.exact {
		if within(n.norm(e), q) {
			return true
		}
	}
	for _, e := range n.tree {
		e = n.norm(e)
		if within(e, q) || within(q, e) {
			return true
		}
	}
	return false
}

// chain gives the identity of p and of each folder above it, after
// symlinks. A part that is not there ends the chain. self is the
// identity of p when p is there.
func chain(p string) (ids map[fileKey]bool, self fileKey, ok bool) {
	ids = map[fileKey]bool{}
	cur := filepath.Clean(p)
	real, err := filepath.EvalSymlinks(cur)
	ok = err == nil
	for err != nil {
		parent := filepath.Dir(cur)
		if parent == cur {
			return ids, self, false
		}
		cur = parent
		real, err = filepath.EvalSymlinks(cur)
	}
	for c := real; ; c = filepath.Dir(c) {
		if fi, err := os.Lstat(c); err == nil {
			if k, kok := keyOf(fi); kok {
				ids[k] = true
				if c == real && ok {
					self = k
				}
			}
		}
		if filepath.Dir(c) == c {
			break
		}
	}
	return ids, self, ok
}

func (n NeverList) blocksID(p string) bool {
	if n.windows {
		return false
	}
	pids, self, pok := chain(p)
	if len(pids) == 0 {
		return false
	}
	check := func(e string, under bool) bool {
		eids, eself, eok := chain(e)
		if under && eok && pids[eself] {
			return true
		}
		return pok && eids[self]
	}
	for _, e := range n.exact {
		if check(e, false) {
			return true
		}
	}
	for _, e := range n.tree {
		if check(e, true) {
			return true
		}
	}
	return false
}

// ids gives the identity of each entry that is there. A walk does not go
// into such a folder (for example a bind mount).
func (n NeverList) ids() map[fileKey]bool {
	out := map[fileKey]bool{}
	for _, e := range append(append([]string(nil), n.exact...), n.tree...) {
		if fi, err := os.Stat(e); err == nil {
			if k, ok := keyOf(fi); ok {
				out[k] = true
			}
		}
	}
	return out
}

// Paths returns the entries, for display.
func (n NeverList) Paths() (exact, tree []string) {
	return append([]string(nil), n.exact...), append([]string(nil), n.tree...)
}
