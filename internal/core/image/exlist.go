package image

import (
	"regexp"
	"strings"
)

// Leaves is what packimage leaves out of the packed file on purpose, by the lists that a
// definition names (exlist).
type Leaves struct{ out, in []pattern }

// Exlist reads the texts of those lists.
func Exlist(texts ...string) *Leaves {
	// packimage has these in every list, for what liteimg puts into an image.
	l := &Leaves{}
	for _, p := range []string{"./etc/init.d/statelite", "./etc/rc.sysinit.backup", "./.statelite*", "./.default*", "./.statebackup*"} {
		l.out = append(l.out, glob(p))
	}
	comment := regexp.MustCompile(`(?s)\s*#.*`)
	for _, text := range texts {
		for line := range strings.Lines(text) {
			// packimage drops blanks at the end of a line, and the line ends of DOS, in the lists
			// that another one includes. Where it does not, such a line leaves nothing out, and
			// what is packed all the same is nothing to complain about.
			if line = strings.TrimRight(comment.ReplaceAllString(line, ""), " \t\r\n"); line == "" {
				continue
			}
			// A line that begins with + has something packed after all.
			if in, ok := strings.CutPrefix(line, "+"); ok {
				l.in = append(l.in, glob(in))
				continue
			}
			l.out = append(l.out, glob(strings.TrimPrefix(line, "-")))
		}
	}
	return l
}

// Out reports whether a file is left out. Its path is from the root of the image, without a
// slash at the start.
func (l *Leaves) Out(path string) bool {
	path = "./" + path // As find has it, which packimage asks.
	for _, p := range l.in {
		if p.fits(path) {
			return false
		}
	}
	for _, p := range l.out {
		if p.fits(path) {
			return true
		}
	}
	return false
}

// pattern is one of find's. In it a star stands for slashes, too, so none of Go's will do.
type pattern struct {
	start string // Most patterns can be ruled out by how they begin, and there are thousands of files.
	whole *regexp.Regexp
}

func (p pattern) fits(path string) bool {
	return strings.HasPrefix(path, p.start) && p.whole.MatchString(path)
}

func glob(text string) pattern {
	p := pattern{start: text}
	if i := strings.IndexAny(text, `*?[\`); i >= 0 {
		p.start = text[:i]
	}
	var b strings.Builder
	b.WriteString(`(?s)^`)
	for i := 0; i < len(text); i++ {
		switch c := text[i]; c {
		case '*':
			b.WriteString(`.*`)
		case '?':
			b.WriteString(`.`)
		case '\\': // What follows stands for itself.
			if i++; i < len(text) {
				b.WriteString(regexp.QuoteMeta(text[i : i+1]))
			}
		case '[':
			one, n := set(text[i+1:])
			b.WriteString(one)
			i += n
		default:
			b.WriteString(regexp.QuoteMeta(text[i : i+1]))
		}
	}
	b.WriteString(`$`)
	whole, err := regexp.Compile(b.String())
	if err != nil { // A set such as [z-a], which fits nothing.
		whole = regexp.MustCompile(`$.^`)
	}
	p.whole = whole
	return p
}

// set is what comes after a [ as a regexp has it, and how long it is.
func set(text string) (string, int) {
	b, i := "[", 0
	if strings.HasPrefix(text, "!") || strings.HasPrefix(text, "^") {
		b, i = "[^", 1
	}
	for first := i; i < len(text); i++ {
		switch c := text[i]; {
		case c == ']' && i > first: // Right at the start it is one of the set.
			return b + "]", i + 1
		case c == '[' && strings.HasPrefix(text[i:], "[:"): // Such as [:digit:], which a regexp has, too.
			if end := strings.Index(text[i:], ":]"); end > 0 {
				b += text[i : i+end+2]
				i += end + 1
				continue
			}
			b += `\[`
		case c == '-':
			b += "-"
		case c == '\\' && i+1 < len(text): // What follows stands for itself.
			i++
			b += regexp.QuoteMeta(text[i : i+1])
		case strings.IndexByte(`[]^\`, c) >= 0:
			b += `\` + string(c)
		default:
			b += text[i : i+1]
		}
	}
	return `\[`, 0 // It never ends, so it is no set.
}
