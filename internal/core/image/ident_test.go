package image

import (
	"testing"
	"time"
)

func TestTheSameFolder(t *testing.T) {
	const sda1, sdb1 = 0x801, 0x811
	born := time.Date(2026, 12, 24, 1, 2, 3, 4, time.UTC)
	a := Ident{Dev: sda1, Ino: 2, Born: born}
	for _, c := range []struct {
		what string
		b    Ident
		want bool
	}{
		{"itself", a, true},
		{"after a restart", Ident{Dev: sdb1, Ino: 2, Born: born}, true},
		{"another one", Ident{Dev: sda1, Ino: 3, Born: born}, false},
		{"another one that got the number of a deleted one", Ident{Dev: sda1, Ino: 2, Born: born.Add(time.Second)}, false},
		{"by a program that did not look at the time", Ident{Dev: sda1, Ino: 2}, true},
		{"the same, on another disk", Ident{Dev: sdb1, Ino: 2}, false},
		{"nothing is known", Ident{}, false},
	} {
		if a.Same(c.b) != c.want || c.b.Same(a) != c.want {
			t.Errorf("%s: not %v", c.what, c.want)
		}
	}
	// A disk on the network keeps no such time, and its number is that of a mount.
	for b, want := range map[Ident]bool{{Dev: 0x51, Ino: 2}: true, {Dev: 0x51, Ino: 3}: false, {Dev: sda1, Ino: 2}: false} {
		if (Ident{Dev: 0x3a, Ino: 2}).Same(b) != want {
			t.Errorf("%+v is it: not %v", b, want)
		}
	}
	if (Ident{}).Same(Ident{}) {
		t.Error("nothing was taken for a folder")
	}
}

func TestAgain(t *testing.T) {
	began := time.Date(2026, 12, 24, 12, 0, 0, 0, time.UTC)
	packed := began.Add(-time.Hour) // By the clock of the disk, and that is all that counts.
	old, other := Ident{Dev: 1, Ino: 2}, Ident{Dev: 1, Ino: 3}
	for _, c := range []struct {
		what    string
		d       *Deletion
		id      string
		at      time.Time
		rootimg Ident
		want    bool
	}{
		{"nobody deletes it", nil, "u-1", began, other, false},
		{"nothing has begun", &Deletion{ID: "u-1"}, "u-2", began, other, false},
		{"its packed file is gone", &Deletion{ID: "u-1", Began: began}, "", time.Time{}, other, false},
		{"its packed file is still there", &Deletion{ID: "u-1", Began: began, Changed: packed}, "u-1", packed, other, false},
		{"it has another number", &Deletion{ID: "u-1", Began: began, Changed: packed}, "u-2", packed, other, true},
		{"it had none that anybody could read", &Deletion{Began: began, Changed: packed}, "u-1", packed, other, false},
		{"and was packed since", &Deletion{Began: began, Changed: packed}, "u-1", packed.Add(time.Minute), other, true},
		{"it was packed from what was left", &Deletion{ID: "u-1", Began: began, Rootimg: old}, "u-2", began.Add(time.Hour), old, false},
		{"it was packed from another folder", &Deletion{ID: "u-1", Began: began, Rootimg: old}, "u-2", began.Add(time.Hour), other, true},
		{"there is no folder", &Deletion{ID: "u-1", Began: began, Rootimg: old}, "u-2", began.Add(time.Hour), Ident{}, false},
	} {
		if c.d.Again(c.id, c.at, c.rootimg) != c.want {
			t.Errorf("%s: not %v", c.what, c.want)
		}
	}
}
