package image

import (
	"testing"
	"time"
)

func TestTheSameFolder(t *testing.T) {
	born := time.Date(2026, 12, 24, 1, 2, 3, 4, time.UTC)
	a := Ident{Dev: 1, Ino: 2, Born: born}
	for _, c := range []struct {
		what string
		b    Ident
		want bool
	}{
		{"itself", a, true},
		{"after a restart", Ident{Dev: 9, Ino: 2, Born: born}, true},
		{"another one", Ident{Dev: 1, Ino: 3, Born: born}, false},
		{"another one that got the number of a deleted one", Ident{Dev: 1, Ino: 2, Born: born.Add(time.Second)}, false},
		{"by a program that did not look at the time", Ident{Dev: 1, Ino: 2}, true},
		{"the same, on another disk", Ident{Dev: 9, Ino: 2}, false},
		{"nothing is known", Ident{}, false},
	} {
		if a.Same(c.b) != c.want || c.b.Same(a) != c.want {
			t.Errorf("%s: not %v", c.what, c.want)
		}
	}
	if (Ident{}).Same(Ident{}) {
		t.Error("nothing was taken for a folder")
	}
}
