package cleanup

import (
	"strings"
	"unicode/utf8"
)

// control tells if r can change how a terminal shows text: C0, DEL, C1
// (ESC is C0) and the bidi controls.
func control(r rune) bool {
	switch {
	case r < 0x20, r == 0x7f, r >= 0x80 && r <= 0x9f:
		return true
	case r == 0x200e, r == 0x200f, r >= 0x202a && r <= 0x202e, r >= 0x2066 && r <= 0x2069:
		return true
	}
	return r == utf8.RuneError
}

// SafeText removes control characters and bad UTF-8 from a text that
// came from the server, so that it is safe to show on a terminal.
func SafeText(s string) string {
	return strings.Map(func(r rune) rune {
		if control(r) {
			return -1
		}
		return r
	}, s)
}

// HasControl tells if s has control characters or bad UTF-8.
func HasControl(s string) bool {
	return strings.IndexFunc(s, control) >= 0
}
