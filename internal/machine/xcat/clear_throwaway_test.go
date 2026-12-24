//go:build linux && throwaway

package xcat

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/kanggu12/xcat-tower/internal/core/reason"
)

// under lists all files of a folder, by their names from there on.
func under(t *testing.T, dir string) []string {
	t.Helper()
	var all []string
	err := filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		if err == nil && !d.IsDir() {
			all = append(all, strings.TrimPrefix(path, dir+"/"))
		}
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return all
}

func TestUnload(t *testing.T) {
	x, _, c, on := carrier(t, "sn1")
	if err := x.Carry(t.Context(), "sn1", c); err != nil {
		t.Fatal(err)
	}
	other := c
	other.Name, other.RootImgDir = "other", filepath.Join(filepath.Dir(c.RootImgDir), "other")
	for _, name := range []string{"kernel", "initrd-stateless.gz", "rootimg.cpio.gz"} {
		write(t, filepath.Join(other.RootImgDir, name), "other")
	}
	other.Packed = Packed{File: filepath.Join(other.RootImgDir, "rootimg.cpio.gz")}
	if err := x.Carry(t.Context(), "sn1", other); err != nil {
		t.Fatal(err)
	}
	before := under(t, on("sn1", "/"))

	// The name goes to a shell of xCAT elsewhere, so there is no blank in one that can go.
	if left, err := x.Unload(t.Context(), "sn1", c.Name, c.RootImgDir, c.TFTP); err == nil {
		t.Errorf("a name with a blank: %v", left)
	}
	for _, dir := range []string{"/", "install", "/install/", "/install/../etc"} {
		if _, err := x.Unload(t.Context(), "sn1", "other", dir, c.TFTP); err == nil {
			t.Errorf("deleted in %s", dir)
		}
		if _, err := x.Unload(t.Context(), "sn1", "other", other.RootImgDir, []string{dir}); err == nil {
			t.Errorf("deleted below %s", dir)
		}
	}
	if _, err := x.Unload(t.Context(), "sn1", "other", "", []string{""}); err == nil {
		t.Error("deleted below the folder that a login starts in")
	}
	for _, name := range []string{"", ".", "..", "a/b", "../x"} {
		if _, err := x.Unload(t.Context(), "sn1", name, other.RootImgDir, c.TFTP); err == nil {
			t.Errorf("deleted %q", name)
		}
	}
	if after := under(t, on("sn1", "/")); !slices.Equal(after, before) {
		t.Fatalf("there was\n%v, and is\n%v", before, after)
	}

	// Somebody has something else in the folder: that stays, and is told.
	write(t, on("sn1", filepath.Join(other.RootImgDir, "rootimg/etc/hostname")), "x")
	write(t, on("sn1", filepath.Join(other.RootImgDir, ".note")), "x")
	left, err := x.Unload(t.Context(), "sn1", "other", other.RootImgDir, c.TFTP)
	if want := []string{filepath.Join(other.RootImgDir, "rootimg"), filepath.Join(other.RootImgDir, ".note")}; err != nil || !slices.Equal(left, want) {
		t.Errorf("got %v, %v", left, err)
	}
	want := slices.DeleteFunc(slices.Clone(before), func(f string) bool { return strings.Contains(f, "/other/") })
	got := slices.DeleteFunc(under(t, on("sn1", "/")), func(f string) bool {
		return strings.HasSuffix(f, "other/rootimg/etc/hostname") || strings.HasSuffix(f, "other/.note")
	})
	if !slices.Equal(got, want) {
		t.Errorf("there is\n%v, want\n%v", got, want)
	}
	if _, err := os.Stat(on("sn1", filepath.Join(c.TFTP[0], "xcat/osimage/other"))); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("the folder with its kernel: %v", err)
	}

	// The folder of the image is that of this machine, and is left alone.
	if err := x.Carry(t.Context(), "sn1", other); err != nil {
		t.Fatal(err)
	}
	if left, err = x.Unload(t.Context(), "sn1", "other", "", c.TFTP); err != nil || len(left) > 0 {
		t.Errorf("got %v, %v", left, err)
	}
	if _, err := os.Stat(on("sn1", filepath.Join(other.RootImgDir, "kernel"))); err != nil {
		t.Error(err)
	}
	// Nothing is there any more, and that is no fault.
	if left, err = x.Unload(t.Context(), "sn1", "other", "", c.TFTP); err != nil || len(left) > 0 {
		t.Errorf("got %v, %v", left, err)
	}
	// It is a link to the folder of another image.
	link := on("sn1", filepath.Join(filepath.Dir(c.RootImgDir), "link"))
	if err := os.Symlink(on("sn1", other.RootImgDir), link); err != nil {
		t.Fatal(err)
	}
	if left, err = x.Unload(t.Context(), "sn1", "link", filepath.Join(filepath.Dir(c.RootImgDir), "link"), nil); err != nil || len(left) != 1 || !strings.HasSuffix(left[0], "/link") {
		t.Errorf("got %v, %v", left, err)
	}
	if _, err := os.Stat(on("sn1", filepath.Join(other.RootImgDir, "kernel"))); err != nil {
		t.Error(err)
	}
	if _, err := x.Unload(t.Context(), "sn9", "other", other.RootImgDir, c.TFTP); err == nil || !strings.Contains(err.Error(), "No route to host") {
		t.Errorf("got %v", err)
	}
}

