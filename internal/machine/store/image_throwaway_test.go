//go:build linux && throwaway

package store

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/kanggu12/xcat-tower/internal/core/image"
)

func TestOneNameIsForOneImage(t *testing.T) {
	s := open(t)
	if err := s.Reserve(&image.Record{Name: "r.1", Recipe: "r"}); err != nil {
		t.Fatal(err)
	}
	if err := s.Reserve(&image.Record{Name: "r.1", Recipe: "other"}); !errors.Is(err, fs.ErrExist) {
		t.Errorf("the same name again: %v", err)
	}
	r, err := s.Image("r.1")
	if err != nil || r.Recipe != "r" || r.Fit() {
		t.Errorf("got %+v, %v", r, err)
	}
	if _, err := s.Image("r.2"); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("one that was never made: %v", err)
	}
	for _, name := range []string{"", "../r", "a/b", ".hidden", "-t", "a b"} {
		if err := s.Reserve(&image.Record{Name: name}); err == nil {
			t.Errorf("%q was taken for a name", name)
		}
	}
}

func TestOneProcessWorksAtAnImage(t *testing.T) {
	s := open(t)
	first, err := s.Alone("r.1")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.Alone("r.1"); !errors.Is(err, ErrHeld) {
		t.Errorf("a second one: %v", err)
	}
	other, err := s.Alone("r.2")
	if err != nil {
		t.Errorf("another image: %v", err)
	}
	other.Release()
	first.Release()
	again, err := s.Alone("r.1")
	if err != nil {
		t.Fatalf("after the first one: %v", err)
	}
	again.Release()
	if _, err := s.Alone("../r"); err == nil {
		t.Error("a path was taken for a name")
	}
	if all, err := s.Images(); err != nil || len(all) != 0 { // What locks them is no record.
		t.Errorf("got %v, %v", all, err)
	}
}

// A record is proof that an image may be deleted. A copy of one is not.
func TestARecordIsOnlyAboutItsOwnImage(t *testing.T) {
	s := open(t)
	if err := s.Reserve(&image.Record{Name: "r.1"}); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(s.path("images", "r.1.json"), s.path("images", "precious.json")); err != nil {
		t.Fatal(err)
	}
	if r, err := s.Image("precious"); err == nil {
		t.Errorf("got %+v", r)
	}
	if all, err := s.Images(); err == nil {
		t.Errorf("got %+v", all)
	}
}

func TestWhatSeveralNeedIsOpenedOnce(t *testing.T) {
	s := open(t)
	var did []string
	enter := func() *Around {
		t.Helper()
		a, err := s.Enter(func() error { did = append(did, "open"); return nil }, func() error { did = append(did, "close"); return nil })
		if err != nil {
			t.Fatal(err)
		}
		return a
	}
	said := func(want string) {
		t.Helper()
		if got := strings.Join(did, " "); got != want {
			t.Errorf("got %q, want %q", got, want)
		}
	}
	first, second := enter(), enter()
	said("open")
	for range 2 { // Leaving twice is leaving once.
		if err := first.Leave(); err != nil {
			t.Fatal(err)
		}
	}
	said("open")
	if err := second.Leave(); err != nil {
		t.Fatal(err)
	}
	said("open close")
	third := enter()
	said("open close open")
	third.in.Release() // As when its process is killed.
	fourth := enter()
	said("open close open close open")
	if err := fourth.Leave(); err != nil {
		t.Fatal(err)
	}
	said("open close open close open close")
}

func TestWhatDoesNotOpenIsNotOpen(t *testing.T) {
	s := open(t)
	closed := 0
	refused := errors.New("refused")
	for range 2 { // It can be tried again.
		if _, err := s.Enter(func() error { return refused }, func() error { closed++; return nil }); !errors.Is(err, refused) {
			t.Errorf("got %v", err)
		}
	}
	if _, err := os.Lstat(filepath.Join(s.dir, "around.open")); !errors.Is(err, fs.ErrNotExist) || closed != 2 {
		t.Errorf("%v, closed %d times", err, closed)
	}
}
