//go:build linux && throwaway

package store

import (
	"errors"
	"os"
	"testing"
	"time"

	"github.com/kanggu12/xcat-tower/internal/core/image"
)

var once = time.Date(2026, 12, 24, 12, 0, 0, 0, time.UTC)

func TestADeletionIsKept(t *testing.T) {
	s := open(t)
	if d, err := s.Deletion("a"); d != nil || err != nil {
		t.Errorf("got %+v, %v", d, err)
	}
	d := &image.Deletion{Name: "a", Folder: "/install/a", Ident: image.Ident{Dev: 1, Ino: 2, Born: once}, ID: "u", Files: []string{"kernel"}, In: 3, Task: "t1", By: "me", At: once, Began: once}
	if err := s.SaveDeletion(d); err != nil {
		t.Fatal(err)
	}
	got, err := s.Deletion("a")
	if err != nil || !got.Same(d.Ident) || got.ID != "u" || got.In != 3 || !got.Began.Equal(once) || !got.Half() {
		t.Errorf("got %+v, %v", got, err)
	}
	if all, err := s.Deletions(); err != nil || len(all) != 1 || all["a"] == nil {
		t.Errorf("got %v, %v", all, err)
	}
	if err := s.DropDeletion("a"); err != nil {
		t.Fatal(err)
	}
	if d, err := s.Deletion("a"); d != nil || err != nil {
		t.Errorf("got %+v, %v", d, err)
	}
	if err := s.DropDeletion("a"); err != nil { // It is gone, which is what was wanted.
		t.Error(err)
	}
	for _, name := range []string{"", "../a", ".a", "a b", "a/b"} {
		if err := s.SaveDeletion(&image.Deletion{Name: name}); err == nil {
			t.Errorf("%q was taken for a name", name)
		}
	}
}

func TestADeletionThatCannotBeRead(t *testing.T) {
	s := open(t)
	for _, text := range []string{"", "{", `{"format": 99, "name": "a"}`, `{"format": 1, "name": "b"}`} {
		if err := os.WriteFile(s.path("deletions", "a.json"), []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
		if d, err := s.Deletion("a"); err == nil {
			t.Errorf("%q: got %+v", text, d)
		}
		if all, err := s.Deletions(); err == nil {
			t.Errorf("%q: got %v", text, all)
		}
		if goes, err := s.Deleting("a"); err == nil {
			t.Errorf("%q: got %v", text, goes)
		}
	}
}

// Whoever only looks has a share of the lock for a moment, and that is no other deletion.
func TestSomebodyOnlyLooks(t *testing.T) {
	s := open(t)
	l, err := s.hold("prune.lock", false)
	if err != nil {
		t.Fatal(err)
	}
	go func() {
		time.Sleep(50 * time.Millisecond)
		l.Release()
	}()
	mine, err := s.Sole()
	if err != nil {
		t.Fatal(err)
	}
	mine.Release()
}

// An image that nothing was done to can be used again once nobody deletes any more.
func TestDeleting(t *testing.T) {
	s := open(t)
	for _, c := range []struct {
		d        *image.Deletion
		at, want bool // Whether a process deletes images now.
	}{
		{nil, true, false},
		{&image.Deletion{}, true, true},
		{&image.Deletion{}, false, false},
		{&image.Deletion{Began: once}, false, true},
		{&image.Deletion{Began: once, Gone: once}, true, false},
	} {
		if c.d != nil {
			c.d.Name = "a"
			if err := s.SaveDeletion(c.d); err != nil {
				t.Fatal(err)
			}
		}
		if c.at {
			l, err := s.Sole()
			if err != nil {
				t.Fatal(err)
			}
			if _, err := s.Sole(); !errors.Is(err, ErrHeld) {
				t.Errorf("two delete at the same time: %v", err)
			}
			defer l.Release()
			if at, err := s.Pruning(); !at || err != nil {
				t.Errorf("got %v, %v", at, err)
			}
			if got, err := s.Deleting("a"); got != c.want || err != nil {
				t.Errorf("%+v: got %v, %v", c.d, got, err)
			}
			l.Release()
			continue
		}
		if got, err := s.Deleting("a"); got != c.want || err != nil {
			t.Errorf("%+v: got %v, %v", c.d, got, err)
		}
	}
}
