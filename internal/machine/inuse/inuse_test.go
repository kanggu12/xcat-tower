//go:build linux

package inuse

import (
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
)

// a line of a mountinfo file: what of which disk is where.
func line(id, parent int, disk, root, at string, more ...string) string {
	kind, options := "ext4", "rw"
	if len(more) > 0 {
		kind, options = more[0], more[1]
	}
	return strconv.Itoa(id) + " " + strconv.Itoa(parent) + " " + disk + " " + root + " " + at + " rw,relatime shared:1 - " + kind + " dev " + options + "\n"
}

// fake has a /proc with the processes that a test puts there.
type fake struct {
	t   *testing.T
	dir string
}

func newFake(t *testing.T, own string) *fake {
	t.Helper()
	f := &fake{t, t.TempDir()}
	before := proc
	proc = f.dir
	t.Cleanup(func() { proc = before })
	f.put("self", own, "mnt:[1]", nil)
	return f
}

func (f *fake) put(pid, mounts, space string, links map[string]string) {
	f.t.Helper()
	at := filepath.Join(f.dir, pid)
	err := errors.Join(os.MkdirAll(filepath.Join(at, "ns"), 0o755), os.MkdirAll(filepath.Join(at, "fd"), 0o755),
		os.WriteFile(filepath.Join(at, "mountinfo"), []byte(mounts), 0o644), os.Symlink(space, filepath.Join(at, "ns", "mnt")),
		os.WriteFile(filepath.Join(at, "stat"), []byte(pid+" (vi m) S 1 1"), 0o644))
	for name, to := range links {
		err = errors.Join(err, os.Symlink(to, filepath.Join(at, name)))
	}
	if err != nil {
		f.t.Fatal(err)
	}
}

func TestBy(t *testing.T) {
	disk := t.TempDir() // It is on "8:1" in all of this.
	image := filepath.Join(disk, "install", "netboot", "compute")
	if err := errors.Join(os.MkdirAll(filepath.Join(image, "rootimg", "etc"), 0o755), os.MkdirAll(image+"2", 0o755),
		os.Symlink(filepath.Join(disk, "install"), filepath.Join(disk, "link"))); err != nil {
		t.Fatal(err)
	}
	top := line(1, 0, "8:1", "/", "/")
	root := filepath.Join(image, "rootimg")
	for _, c := range []struct {
		what string
		own  string            // More that this machine has mounted.
		in   string            // What a process has, or "" for the same as this machine.
		has  map[string]string // The links of that process.
		want string
	}{
		{"it is somewhere else", "", "", map[string]string{"cwd": "/", "root": "/", "exe": "/usr/bin/vim", "fd/3": "socket:[4]"}, ""},
		{"it works there", "", "", map[string]string{"cwd": root}, "vi m (7)"},
		{"it works in the folder itself", "", "", map[string]string{"cwd": image}, "vi m (7)"},
		{"it works in one with a longer name", "", "", map[string]string{"cwd": image + "2"}, ""},
		{"it works above", "", "", map[string]string{"cwd": filepath.Dir(image)}, ""},
		{"a chroot", "", "", map[string]string{"cwd": "/", "root": root}, "vi m (7)"},
		{"it runs a program of the image", "", "", map[string]string{"exe": root + "/usr/bin/bash"}, "vi m (7)"},
		{"it has a file open", "", "", map[string]string{"cwd": "/", "fd/3": root + "/etc/motd"}, "vi m (7)"},
		{"the file has been deleted", "", "", map[string]string{"cwd": "/", "fd/3": root + "/etc/motd (deleted)"}, "vi m (7)"},
		{"another disk with the same names", "", line(1, 0, "8:2", "/", "/"), map[string]string{"cwd": root}, ""},
		// What is / in a container says nothing by its name.
		{"a container with the image for its root", "", line(9, 0, "8:1", root, "/") + line(10, 9, "0:5", "/", "/proc", "proc", "rw"), map[string]string{"cwd": "/", "root": "/"}, "vi m (7)"},
		{"a container with /install under another name", "", line(9, 0, "0:9", "/", "/", "overlay", "rw") + line(10, 9, "8:1", disk+"/install", "/data"),
			map[string]string{"cwd": "/", "fd/3": "/data/netboot/compute/rootimg/x"}, "vi m (7)"},
		{"a container that only has /install", "", line(9, 0, "0:9", "/", "/", "overlay", "rw") + line(10, 9, "8:1", disk+"/install", "/data"), map[string]string{"cwd": "/"}, ""},
		{"a container on top of the image", "", line(9, 0, "0:9", "/", "/", "overlay", "rw,lowerdir=/none:"+root+",upperdir=/none2"), nil, "vi m (7)"},
		// What is mounted without any process.
		{"the image is mounted elsewhere, too", line(2, 1, "8:1", root, "/mnt/edit"), "", nil, "what is mounted at /mnt/edit"},
		{"a part of it is", line(2, 1, "8:1", root+"/etc", "/mnt/edit"), "", nil, "what is mounted at /mnt/edit"},
		{"/install is", line(2, 1, "8:1", disk+"/install", "/mnt/all"), "", nil, ""},
		{"something is mounted in it", line(2, 1, "0:5", "/", root+"/proc", "proc", "rw"), "", nil, "what is mounted at " + root + "/proc"},
		{"something is mounted on it", line(2, 1, "8:9", "/", image, "ext4", "rw"), "", nil, "what is mounted at " + image},
		{"something is mounted beside its root", line(2, 1, "0:5", "/", image+"/rootimg-old", "tmpfs", "rw"), "", nil, "what is mounted at " + image + "/rootimg-old"},
		{"only a container has something mounted in it", "", top + line(2, 1, "0:5", "/", root+"/proc", "proc", "rw"), nil, "vi m (7)"},
	} {
		t.Run(c.what, func(t *testing.T) {
			f := newFake(t, top+c.own)
			mounts, space := top+c.own, "mnt:[1]"
			if c.in != "" {
				mounts, space = c.in, "mnt:[2]"
			}
			f.put("7", mounts, space, c.has)
			for _, folder := range []string{image, filepath.Join(disk, "link", "netboot", "compute")} { // Also over a link.
				got, err := By(t.Context(), folder, filepath.Join(disk, "none"))
				if err != nil || strings.Join(got, ", ") != c.want {
					t.Errorf("%s: got %q, %v", folder, got, err)
				}
			}
		})
	}
}

