package attrib

import (
	"path"
	"slices"
	"strings"
	"unicode/utf8"
)

// argv is the argument list of a process, argv[0] first.
type argv []string

// has tells whether one of the names is an argument. A name that starts
// with "--" also matches "--name=value".
func (a argv) has(names ...string) bool {
	for _, arg := range a {
		for _, n := range names {
			if arg == n || strings.HasPrefix(n, "--") && strings.HasPrefix(arg, n+"=") {
				return true
			}
		}
	}
	return false
}

// value returns the value of the first flag in names, as "-m x" or "--model=x".
func (a argv) value(names ...string) string {
	for i, arg := range a {
		for _, n := range names {
			if arg == n && i+1 < len(a) {
				return a[i+1]
			}
			if strings.HasPrefix(n, "--") && strings.HasPrefix(arg, n+"=") {
				return arg[len(n)+1:]
			}
		}
	}
	return ""
}

// endsWith tells whether an argument ends with one of the suffixes. Both
// slash styles match.
func (a argv) endsWith(suffixes ...string) bool {
	for _, arg := range a {
		arg = strings.ReplaceAll(arg, `\`, "/")
		for _, s := range suffixes {
			if strings.HasSuffix(arg, s) {
				return true
			}
		}
	}
	return false
}

// contains tells whether an argument holds the text.
func (a argv) contains(text string) bool {
	return slices.ContainsFunc(a, func(arg string) bool {
		return strings.Contains(strings.ReplaceAll(arg, `\`, "/"), text)
	})
}

// subcommand returns the first argument that is not a flag. It skips argv[0],
// the script of an interpreter, and the values of valueFlags.
func (a argv) subcommand(valueFlags ...string) string {
	if len(a) == 0 {
		return ""
	}
	i := 1
	if isInterpreter(a[0]) {
		for i < len(a) && strings.HasPrefix(a[i], "-") {
			i++
		}
		i++
	}
	for ; i < len(a); i++ {
		switch {
		case slices.Contains(valueFlags, a[i]):
			i++
		case !strings.HasPrefix(a[i], "-"):
			return a[i]
		}
	}
	return ""
}

func isInterpreter(name string) bool {
	n := normName(path.Base(strings.ReplaceAll(name, `\`, "/")))
	return n == "node" || n == "bun"
}

// promptTitle returns the first non-empty line of a prompt, cut to 80 runes.
func promptTitle(s string) string {
	for _, line := range strings.Split(s, "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		if utf8.RuneCountInString(line) > titleRunes {
			return string([]rune(line)[:titleRunes])
		}
		return line
	}
	return ""
}

const titleRunes = 80
