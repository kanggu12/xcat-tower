// Package visible makes text of other programs safe to show. A node, a job's
// owner or a file of an image can put anything into what is read here, and a
// terminal obeys what it is sent: it would clear the screen, or draw a line that
// nobody wrote.
package visible

import (
	"fmt"
	"strings"
	"unicode/utf8"
)

// Text returns s with every character that a terminal would act on written out,
// as in "\x1b[2J". The ends of lines and tabs stay as they are.
func Text(s string) string {
	s = strings.ReplaceAll(s, "\r\n", "\n") // A line's end from a program that means a terminal.
	if !strings.ContainsFunc(s, acts) && utf8.ValidString(s) {
		return s // Nearly always, and then nothing is copied.
	}
	var b strings.Builder
	for i := 0; i < len(s); {
		r, n := utf8.DecodeRuneInString(s[i:])
		switch {
		case r == utf8.RuneError && n == 1: // A byte that is no text in UTF-8.
			fmt.Fprintf(&b, `\x%02x`, s[i])
		case !acts(r):
			b.WriteRune(r)
		case r < 0x100:
			fmt.Fprintf(&b, `\x%02x`, r)
		default:
			fmt.Fprintf(&b, `\u%04x`, r)
		}
		i += n
	}
	return b.String()
}

// acts reports whether a terminal does something for r instead of drawing it.
func acts(r rune) bool {
	switch {
	case r == '\n' || r == '\t':
		return false
	case r < 0x20, r >= 0x7f && r < 0xa0: // The control characters, of both sets.
		return true
	case r >= 0x202a && r <= 0x202e, r >= 0x2066 && r <= 0x2069:
		return true // These turn the direction of what follows around.
	}
	return false
}
