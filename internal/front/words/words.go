// Package words holds the texts shown to people, each under a key, so that they
// can be read through and changed in one place.
package words

import (
	"errors"
	"fmt"
	"strconv"
	"strings"

	"github.com/kanggu12/xcat-tower/internal/core/reason"
	"github.com/kanggu12/xcat-tower/internal/core/state"
)

// T returns the text for key, formatted with args. A key without one is
// shown as it is, which a test finds.
func T(key string, args ...any) string {
	s, ok := texts[key]
	if !ok {
		s = key
	}
	if len(args) == 0 {
		return s
	}
	return fmt.Sprintf(s, args...)
}

// N is T for a count, which is the first argument. Some have a form of
// their own for 1, in the key with ".one" at the end.
func N(key string, n int) string {
	if _, ok := texts[key+".one"]; ok && n == 1 {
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

// Size writes a number of bytes as ls -h does.
func Size(n int64) string {
	value, unit := float64(n), 0
	for value >= 1024 && unit < 4 {
		value, unit = value/1024, unit+1
	}
	if unit == 0 {
		return strconv.FormatInt(n, 10) + "B"
	}
	digits := 0
	if value < 10 {
		digits = 1
	}
	return strconv.FormatFloat(value, 'f', digits, 64) + string("BKMGT"[unit])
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
		if _, ok := texts[key+".none"]; ok {
			key += ".none"
		}
		if strings.Contains(T(key), "%s") { // Somebody has typed an empty name.
			return T(key, `""`)
		}
		return T(key)
	}
	if r.Code == reason.NoRoom { // Two numbers of bytes.
		var need, free int64
		if _, err := fmt.Sscanf(r.About, "%d/%d", &need, &free); err == nil {
			return T(key, Size(need), Size(free))
		}
	}
	if n, err := strconv.ParseInt(r.About, 10, 64); err == nil && r.Code == reason.LowRoom {
		return T(key, Size(n))
	}
	return T(key, r.About)
}
