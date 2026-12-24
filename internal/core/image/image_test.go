package image

import (
	"testing"
	"time"
)

func TestName(t *testing.T) {
	day := time.Date(2026, 12, 24, 23, 0, 0, 0, time.FixedZone("", 9*3600))
	taken := func(names ...string) func(string) bool {
		return func(n string) bool {
			for _, t := range names {
				if t == n {
					return true
				}
			}
			return false
		}
	}
	for _, c := range []struct {
		pattern string
		taken   func(string) bool
		want    string
	}{
		{"{date}-{n}", taken(), "r.20261224-1"},
		{"{date}-{n}", taken("r.20261224-1", "r.20261224-2"), "r.20261224-3"},
		{"{date}-{n}", taken("r.20261224-2"), "r.20261224-1"}, // One that was deleted, or never came to be.
		{"v{n}", taken("r.v1"), "r.v2"},
	} {
		if got := Name("r", c.pattern, day, c.taken); got != c.want {
			t.Errorf("%s: got %s, want %s", c.pattern, got, c.want)
		}
	}
}

func TestPlain(t *testing.T) {
	for s, want := range map[string]bool{
		"rocky9.6-x86_64-netboot-compute.20261224-1": true, "/install/netboot/rocky9.6/x86_64/c++": true,
		"": false, "-t": false, "a b": false, "a;b": false, "$HOME": false, "a'b": false, "a*": false, "a\n": false, "이미지": false,
	} {
		if Plain(s) != want {
			t.Errorf("%q: got %v", s, !want)
		}
	}
}

func TestPacked(t *testing.T) {
	r := Record{Files: []File{{Name: "kernel", Size: 1}, {Name: "initrd-stateless.gz", Size: 2}, {Name: "rootimg.cpio.gz", Size: 4}}}
	if r.Packed() != 4 || (&Record{}).Packed() != 0 {
		t.Errorf("got %d", r.Packed())
	}
}

func TestFit(t *testing.T) {
	now := time.Now()
	for _, c := range []struct {
		what string
		r    Record
		want bool
	}{
		{"it is being made", Record{}, false},
		{"it is whole, and nobody has checked it", Record{Whole: now}, false},
		{"it was checked", Record{Whole: now, Checked: now}, true},
		{"it was rejected", Record{Whole: now, Rejected: "no driver"}, false},
		{"it was good once, and was rejected later", Record{Whole: now, Checked: now, Rejected: "no driver"}, false},
	} {
		if c.r.Fit() != c.want {
			t.Errorf("%s: got %v", c.what, !c.want)
		}
	}
}
