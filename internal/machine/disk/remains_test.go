//go:build linux

package disk

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/kanggu12/xcat-tower/internal/core/reason"
)

const stage = ".packimage-mn1+"

func TestLook(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "i.1")
	for _, name := range []string{"kernel", "initrd-stateless.gz", "initrd-stateless.gz.rootimgcheck", "rootimg.cpio.gz", "rootimg.cpio.gz.sha256", "rootimg.cpio.gz.bak", "rootimg-statelite.gz.metainfo",
		"rootimg/bin/sh", "rootimg/etc/passwd", "rootimg-old/x", "notes", stage + "abcdefgh/x", ".rootimg-previous-abcdefgh/x"} {
		write(t, filepath.Join(dir, name), "x")
	}
	write(t, dir+".other/initrd", "x")
	if err := os.Symlink("../i.1.other/initrd", filepath.Join(dir, "initrd-statelite.gz")); err != nil {
		t.Fatal(err)
	}
	f, err := Look(dir, stage)
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"initrd-stateless.gz", "initrd-stateless.gz.rootimgcheck", "initrd-statelite.gz", "kernel", "rootimg-statelite.gz.metainfo", "rootimg.cpio.gz", "rootimg.cpio.gz.bak", "rootimg.cpio.gz.sha256"}; !slices.Equal(f.Loads, want) {
		t.Errorf("rmimage would delete %v", f.Loads)
	}
	if want := []string{"notes", "rootimg-old"}; !slices.Equal(f.Others, want) || !f.Root || f.In != 2 || f.Ident.Ino == 0 || f.Rootimg.Ino == 0 || f.Rootimg.Same(f.Ident) {
		t.Errorf("got %+v", f)
	}
	if want := []string{stage + "abcdefgh", ".rootimg-previous-abcdefgh"}; !slices.Equal(f.Temps, want) {
		t.Errorf("a packimage has left %v", f.Temps)
	}
	time.Sleep(20 * time.Millisecond)
	if err := os.Rename(filepath.Join(dir, "kernel"), filepath.Join(dir, "rootimg.gz")); err != nil { // A new name counts, too.
		t.Fatal(err)
	}
	if g, err := Look(dir, stage); err != nil || !g.Changed.After(f.Changed) || g.Changed.After(time.Now()) {
		t.Errorf("changed at %v, after %v, %v", g.Changed, f.Changed, err)
	}
	link := dir + ".link"
	if err := os.Symlink(dir, link); err != nil {
		t.Fatal(err)
	}
	var why *reason.Reason
	if _, err := Look(link, stage); !errors.As(err, &why) || why.Code != reason.NoRealFolder {
		t.Errorf("of a link to it: %v", err)
	}
	if err := Settle(dir, filepath.Join(dir, "none")); err != nil {
		t.Error(err)
	}
	if _, err := Look(filepath.Join(dir, "none"), stage); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("got %v", err)
	}
}

func TestLookAtWhatRmimageGoesWrongWith(t *testing.T) {
	for what, do := range map[string]func(dir string) error{
		reason.OddFile + ": rootimg is a link": func(dir string) error { return os.Symlink("/", filepath.Join(dir, "rootimg")) },
		reason.OddFile + ": rootimg is a file": func(dir string) error { return os.WriteFile(filepath.Join(dir, "rootimg"), nil, 0o644) },
		reason.OddFile + ": a link to nothing": func(dir string) error { return os.Symlink("nothing", filepath.Join(dir, "rootimg.gz")) },
		reason.OddFile + ": a link to another one of them": func(dir string) error {
			return errors.Join(os.WriteFile(filepath.Join(dir, "kernel"), nil, 0o644), os.Symlink("kernel", filepath.Join(dir, "rootimg.gz")))
		},
		reason.OddFile + ": a folder for a file":  func(dir string) error { return os.Mkdir(filepath.Join(dir, "kernel"), 0o755) },
		reason.PackedElsewhere + ": another host": func(dir string) error { return os.Mkdir(filepath.Join(dir, ".packimage-mn2+abcdefgh"), 0o755) },
		reason.PackedElsewhere + ": like it":      func(dir string) error { return os.Mkdir(filepath.Join(dir, ".packimage-mn10+abcdefg"), 0o755) },
	} {
		dir := t.TempDir()
		if err := do(dir); err != nil {
			t.Fatal(err)
		}
		_, err := Look(dir, stage)
		var r *reason.Reason
		if !errors.As(err, &r) || r.Code != what[:len(r.Code)] {
			t.Errorf("%s: got %v", what, err)
		}
	}
}

// What an older rmimage leaves is not half an image.
func TestLeft(t *testing.T) {
	dir := t.TempDir()
	loads := []string{"kernel", "rootimg.gz", "rootimg-statelite.gz", "initrd-stateless.gz.rootimgcheck"}
	for _, name := range loads {
		write(t, filepath.Join(dir, name), "x")
	}
	if left, err := Left(dir, loads); err != nil || !slices.Equal(left, []string{"kernel", "rootimg.gz"}) {
		t.Errorf("got %v, %v", left, err)
	}
	if left, err := Left(dir, loads[2:]); err != nil || len(left) != 0 {
		t.Errorf("got %v, %v", left, err)
	}
	// Under a file there can be nothing, and that is no answer to whether it is gone.
	if there, err := There(filepath.Join(dir, "kernel", "x")); err == nil {
		t.Errorf("got %v", there)
	}
}

func TestPlaces(t *testing.T) {
	dir := t.TempDir()
	write(t, filepath.Join(dir, "install/netboot/a/rootimg.gz"), "x")
	write(t, filepath.Join(dir, "install/netboot/a.b/rootimg.gz"), "x")
	for _, l := range [][2]string{{"netboot", "install/link"}, {"../a/rootimg.gz", "install/netboot/a.b/linked"}, {"loop", "install/loop"}} {
		if err := os.Symlink(l[0], filepath.Join(dir, l[1])); err != nil {
			t.Fatal(err)
		}
	}
	p := &Places{Install: filepath.Join(dir, "install")}
	a := filepath.Join(dir, "install/netboot/a")
	for path, want := range map[string]bool{
		a: true, a + "/rootimg.gz": true, "netboot/a": true, "link/a/rootimg.gz": true, "netboot/a.b/linked": true,
		"netboot/a.b": false, "netboot": false, "netboot/a.b/rootimg.gz": false, "netboot/none": false, a + "/none": false,
	} {
		if got, err := p.In(path, a); got != want || err != nil {
			t.Errorf("%s: got %v, %v", path, got, err)
		}
	}
	for _, path := range []string{"loop", "netboot/a/rootimg.gz/x"} {
		if got, err := p.In(path, a); err == nil {
			t.Errorf("%s: got %v", path, got)
		}
	}
	if got, err := p.In(a, filepath.Join(dir, "none")); got || err != nil { // Nothing is in what is not there.
		t.Errorf("got %v, %v", got, err)
	}
}
