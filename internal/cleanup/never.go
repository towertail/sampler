// Package cleanup runs signed cleanup orders on the host. It checks the
// signature, the host file, the never list and the fingerprint of each
// item, and deletes only inside an os.Root of an allow root.
package cleanup

import (
	"path"
	"strings"

	"github.com/towertail/sampler/internal/scan"
)

// NeverList holds the paths that cleanup never deletes. It wins over the
// host file.
type NeverList struct {
	windows bool
	// exact: the path and each folder above it are blocked.
	exact []string
	// tree: the path, each folder above it and all below it are blocked.
	tree []string
}

// BuiltinNever returns the never list of an OS. home is the home folder.
func BuiltinNever(goos, home string) NeverList {
	n := NeverList{windows: goos == "windows"}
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
		n.exact[i] = n.norm(n.exact[i])
	}
	for i := range n.tree {
		n.tree[i] = n.norm(n.tree[i])
	}
	return n
}

// norm gives a clean path with "/" as the separator. Windows paths are
// lower case.
func (n NeverList) norm(p string) string {
	if n.windows {
		p = strings.ToLower(strings.ReplaceAll(p, `\`, "/"))
	}
	return path.Clean(p)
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
// entry, and a path below a tree entry.
func (n NeverList) Blocks(p string) bool {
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
		if within(e, q) {
			return true
		}
	}
	for _, e := range n.tree {
		if within(e, q) || within(q, e) {
			return true
		}
	}
	return false
}

// Paths returns the entries, for display.
func (n NeverList) Paths() (exact, tree []string) {
	return append([]string(nil), n.exact...), append([]string(nil), n.tree...)
}
