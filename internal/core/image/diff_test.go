package image

import (
	"reflect"
	"strings"
	"testing"
)

func TestDiff(t *testing.T) {
	a := &Record{
		Kernel:   "5.14-1",
		Packages: []string{"acl 1-1 x86_64", "glibc 2-1 i686", "glibc 2-1 x86_64", "kernel 5.14-1 x86_64", "nano 5-1 x86_64"},
		Attrs:    map[string]string{"rootimgdir": "/a", "pkglist": "/p", "addkcmdline": "quiet"},
		Lists:    map[string]string{"/p": "bash\nnano\nvim\n", "/gone": "x\n"},
	}
	b := &Record{
		Kernel:   "5.14-2",
		Packages: []string{"acl 1-1 x86_64", "glibc 2-1 i686", "glibc 2-2 x86_64", "kernel 5.14-1 x86_64", "kernel 5.14-2 x86_64", "tmux 3-1 x86_64"},
		Attrs:    map[string]string{"rootimgdir": "/b", "pkglist": "/p", "exlist": "/e"},
		Lists:    map[string]string{"/p": "bash\nvim\ntmux\n"},
	}
	got := Diff(a, b)
	want := &Changes{
		Kernel:   []Change{{"", "5.14-1", "5.14-2"}},
		Packages: []Change{{"glibc.x86_64", "2-1", "2-2"}, {"kernel", "5.14-1", "5.14-1, 5.14-2"}, {"nano", "5-1", ""}, {"tmux", "", "3-1"}},
		Attrs:    []Change{{"addkcmdline", "quiet", ""}, {"exlist", "", "/e"}},
		Lists:    []Text{{"/gone", []string{"-x"}}, {"/p", []string{"-nano", "+tmux"}}},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("got  %+v\nwant %+v", got, want)
	}
	if got.None() || !Diff(a, a).None() || !Diff(&Record{}, &Record{}).None() {
		t.Error("an image differs from itself")
	}
	if a.Attrs["rootimgdir"] != "/a" {
		t.Error("the record itself has changed")
	}
}

func TestDifference(t *testing.T) {
	for _, c := range []struct{ a, b, want string }{
		{"", "", ""}, {"a\n", "a", ""}, {"", "a\n", "+a"}, {"a\nb\n", "b\na\n", "-a +a"}, {"a\nb\nc\n", "a\nx\nc\n", "-b +x"},
		{"a\n\nb\n", "a\nb\n", "-"},
	} {
		if got := strings.Join(difference(c.a, c.b), " "); got != c.want {
			t.Errorf("%q, %q: got %q, want %q", c.a, c.b, got, c.want)
		}
	}
	long := strings.Repeat("a\n", most+1)
	if got := difference(long, "b\n"); len(got) != 2 {
		t.Errorf("got %d lines", len(got))
	}
}