func TestBootsOf(t *testing.T) {
	x, f, _, on := carrier(t, "sn1")
	tftp, own := filepath.Join(f.root, "tftpboot"), filepath.Join(f.root, "own")
	for path, text := range map[string]string{
		tftp + "/xcat/xnba/nodes/cn1": "#!gpxe\nimgfetch xcat/osimage/r.1/kernel\n", tftp + "/xcat/xnba/nodes/cn9": "no end of line", tftp + "/xcat/xnba/nets/10.1.0.0_16": "net",
		tftp + "/0A000001": "by address", tftp + "/yaboot.conf-52-54": "", tftp + "/pxelinux.0": "a loader", tftp + "/xcat/osimage/r.1/kernel": "k",
		tftp + "/boot/grub2/grub2.x86_64": strings.Repeat("\x00code", 20_000), own + "/petitboot/cn2": "own",
	} {
		write(t, on("sn1", path), text)
	}
	got, err := x.BootsOf(t.Context(), "sn1", []string{tftp, own}, map[string]bool{"cn1": true, "cn2": true})
	if err != nil {
		t.Fatal(err)
	}
	all := map[string]string{}
	for _, b := range got {
		text := strings.TrimSpace(b.Text)
		if b.Stale {
			text += " (stale)"
		}
		all[strings.ReplaceAll(b.Path, f.root, "")] = text
	}
	want := map[string]string{
		"sn1:/tftpboot/xcat/xnba/nodes/cn1": "#!gpxe\nimgfetch xcat/osimage/r.1/kernel", "sn1:/tftpboot/xcat/xnba/nodes/cn9": "no end of line (stale)", "sn1:/tftpboot/xcat/xnba/nets/10.1.0.0_16": "net",
		"sn1:/tftpboot/0A000001": "by address", "sn1:/tftpboot/yaboot.conf-52-54": "", "sn1:/own/petitboot/cn2": "own",
	}
	if len(all) != len(want) {
		t.Errorf("got %d: %v", len(all), all)
	}
	for path, text := range want {
		if is, ok := all[path]; !ok || is != text {
			t.Errorf("%s: %q, want %q", path, is, text)
		}
	}
	// Boot files that nobody has heard of may name any image, too.
	f.cut = true
	if _, err := x.BootsOf(t.Context(), "sn1", []string{tftp, own}, nil); err == nil || err.Error() != reason.CutShort {
		t.Errorf("got %v", err)
	}
	f.cut = false
	// Something of that size may name any image.
	write(t, on("sn1", tftp+"/etc/large"), strings.Repeat("x", 70_000))
	if _, err := x.BootsOf(t.Context(), "sn1", []string{tftp}, nil); err == nil || !strings.HasPrefix(err.Error(), "boot-unread: sn1:") {
		t.Errorf("got %v", err)
	}
	var why *reason.Reason
	if _, err := x.BootsOf(t.Context(), "sn9", []string{tftp}, nil); !errors.As(err, &why) || why.Code != reason.SSH {
		t.Errorf("got %v", err)
	}
}
