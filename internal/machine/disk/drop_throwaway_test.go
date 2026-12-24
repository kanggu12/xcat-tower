//go:build linux && throwaway

package disk

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/kanggu12/xcat-tower/internal/core/reason"
	"github.com/kanggu12/xcat-tower/internal/testutil/throwaway"
)

func TestMain(m *testing.M) { throwaway.Main(m) }

// Only an empty folder goes, and only the one that is meant.
func TestDrop(t *testing.T) {
	dir := t.TempDir()
	at := filepath.Join(dir, "i.1")
	id, err := Make(at)
	if err != nil {
		t.Fatal(err)
	}
	write(t, filepath.Join(at, "notes"), "x")
	if left, err := Drop(at, id); err != nil || !slices.Equal(left, []string{"notes"}) {
		t.Errorf("got %v, %v", left, err)
	}
	if err := os.Rename(at, at+".old"); err != nil {
		t.Fatal(err)
	}
	if left, err := Drop(at, id); err != nil || left != nil { // It is gone already.
		t.Errorf("got %v, %v", left, err)
	}
	if _, err := Make(at); err != nil {
		t.Fatal(err)
	}
	var r *reason.Reason
	if _, err := Drop(at, id); !errors.As(err, &r) || r.Code != reason.Replaced {
		t.Errorf("got %v", err)
	}
	now, err := Know(at)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(at, filepath.Join(dir, "link")); err != nil {
		t.Fatal(err)
	}
	if _, err := Drop(filepath.Join(dir, "link"), now); err == nil {
		t.Error("a link was taken for the folder")
	}
	if left, err := Drop(at, now); err != nil || left != nil {
		t.Errorf("got %v, %v", left, err)
	}
	if there, err := There(at); there || err != nil {
		t.Errorf("got %v, %v", there, err)
	}
}
