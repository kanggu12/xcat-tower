package image

import (
	"cmp"
	"maps"
	"slices"
	"strings"

	"github.com/kanggu12/xcat-tower/internal/core/nodes"
)

// Change is one thing that is not the same in two images. Old or New is "" where only
// one of them has it.
type Change struct {
	Name string `json:"name"`
	Old  string `json:"old"`
	New  string `json:"new"`
}

// Text is a file that the images were made with and that was not the same.
type Text struct {
	Path  string   `json:"path"`
	Lines []string `json:"lines"` // Each with "+" or "-" before it.
}

// Changes is how one image differs from another.
type Changes struct {
	Kernel   []Change `json:"kernel"` // One or none.
	Packages []Change `json:"packages"`
	Attrs    []Change `json:"attrs"`
	Lists    []Text   `json:"files"`
}

// None reports whether nothing differs.
func (c *Changes) None() bool {
	return len(c.Kernel)+len(c.Packages)+len(c.Attrs)+len(c.Lists) == 0
}

// Diff compares two images by their records. Files that nobody recorded, such as those
// that somebody changed by hand in one of them, are not compared.
func Diff(a, b *Record) *Changes {
	c := &Changes{}
	if a.Kernel != b.Kernel {
		c.Kernel = []Change{{"", a.Kernel, b.Kernel}}
	}
	c.Packages = differ(packages(a.Packages, b.Packages), packages(b.Packages, a.Packages))
	attrs := func(r *Record) map[string]string {
		own := maps.Clone(r.Attrs)
		delete(own, "rootimgdir") // Every image has one of its own.
		return own
	}
	c.Attrs = differ(attrs(a), attrs(b))
	for _, path := range union(a.Lists, b.Lists) {
		if lines := difference(a.Lists[path], b.Lists[path]); len(lines) > 0 {
			c.Lists = append(c.Lists, Text{path, lines})
		}
	}
	return c
}

// union returns the keys that either of two maps has, in their order.
func union(a, b map[string]string) []string {
	all := slices.AppendSeq(slices.Collect(maps.Keys(a)), maps.Keys(b))
	slices.SortFunc(all, func(x, y string) int { return cmp.Or(nodes.Compare(x, y), cmp.Compare(x, y)) })
	return slices.Compact(all)
}

// differ returns what two maps do not have in common.
func differ(a, b map[string]string) []Change {
	var all []Change
	for _, k := range union(a, b) {
		if a[k] != b[k] {
			all = append(all, Change{k, a[k], b[k]})
		}
	}
	return all
}

// packages is a list of "name version arch" by the names. A name that is there for
// several processors, in this list or the other, has its processor behind it. A kernel
// can be there in several versions.
func packages(list, other []string) map[string]string {
	archs := map[string]map[string]bool{}
	for _, p := range slices.Concat(list, other) {
		if f := strings.Fields(p); len(f) == 3 {
			if archs[f[0]] == nil {
				archs[f[0]] = map[string]bool{}
			}
			archs[f[0]][f[2]] = true
		}
	}
	all := map[string]string{}
	for _, p := range list {
		f := strings.Fields(p)
		if len(f) != 3 {
			continue
		}
		name := f[0]
		if len(archs[name]) > 1 {
			name += "." + f[2]
		}
		if all[name] != "" {
			f[1] = all[name] + ", " + f[1]
		}
		all[name] = f[1]
	}
	return all
}

// most is the number of lines up to which their order counts. Comparing longer texts in
// order would take too much memory, and no list of packages is that long.
const most = 4000

// difference returns the lines that only one of two texts has.
func difference(a, b string) []string {
	x, y := lines(a), lines(b)
	for len(x) > 0 && len(y) > 0 && x[0] == y[0] {
		x, y = x[1:], y[1:]
	}
	for len(x) > 0 && len(y) > 0 && x[len(x)-1] == y[len(y)-1] {
		x, y = x[:len(x)-1], y[:len(y)-1]
	}
	var out []string
	if len(x) > most || len(y) > most {
		return []string{"- (too long to compare)", "+ (too long to compare)"}
	}
	// same[i][j] is how many lines the rests from i and j on have in common, in order.
	same := make([][]int16, len(x)+1)
	for i := range same {
		same[i] = make([]int16, len(y)+1)
	}
	for i := len(x) - 1; i >= 0; i-- {
		for j := len(y) - 1; j >= 0; j-- {
			if x[i] == y[j] {
				same[i][j] = same[i+1][j+1] + 1
			} else {
				same[i][j] = max(same[i+1][j], same[i][j+1])
			}
		}
	}
	i, j := 0, 0
	for i < len(x) || j < len(y) {
		switch {
		case i < len(x) && j < len(y) && x[i] == y[j]:
			i, j = i+1, j+1
		case j == len(y) || i < len(x) && same[i+1][j] >= same[i][j+1]:
			out = append(out, "-"+x[i])
			i++
		default:
			out = append(out, "+"+y[j])
			j++
		}
	}
	return out
}

func lines(s string) []string {
	if s == "" {
		return nil
	}
	return strings.Split(strings.TrimSuffix(s, "\n"), "\n")
}
