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
	"time"
)

// a line of a mountinfo file: what of which disk is where.
func line(id, parent int, disk, root, at string, more ...string) string {
	kind, options, source := "ext4", "rw", "dev"
	if len(more) > 0 {
		kind, options = more[0], more[1]
	}
	if len(more) > 2 {
		source = more[2]
	}
	return strconv.Itoa(id) + " " + strconv.Itoa(parent) + " " + disk + " " + root + " " + at + " rw,relatime shared:1 - " + kind + " " + source + " " + options + "\n"
}

// fake has a /proc with the processes that a test puts there.
type fake struct {
	t     *testing.T
	dir   string
	names map[string]string // Those that a process has for what a link leads to, where they are others.
}

func newFake(t *testing.T, own string) *fake {
	t.Helper()
	f := &fake{t, t.TempDir(), map[string]string{}}
	before, disks := proc, blocks
	proc, blocks = f.dir, filepath.Join(f.dir, "block")
	readlink = func(link string) (string, error) {
		if name, ok := f.names[link]; ok {
			return name, nil
		}
		return os.Readlink(link)
	}
	t.Cleanup(func() { proc, blocks, readlink = before, disks, os.Readlink })
	f.put("self", own, "mnt:[1]", nil)
	return f
}

func (f *fake) put(pid, mounts, space string, links map[string]string) {
	f.t.Helper()
	at := filepath.Join(f.dir, pid)
	err := errors.Join(os.MkdirAll(filepath.Join(at, "ns"), 0o755), os.MkdirAll(filepath.Join(at, "fd"), 0o755),
		os.WriteFile(filepath.Join(at, "mountinfo"), []byte(mounts), 0o644), os.Symlink(space, filepath.Join(at, "ns", "mnt")),
		os.WriteFile(filepath.Join(at, "stat"), []byte(pid+" (vi m) S 1 1"), 0o644))
	if _, ok := links["root"]; !ok { // Every process has one.
		err = errors.Join(err, os.Symlink("/", filepath.Join(at, "root")))
	}
	for name, to := range links {
		if as, real, ok := strings.Cut(to, " => "); ok {
			f.names[filepath.Join(at, name)], to = as, real
		}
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

// On an NFS, what is mounted of it always looks like all of it. These lines are as a real
// system has them.
func TestAnNFS(t *testing.T) {
	disk := t.TempDir()
	image := filepath.Join(disk, "netboot", "compute")
	if err := os.MkdirAll(filepath.Join(image, "rootimg"), 0o755); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct{ what, in, cwd, want string }{
		{"the image under another name", line(3, 1, "0:47", "/", "/img", "nfs4", "rw,vers=4.2", "mn1:/install/netboot/compute"), "/", "vi m (7)"},
		{"a part of it", line(3, 1, "0:47", "/", "/img", "nfs", "rw,vers=3", "mn1:/install/netboot/compute/rootimg"), "/", "vi m (7)"},
		{"by another mount of the same", line(3, 1, "0:99", "/", "/img", "nfs", "rw,vers=3", "mn1:/install/netboot/compute"), "/", "vi m (7)"},
		{"all of it", line(3, 1, "0:47", "/", "/all", "nfs4", "rw,vers=4.2", "mn1:/install"), "/", ""},
		{"all of it, and it works there", line(3, 1, "0:47", "/", "/all", "nfs4", "rw,vers=4.2", "mn1:/install"), "/all/netboot/compute/rootimg", "vi m (7)"},
		{"another folder", line(3, 1, "0:47", "/", "/img", "nfs4", "rw,vers=4.2", "mn1:/install/netboot/compute2"), "/img", ""},
		{"by another name of the server", line(3, 1, "0:99", "/", "/img", "nfs4", "rw,vers=4.2,clientaddr=10.0.0.9,addr=10.0.0.1", "nas:/install/netboot/compute"), "/", "vi m (7)"},
		{"that of another server", line(3, 1, "0:48", "/", "/img", "nfs4", "rw,vers=4.2", "mn2:/install/netboot/compute"), "/img", ""},
	} {
		address := ""
		if strings.Contains(c.in, "addr=") {
			address = ",clientaddr=10.0.0.1,addr=10.0.0.1"
		}
		f := newFake(t, line(1, 0, "8:1", "/", "/")+line(2, 1, "0:47", "/", disk, "nfs4", "rw,vers=4.2"+address, "mn1:/install"))
		f.put("7", line(1, 0, "0:9", "/", "/", "overlay", "rw")+c.in, "mnt:[2]", map[string]string{"cwd": c.cwd, "root": "/"})
		if got, err := By(t.Context(), image); err != nil || strings.Join(got, ", ") != c.want {
			t.Errorf("%s: got %q, %v", c.what, got, err)
		}
	}
}

// A process whose / is another folder does not see what is mounted around that. The others
// in its space do.
func TestAChrootInAnotherSpace(t *testing.T) {
	disk := t.TempDir()
	image := filepath.Join(disk, "compute")
	root := filepath.Join(image, "rootimg")
	other := filepath.Join(disk, "other")
	if err := errors.Join(os.MkdirAll(filepath.Join(root, "etc"), 0o755), os.Mkdir(other, 0o755), os.WriteFile(filepath.Join(other, "f"), nil, 0o644)); err != nil {
		t.Fatal(err)
	}
	inside := line(1, 0, "0:9", "/", "/", "overlay", "rw") + line(2, 1, "8:1", image, "/img")
	for _, c := range []struct {
		what string
		put  func(f *fake)
		want string
	}{
		{"alone in a copy of this machine's", func(f *fake) {
			f.put("7", "", "mnt:[2]", map[string]string{"cwd": root, "root": root})
		}, "vi m (7)"},
		{"with something mounted in it", func(f *fake) {
			f.put("7", line(5, 1, "0:5", "/", "/proc", "proc", "rw"), "mnt:[2]", map[string]string{"cwd": root + "/proc", "root": root})
		}, "vi m (7)"},
		{"and in a folder that is mounted there", func(f *fake) { // Its own name is /data, and it is not in the image.
			f.put("7", line(5, 1, "8:1", image, "/data"), "mnt:[2]", map[string]string{"cwd": "/jail/data/rootimg", "root": "/jail"})
		}, "vi m (7)"},
		{"it is read before one that sees all", func(f *fake) {
			f.put("7", "", "mnt:[2]", map[string]string{"cwd": "/jail", "root": "/jail"})
			f.put("8", inside, "mnt:[2]", map[string]string{"cwd": "/", "root": "/"})
		}, "vi m (7)"}, // Whoever is first has the mounts of the space.
		{"it has something mounted in it, and is read before one that sees all", func(f *fake) {
			f.put("7", line(5, 1, "0:5", "/", "/proc", "proc", "rw"), "mnt:[2]", map[string]string{"cwd": "/jail", "root": "/jail"})
			f.put("8", inside, "mnt:[2]", map[string]string{"cwd": "/", "root": "/"})
		}, "vi m (7)"},
		{"it works there by the names of its space", func(f *fake) {
			f.put("7", "", "mnt:[2]", map[string]string{"cwd": "/img/rootimg", "root": "/img/rootimg"})
			f.put("8", inside, "mnt:[2]", map[string]string{"cwd": "/", "root": "/"})
		}, "vi m (7)"},
		{"in what is mounted there from above the image", func(f *fake) { // Only its own / makes that a name.
			f.put("7", line(5, 1, "8:1", disk, "/data"), "mnt:[2]", map[string]string{"cwd": "/jail/data/compute/rootimg", "root": "/jail"})
		}, "vi m (7)"},
		{"it has nothing to do with it", func(f *fake) {
			f.put("7", "", "mnt:[2]", map[string]string{"cwd": "/jail", "root": "/jail"})
		}, ""},
		// A container begins with other files than this machine, and here nobody is left who
		// sees what is mounted in it.
		{"alone in a container", func(f *fake) {
			f.put("7", "", "mnt:[2]", map[string]string{"cwd": "/img/rootimg => " + root, "root": "/img/rootimg => " + root})
		}, "vi m (7)"},
		{"alone in a container, and further down", func(f *fake) {
			f.put("7", "", "mnt:[2]", map[string]string{"cwd": "/img/rootimg/etc => " + root + "/etc", "root": "/img/rootimg => " + root})
		}, "vi m (7)"},
		{"alone in a container, with a / elsewhere", func(f *fake) {
			f.put("7", "", "mnt:[2]", map[string]string{"cwd": "/img/rootimg/etc => " + root + "/etc", "root": "/run/x => /proc"})
		}, "vi m (7)"},
		{"alone in a container, on another disk", func(f *fake) {
			f.put("7", "", "mnt:[2]", map[string]string{"cwd": "/run/x => /proc", "root": "/run/x => /proc", "fd/3": "/run/y => /proc/version"})
		}, ""},
		{"alone in a container, in a folder that nobody knows", func(f *fake) {
			f.put("7", "", "mnt:[2]", map[string]string{"cwd": "/", "root": "/run/x => " + other})
		}, "error"},
		{"alone in a container, with a file that nobody knows", func(f *fake) {
			f.put("7", "", "mnt:[2]", map[string]string{"cwd": "/", "root": "/run/x => /proc", "fd/3": "/data/f => " + other + "/f"})
		}, "error"},
		{"a file that is deleted, in a copy of this machine's", func(f *fake) {
			f.put("7", "", "mnt:[2]", map[string]string{"cwd": other, "root": other, "fd/3": root + "/x (deleted) => " + other + "/f"})
		}, "vi m (7)"},
		{"another file that is deleted there", func(f *fake) {
			f.put("7", "", "mnt:[2]", map[string]string{"cwd": other, "root": other, "fd/3": other + "/x (deleted) => " + other + "/f"})
		}, ""},
	} {
		f := newFake(t, line(1, 0, "8:1", "/", "/"))
		c.put(f)
		got, err := By(t.Context(), image)
		if c.want == "error" {
			if err == nil {
				t.Errorf("%s: got %q", c.what, got)
			}
			continue
		}
		if err != nil || strings.Join(got, ", ") != c.want {
			t.Errorf("%s: got %q, %v", c.what, got, err)
		}
	}
}

func TestAThreadAndADisk(t *testing.T) {
	dir := t.TempDir()
	image := filepath.Join(dir, "compute")
	f := newFake(t, line(1, 0, "8:1", "/", "/"))
	f.put("7", line(1, 0, "8:1", "/", "/"), "mnt:[1]", map[string]string{"cwd": "/", "root": "/"})
	loop := filepath.Join(f.dir, "block", "loop3", "loop")
	if err := errors.Join(os.Mkdir(image, 0o755), os.MkdirAll(loop, 0o755), os.MkdirAll(filepath.Join(f.dir, "7/task/7"), 0o755), os.MkdirAll(filepath.Join(f.dir, "7/task/9"), 0o755),
		os.WriteFile(filepath.Join(loop, "backing_file"), []byte(filepath.Join(dir, "other")+"\n"), 0o644)); err != nil {
		t.Fatal(err)
	}
	if got, err := By(t.Context(), image); err != nil || len(got) > 0 {
		t.Errorf("got %q, %v", got, err)
	}
	if err := errors.Join(os.Symlink(image, filepath.Join(f.dir, "7/task/9/cwd")), os.WriteFile(filepath.Join(loop, "backing_file"), []byte(image+"/rootimg.sfs (deleted)\n"), 0o644)); err != nil {
		t.Fatal(err)
	}
	if got, err := By(t.Context(), image); err != nil || len(got) != 2 || got[0] != "the disk loop3 made of "+image+"/rootimg.sfs" || got[1] != "vi m (7)" {
		t.Errorf("got %q, %v", got, err)
	}
}

// The first thread of a program can have ended, and the others work on.
func TestTheOtherThreads(t *testing.T) {
	dir := t.TempDir()
	top := line(1, 0, "8:1", "/", "/")
	f := newFake(t, top)
	f.put("7", top, "mnt:[1]", nil)
	f.put("7/task/7", top, "mnt:[1]", nil)
	f.put("7/task/9", top, "mnt:[1]", map[string]string{"cwd": dir})
	ended := []byte("7 (x) Z 1")
	if err := errors.Join(os.WriteFile(filepath.Join(f.dir, "7/stat"), ended, 0o644), os.WriteFile(filepath.Join(f.dir, "7/task/7/stat"), ended, 0o644),
		os.WriteFile(filepath.Join(f.dir, "7/task/9/stat"), []byte("9 (x) S 1 1"), 0o644), os.Remove(filepath.Join(f.dir, "7/fd"))); err != nil {
		t.Fatal(err)
	}
	if got, err := By(t.Context(), dir); err != nil || !slices.Equal(got, []string{"x (9)"}) {
		t.Errorf("got %q, %v", got, err)
	}
	if err := os.WriteFile(filepath.Join(f.dir, "7/task/9/stat"), ended, 0o644); err != nil {
		t.Fatal(err)
	}
	if got, err := By(t.Context(), dir); err != nil || len(got) > 0 {
		t.Errorf("after it: got %q, %v", got, err)
	}
}

// One that is about to end gives back what it has first.
func TestAProcessThatIsAboutToEnd(t *testing.T) {
	dir := t.TempDir()
	f := newFake(t, line(1, 0, "8:1", "/", "/"))
	f.put("7", line(1, 0, "8:1", "/", "/"), "mnt:[1]", nil)
	at := filepath.Join(f.dir, "7")
	if err := os.Remove(filepath.Join(at, "ns", "mnt")); err != nil {
		t.Fatal(err)
	}
	ended := make(chan error, 1)
	go func() {
		time.Sleep(50 * time.Millisecond)
		// In one go, as the system does it.
		tmp := filepath.Join(f.dir, "stat")
		ended <- errors.Join(os.WriteFile(tmp, []byte("7 (x) Z 1"), 0o644), os.Rename(tmp, filepath.Join(at, "stat")))
	}()
	if got, err := By(t.Context(), dir); err != nil || len(got) > 0 {
		t.Errorf("got %q, %v", got, err)
	}
	if err := <-ended; err != nil {
		t.Fatal(err)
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