func TestWhatCannotBeReadIsAnError(t *testing.T) {
	dir := t.TempDir()
	top := line(1, 0, "8:1", "/", "/")
	for _, c := range []struct {
		what string
		do   func(at string) error
		bad  bool
	}{
		{"nothing is wrong", func(string) error { return nil }, false},
		{"its mounts", func(at string) error { return os.Remove(filepath.Join(at, "mountinfo")) }, true},
		{"its files", func(at string) error { return os.Remove(filepath.Join(at, "fd")) }, true},
		{"its folder", func(at string) error { return os.WriteFile(filepath.Join(at, "cwd"), nil, 0o644) }, true},
		{"its mounts are not understood", func(at string) error { return os.WriteFile(filepath.Join(at, "mountinfo"), []byte("what"), 0o644) }, true},
		// What the system says of a process that has ended, and that nobody has waited for.
		{"it has ended", func(at string) error {
			return errors.Join(os.Remove(filepath.Join(at, "mountinfo")), os.WriteFile(filepath.Join(at, "stat"), []byte("7 (x) Z 1"), 0o644))
		}, false},
		{"it is gone", func(at string) error { return os.RemoveAll(at) }, false},
	} {
		f := newFake(t, top)
		f.put("7", top, "mnt:[2]", nil)
		if err := c.do(filepath.Join(f.dir, "7")); err != nil {
			t.Fatal(err)
		}
		if got, err := By(t.Context(), dir); (err != nil) != c.bad || len(got) > 0 {
			t.Errorf("%s: got %q, %v", c.what, got, err)
		}
	}
}

// It is xCAT's daemon that deletes. Where it finds another folder by the same name,
// nothing that was looked at here is worth anything.
func TestTheDaemonSeesTheSameFolder(t *testing.T) {
	dir := t.TempDir()
	top := line(1, 0, "8:1", "/", "/")
	for mounts, bad := range map[string]bool{top: false, top + line(2, 1, "0:7", "/", "/tmp", "tmpfs", "rw") + line(3, 1, "0:8", "/", filepath.Dir(dir), "tmpfs", "rw"): true} {
		f := newFake(t, top)
		f.put("7", mounts, "mnt:[2]", nil)
		if err := os.WriteFile(filepath.Join(f.dir, "7", "stat"), []byte("7 (xcatd: SSL list) S 1"), 0o644); err != nil {
			t.Fatal(err)
		}
		if _, err := By(t.Context(), dir); (err != nil) != bad {
			t.Errorf("got %v", err)
		}
	}
}

// The same, with this machine's own processes.
func TestThisMachine(t *testing.T) {
	if os.Geteuid() != 0 {
		t.Skip("only root may look at all processes")
	}
	dir := t.TempDir()
	if got, err := By(t.Context(), dir); err != nil || len(got) > 0 {
		t.Fatalf("got %q, %v", got, err)
	}
	c := exec.Command("cat") // It waits for its input, and ends with it.
	c.Dir = dir
	in, err := c.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	c.Stdout = io.Discard
	if err := c.Start(); err != nil {
		t.Fatal(err)
	}
	got, err := By(t.Context(), dir)
	if want := []string{"cat (" + strconv.Itoa(c.Process.Pid) + ")"}; err != nil || !slices.Equal(got, want) {
		t.Errorf("got %q, %v", got, err)
	}
	if err := errors.Join(in.Close(), c.Wait()); err != nil {
		t.Error(err)
	}
	if got, err := By(t.Context(), dir); err != nil || len(got) > 0 {
		t.Errorf("after it: got %q, %v", got, err)
	}
}
