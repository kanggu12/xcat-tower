package visible

import (
	"strings"
	"testing"
	"unicode/utf8"
)

func TestText(t *testing.T) {
	for in, want := range map[string]string{
		"cn1: on\n\tcn2: off\n":  "cn1: on\n\tcn2: off\n",
		"고장 난 디스크":               "고장 난 디스크",
		"a\r\nb\r\n":             "a\nb\n",
		"ok\rnot ok":             `ok\x0dnot ok`,
		"\x1b[2Jgone":            `\x1b[2Jgone`,
		"\x1b]0;title\x07":       `\x1b]0;title\x07`,
		"\u009b2J":               `\x9b2J`, // The same as ESC [, in one character.
		"a\x9bb":                 `a\x9bb`,
		"\u202Etxt.exe":          `\u202etxt.exe`,
		"del\x7f and nul\x00 \b": `del\x7f and nul\x00 \x08`,
	} {
		if got := Text(in); got != want {
			t.Errorf("%q: got %q, want %q", in, got, want)
		}
	}
}

// Whatever comes in, nothing is left that a terminal would act on.
func FuzzText(f *testing.F) {
	f.Add("a\x1b[2J\r\n\u202e\xff")
	f.Fuzz(func(t *testing.T, s string) {
		got := Text(s)
		if strings.ContainsFunc(got, acts) || !utf8.ValidString(got) || Text(got) != got {
			t.Errorf("%q became %q", s, got)
		}
	})
}
