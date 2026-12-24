package nodes

import (
	"math/rand/v2"
	"slices"
	"strings"
	"testing"
)

func TestFold(t *testing.T) {
	for _, c := range []struct{ in, want string }{
		{"", ""},
		{"n1", "n1"},
		{"n10 n2 n1 n3", "n1-n3 n10"},
		{"n2 n1", "n1 n2"},
		{"n08 n09 n10 n11", "n08-n11"},
		{"n8 n9 n10 n11", "n8-n11"},
		{"n099 n100 n101", "n099-n101"},
		{"n9 n10 n011", "n9 n10 n011"}, // The width changes in the middle.
		{"n1 n2 n3 n3 n2", "n1-n3"},    // A node named twice.
		{"r1n1 r1n2 r1n3 r2n1 r2n2 r2n3", "r1n1-r1n3 r2n1-r2n3"},
		{"r1n9 r2n9 r3n9", "r1n9-r3n9"},      // Another part than the last may count.
		{"r1n1 r2n1 r2n2", "r1n1 r2n1 r2n2"}, // Two parts in turn may not.
		{"gpu-1 gpu-2 gpu-3", "gpu-1:gpu-3"},
		{"n1-ib n2-ib n3-ib", "n1-ib:n3-ib"},
		{"login a1 a2 a3", "a1-a3 login"},
		{"1 2 3", "1-3"},
		{"n18446744073709551615 n18446744073709551616 n18446744073709551617", "n18446744073709551615-n18446744073709551617"},
	} {
		if got := strings.Join(Fold(strings.Fields(c.in)), " "); got != c.want {
			t.Errorf("%q: got %q, want %q", c.in, got, c.want)
		}
	}
}

func TestHosts(t *testing.T) {
	for in, want := range map[string]string{
		"": "", "n1": "n1", "n1 n2 n3 n7": "n[1-3],n7", "n098 n099 n100": "n[098-100]", "n1-ib n2-ib n3-ib": "n[1-3]-ib", "r1n9 r2n9 r3n9": "r[1-3]n9",
	} {
		if got := Hosts(strings.Fields(in)); got != want {
			t.Errorf("%q: got %q, want %q", in, got, want)
		}
	}
}

func TestTheInputIsLeftAsItWas(t *testing.T) {
	in := []string{"n3", "n1", "n2"}
	Fold(in)
	if !slices.Equal(in, []string{"n3", "n1", "n2"}) {
		t.Errorf("the caller's list was changed to %v", in)
	}
}

// expand reads an item the way xCAT's NodeRange does: at ":", or at a single
// "-", counting in the one part that differs.
func expand(t *testing.T, item string) []string {
	t.Helper()
	left, right, ranged := strings.Cut(item, ":")
	if !ranged && strings.Count(item, "-") == 1 && !strings.HasSuffix(item, "-ib") {
		left, right, ranged = strings.Cut(item, "-")
	}
	if !ranged {
		return []string{item}
	}
	names := []string{left}
	for l, r := split(left), split(right); !slices.Equal(l, r); {
		at := 0
		for l[at] == r[at] {
			at++
		}
		l[at] = next(l[at])
		names = append(names, strings.Join(l, ""))
		if len(names) > 5000 {
			t.Fatalf("%q does not end", item)
		}
	}
	return names
}

// No node may be lost and none made up, whatever the names look like.
func TestFoldNamesTheSameNodes(t *testing.T) {
	r := rand.New(rand.NewPCG(1, 2))
	forms := []func(int) string{
		func(i int) string { return "n" + digits(i, 1) },
		func(i int) string { return "c" + digits(i, 4) },
		func(i int) string { return "r" + digits(i/12, 2) + "u" + digits(i%12, 1) },
		func(i int) string { return "gpu" + digits(i, 2) + "-ib" },
		func(i int) string { return "r" + digits(i%7, 1) + "n" + digits(i/7, 1) + "x" },
	}
	for range 400 {
		var in []string
		for range r.IntN(60) {
			in = append(in, forms[r.IntN(len(forms))](r.IntN(120)))
		}
		var got []string
		for _, item := range Fold(in) {
			got = append(got, expand(t, item)...)
		}
		want := slices.Clone(in)
		slices.Sort(want)
		want = slices.Compact(want)
		slices.Sort(got)
		if !slices.Equal(got, want) {
			t.Fatalf("%v folded to %v, which is %v", in, Fold(in), got)
		}
	}
}

func digits(n, width int) string {
	s := ""
	for ; n > 0 || s == ""; n /= 10 {
		s = string(rune('0'+n%10)) + s
	}
	return strings.Repeat("0", max(0, width-len(s))) + s
}
