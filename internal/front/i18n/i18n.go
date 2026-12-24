// Package i18n holds the words shown to people, in English and Korean. What
// other programs read is the same in every language: --json and the exit status.
package i18n

import (
	"errors"
	"fmt"
	"strings"

	"github.com/kanggu12/xcat-tower/internal/core/reason"
	"github.com/kanggu12/xcat-tower/internal/core/state"
)

// Lang is a language code.
type Lang string

// The languages there are texts in.
const (
	English Lang = "en"
	Korean  Lang = "ko"
)

// current is the language in use, set once at the start.
var current = English

// Set uses a language.
func Set(l Lang) { current = l }

// Detect picks the language from the locale, in the order of setlocale(3).
func Detect(lookup func(string) (string, bool)) Lang {
	for _, k := range []string{"LC_ALL", "LC_MESSAGES", "LANG"} {
		v, ok := lookup(k)
		if !ok || v == "" {
			continue
		}
		// "ko_KR.UTF-8" is the language, the country and the encoding. Another
		// language can start with the same letters, as Konkani does with "kok".
		if i := strings.IndexAny(v, "_.@-"); i >= 0 {
			v = v[:i]
		}
		if strings.EqualFold(v, "ko") || strings.EqualFold(v, "korean") {
			return Korean
		}
		return English // The first one that is set decides.
	}
	return English
}

// T returns the text for key, formatted with args. A key that is in no catalog
// is shown as it is, which the catalog test finds.
func T(key string, args ...any) string {
	s, ok := catalogs[current][key]
	if !ok {
		s = key
	}
	if len(args) == 0 {
		return s
	}
	return fmt.Sprintf(s, args...)
}

// N is T for a count, which is the first argument. English has a form of its own
// for 1, in the key with ".one" at the end.
func N(key string, n int) string {
	if _, ok := catalogs[current][key+".one"]; ok && n == 1 {
		return T(key+".one", Count(n))
	}
	return T(key, Count(n))
}

// Count writes a number with commas between the thousands.
func Count(n int) string {
	s := fmt.Sprint(n)
	for i := len(s) - 3; i > 0; i -= 3 {
		s = s[:i] + "," + s[i:]
	}
	return s
}

// State is the word for a state.
func State(s state.State) string { return T("state." + s.String()) }

// Why says why something is as it is. An error of another kind, such as a
// command that failed, says itself what is wrong.
func Why(err error) string {
	if err == nil {
		return ""
	}
	var r *reason.Reason
	if !errors.As(err, &r) {
		// Every place this is shown in is one line.
		return strings.ReplaceAll(err.Error(), "\n", "; ")
	}
	key := "why." + r.Code
	if r.About == "" {
		// Some have a text of their own for when there is nothing to name.
		if _, ok := catalogs[current][key+".none"]; ok {
			key += ".none"
		}
		return T(key)
	}
	return T(key, r.About)
}

var catalogs = map[Lang]map[string]string{English: en, Korean: ko}
