// Package nodes puts node names in the order people count them, and writes many
// of them as a short xCAT noderange.
package nodes

import (
	"slices"
	"strings"
)

// split cuts a name into its runs of digits and what is between them:
// "r01n12-ib" gives "r", "01", "n", "12", "-ib". Every second part is a number,
// so a name that starts with a digit has an empty first part.
func split(name string) []string {
	var parts []string
	start, digits := 0, false
	for i := 0; i < len(name); i++ {
		if d := name[i] >= '0' && name[i] <= '9'; d != digits {
			parts, start, digits = append(parts, name[start:i]), i, d
		}
	}
	return append(parts, name[start:])
}

// Compare orders names by the size of the numbers in them: n2 before n10.
func Compare(a, b string) int {
	x, y := split(a), split(b)
	for i := range min(len(x), len(y)) {
		c := 0
		if i%2 == 1 {
			// As text, so that a number of any length can be compared.
			m, n := strings.TrimLeft(x[i], "0"), strings.TrimLeft(y[i], "0")
			if c = len(m) - len(n); c == 0 {
				c = strings.Compare(m, n)
			}
		} else {
			c = strings.Compare(x[i], y[i])
		}
		if c != 0 {
			return c
		}
	}
	if c := len(x) - len(y); c != 0 {
		return c
	}
	return strings.Compare(a, b) // n1 and n01 are two nodes.
}

// next adds one to a number and keeps its width: 09 gives 10, 9 gives 10.
func next(number string) string {
	b := []byte(number)
	for i := len(b) - 1; i >= 0; i-- {
		if b[i] < '9' {
			b[i]++
			return string(b)
		}
		b[i] = '0'
	}
	return "1" + string(b)
}

// step returns which part of a name counts up by one from a to b, when all the
// others are the same.
func step(a, b []string) (at int, ok bool) {
	if len(a) != len(b) {
		return 0, false
	}
	at = -1
	for i := range a {
		if a[i] == b[i] {
			continue
		}
		if at >= 0 || i%2 == 0 || next(a[i]) != b[i] {
			return 0, false
		}
		at = i
	}
	return at, at >= 0
}

// run is names in which one part counts up by one. Without such a part it is one name.
type run struct {
	first, last string
	names, part int
}

// runs puts names in order and into runs, each as long as it can be.
func runs(names []string) []run {
	sorted := slices.Clone(names)
	slices.SortFunc(sorted, Compare)
	sorted = slices.Compact(sorted)
	var all []run
	for i := 0; i < len(sorted); {
		// A run is as long as the same part keeps counting: xCAT counts one part only.
		last, part := i, -1
		for prev := split(sorted[i]); last+1 < len(sorted); last++ {
			cur := split(sorted[last+1])
			at, ok := step(prev, cur)
			if !ok || (part >= 0 && at != part) {
				break
			}
			prev, part = cur, at
		}
		if last-i < 2 { // Two names are as short as the range and easier to read.
			all = append(all, run{first: sorted[i], names: 1})
			i++
			continue
		}
		all = append(all, run{sorted[i], sorted[last], last - i + 1, part})
		i = last + 1
	}
	return all
}

// Fold writes names as items of a noderange, in order: n1, n2, n3, n7 gives
// "n1-n3" and "n7". Each item can be handed to xCAT's own commands as it is.
func Fold(names []string) []string {
	var items []string
	for _, r := range runs(names) {
		switch {
		case r.names == 1:
			items = append(items, r.first)
		// With a dash in the names xCAT cannot tell where a "-" range is cut.
		case strings.Contains(r.first, "-"):
			items = append(items, r.first+":"+r.last)
		default:
			items = append(items, r.first+"-"+r.last)
		}
	}
	return items
}

// Hosts writes names as Slurm takes them: n1, n2, n3, n7 gives "n[1-3],n7".
func Hosts(names []string) string {
	var items []string
	for _, r := range runs(names) {
		if r.names == 1 {
			items = append(items, r.first)
			continue
		}
		a, b := split(r.first), split(r.last)
		items = append(items, strings.Join(a[:r.part], "")+"["+a[r.part]+"-"+b[r.part]+"]"+strings.Join(a[r.part+1:], ""))
	}
	return strings.Join(items, ",")
}
