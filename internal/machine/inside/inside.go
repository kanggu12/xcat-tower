//go:build linux

// Package inside runs programs in an image, as if this machine had been started from it.
//
// They have mounts, processes and a name of the machine that are their own, and nothing
// of this machine's files but what they are given: a program that deletes everything it
// can reach deletes that image and nothing else. The network is that of this machine,
// since that is where packages come from. But the kernel is, too, and packages bring
// scripts that load drivers and set parameters: here those get an error.
//
// This program starts itself again for that. The second one is the first process of the
// room that it makes, and when it ends the system ends all others there and takes the
// mounts away. That holds also when it is killed.
package inside

import (
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"syscall"

	"golang.org/x/sys/unix"
)

// Command is the word that this program is started again with.
const Command = "inside"

// Room is an image, and what a program there is given.
type Room struct {
	Root    string   `json:"root"` // The folder that is / there.
	Dev     uint64   `json:"dev"`  // What the system knows it by. Another folder is not entered.
	Ino     uint64   `json:"ino"`
	Host    string   `json:"host"`              // The name of the machine there.
	Copy    []Copy   `json:"copy,omitempty"`    // Done before anything runs.
	Repos   []string `json:"repos,omitempty"`   // Folders with packages, or URLs of such.
	Install []string `json:"install,omitempty"` // Packages, installed after that.
	Script  string   `json:"script,omitempty"`  // A file of this machine that is run there last.
	Shell   bool     `json:"shell,omitempty"`   // Somebody works there by hand instead.
}

// Copy is a file or folder of this machine that is put into the image.
type Copy struct {
	From string `json:"from"`
	To   string `json:"to"` // As cp has it: into a folder that is there, or under this name. Folders above it are made.
}

// Args are the arguments that this program has to be started with. It takes root, and
// mounts and processes of its own.
func (r Room) Args() ([]string, error) {
	self, err := os.Executable()
	if err != nil {
		return nil, err
	}
	text, err := json.Marshal(r)
	return []string{self, Command, string(text)}, err
}

// Environ is the environment for programs in an image: nothing of this one's but what
// says how the terminal is, and add.
func Environ(env, add []string) []string {
	all := []string{"PATH=/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin", "HOME=/root", "USER=root", "LOGNAME=root",
		"SHELL=/bin/sh", "LANG=C.UTF-8", "SYSTEMD_OFFLINE=1"} // There is no systemd to talk to, and systemctl does what it can without.
	for _, e := range env {
		switch k, _, _ := strings.Cut(e, "="); k {
		case "TERM", "COLORTERM":
			all = append(all, e)
		}
	}
	return append(all, add...)
}

// own is where this program keeps what it brings along. It is in memory, so nothing of
// it is left in the image.
const own = "run/xcat-tower"

// Main is the first process of the room. It returns the status to end with.
func Main(spec string) int {
	var r Room
	if err := json.Unmarshal([]byte(spec), &r); err != nil {
		return fail(err)
	}
	if os.Getpid() != 1 {
		// What follows would change what this machine has mounted.
		return fail(errors.New("it is not started by hand"))
	}
	if err := r.furnish(); err != nil {
		return fail(err)
	}
	if err := confine(); err != nil {
		return fail(err)
	}
	take, err := r.packages()
	if err != nil {
		return fail(err)
	}
	defer take()
	for i, c := range r.Copy {
		// A file can be there before the package that brings its folder. After a / at the
		// end, the folder is the whole path.
		if code := do(false, "mkdir", "-p", "--", filepath.Dir(c.To)); code != 0 {
			return code
		}
		// By the image's own cp, and from in there: a link in the image must not lead out.
		// They will be root's, whoever has them here.
		if code := do(false, "cp", "-dR", "--preserve=mode,timestamps,links", "--", filepath.Join("/", own, "copy", strconv.Itoa(i), filepath.Base(c.From)), c.To); code != 0 {
			return code
		}
	}
	if len(r.Install) > 0 {
		args := installer()
		if args == nil {
			return fail(errors.New("the image has no package manager that is known"))
		}
		if filepath.Base(args[0]) == "apt-get" {
			// Its lists are as old as the image, and name packages that are gone. Without a way to
			// newer ones these may still do.
			do(false, args[0], "update")
		}
		if code := do(false, append(args, r.Install...)...); code != 0 {
			return code
		}
	}
	if r.Shell {
		shell := "/bin/bash"
		if _, err := os.Stat(shell); err != nil {
			shell = "/bin/sh"
		}
		return do(true, shell, "-l")
	}
	if r.Script == "" {
		return 0
	}
	return do(false, interpreter("/"+own+"/script")...)
}

// installer is how packages are installed in this image, without asking.
func installer() []string {
	for _, args := range [][]string{
		{"/usr/bin/dnf", "-y", "install"}, {"/usr/bin/yum", "-y", "install"},
		{"/usr/bin/zypper", "--non-interactive", "install"}, {"/usr/bin/apt-get", "-y", "install"},
	} {
		if _, err := os.Stat(args[0]); err == nil {
			return args
		}
	}
	return nil
}

// Repos is the file with which the image's package manager finds the packages of its
// osimage. genimage leaves an image with none that it could install from.
const Repos = "xcat-tower.repo"

// packages writes that file, and returns what takes it away again. The image that nodes
// load must not have it: the folders are not there.
func (r Room) packages() (take func(), err error) {
	take = func() {}
	for _, dir := range []string{"/etc/yum.repos.d", "/etc/zypp/repos.d"} {
		if info, err := os.Stat(dir); err != nil || !info.IsDir() {
			continue
		}
		name := filepath.Join(dir, Repos)
		if err := os.Remove(name); err != nil && !errors.Is(err, os.ErrNotExist) { // Of a room that was left by force.
			return take, err
		}
		if len(r.Repos) == 0 {
			continue
		}
		var b strings.Builder
		for i, repo := range r.Repos {
			url := repo
			if filepath.IsAbs(repo) {
				url = "file:///" + own + "/repo/" + strconv.Itoa(i)
			}
			// As genimage has them.
			fmt.Fprintf(&b, "[xcat-tower-%d]\nname=%s\nbaseurl=%s\nenabled=1\ngpgcheck=0\n\n", i, repo, url)
		}
		if err := os.WriteFile(name, []byte(b.String()), 0o644); err != nil {
			return take, err
		}
		before := take
		take = func() { before(); _ = os.Remove(name) }
	}
	return take, nil
}

func fail(err error) int {
	fmt.Fprintln(os.Stderr, "Error: "+err.Error())
	return 125 // As env and chroot have it for faults of their own.
}

// interpreter is the command line for a script. A shell is told to stop at the first
// command that fails: the rest would build on what is not there.
func interpreter(script string) []string {
	head := make([]byte, 256)
	if f, err := os.Open(script); err == nil {
		n, _ := io.ReadFull(f, head)
		head = head[:n]
		_ = f.Close()
	}
	line, _, _ := strings.Cut(string(head), "\n")
	first, ok := strings.CutPrefix(line, "#!")
	words := strings.Fields(first)
	if !ok || len(words) == 0 {
		return []string{"/bin/sh", "-e", script}
	}
	name := filepath.Base(words[0])
	if name == "env" && len(words) > 1 {
		name = words[1]
	}
	switch name {
	case "sh", "bash", "ksh", "zsh", "dash":
		return append(words, "-e", script)
	}
	return append(words, script)
}

// furnish makes the image the root of this process, with what programs expect there.
func (r Room) furnish() error {
	// Nothing that is mounted here is to be seen outside, and nothing that is unmounted.
	if err := unix.Mount("", "/", "", unix.MS_REC|unix.MS_PRIVATE, ""); err != nil {
		return fmt.Errorf("mounts of its own: %w", err)
	}
	// A place in the tree of mounts for the image. What is mounted in it, if anything,
	// stays behind.
	if err := unix.Mount(r.Root, r.Root, "", unix.MS_BIND, ""); err != nil {
		return fmt.Errorf("%s: %w", r.Root, err)
	}
	if err := os.Chdir(r.Root); err != nil {
		return err
	}
	var st unix.Stat_t
	if err := unix.Lstat(".", &st); err != nil {
		return err
	}
	if st.Dev != r.Dev || st.Ino != r.Ino { //nolint:unconvert // Dev has another type on other machines.
		return fmt.Errorf("%s is another folder than before", r.Root)
	}
	// From here on every path is a relative one with folders that were just looked at: a
	// link in the image could lead to this machine's own.
	for _, m := range []struct {
		at, kind string
		flags    uintptr
		data     string
	}{
		{"proc", "proc", unix.MS_NOSUID | unix.MS_NODEV | unix.MS_NOEXEC, ""},
		{"sys", "sysfs", unix.MS_NOSUID | unix.MS_NODEV | unix.MS_NOEXEC | unix.MS_RDONLY, ""},
		{"dev", "tmpfs", unix.MS_NOSUID | unix.MS_NOEXEC, "mode=755"},
		{"run", "tmpfs", unix.MS_NOSUID | unix.MS_NODEV, "mode=755"},
	} {
		if err := folder(m.at); err != nil {
			return err
		}
		if err := unix.Mount(m.kind, m.at, m.kind, m.flags, m.data); err != nil {
			return fmt.Errorf("/%s: %w", m.at, err)
		}
	}
	if err := devices(); err != nil {
		return err
	}
	if err := r.bring(); err != nil {
		return err
	}
	if err := names(); err != nil {
		return err
	}
	if err := unix.Sethostname([]byte(r.Host)); err != nil {
		return err
	}
	// The image becomes /, and what was there before is taken away.
	if err := unix.PivotRoot(".", "."); err != nil {
		return fmt.Errorf("the image as /: %w", err)
	}
	if err := unix.Unmount(".", unix.MNT_DETACH); err != nil {
		return fmt.Errorf("the files of this machine: %w", err)
	}
	return os.Chdir("/")
}

// confine keeps what runs here from changing the kernel, which is the one that this
// machine runs with: a driver that is installed for the nodes is not to be loaded here,
// and rules for their firewall are not to take the place of those that are in force.
func confine() error {
	for _, at := range []string{"/proc/sys", "/proc/sysrq-trigger", "/proc/irq", "/proc/bus", "/proc/fs"} {
		if err := unix.Mount(at, at, "", unix.MS_BIND|unix.MS_REC, ""); errors.Is(err, unix.ENOENT) {
			continue // Not every kernel has all of them.
		} else if err != nil {
			return fmt.Errorf("%s: %w", at, err)
		}
		if err := unix.Mount("", at, "", unix.MS_BIND|unix.MS_REMOUNT|unix.MS_RDONLY|unix.MS_NOSUID|unix.MS_NODEV|unix.MS_NOEXEC, ""); err != nil {
			return fmt.Errorf("%s, not to be changed: %w", at, err)
		}
	}
	// The system keeps this for each thread, and gives it to what that thread starts. All
	// that runs here is started from this one, which is never given back.
	runtime.LockOSThread()
	for _, right := range []uintptr{
		unix.CAP_SYS_MODULE, unix.CAP_SYS_BOOT, unix.CAP_SYS_TIME, unix.CAP_SYS_RAWIO, unix.CAP_NET_ADMIN,
		unix.CAP_AUDIT_CONTROL, unix.CAP_SYSLOG, unix.CAP_WAKE_ALARM, unix.CAP_BPF, unix.CAP_PERFMON,
	} {
		if err := unix.Prctl(unix.PR_CAPBSET_DROP, right, 0, 0, 0); err != nil && !errors.Is(err, unix.EINVAL) { // EINVAL: this kernel does not have it.
			return fmt.Errorf("rights: %w", err)
		}
	}
	return nil
}

// folder makes sure that a name in the image is a folder and no link. It makes one where
// there is nothing.
func folder(name string) error {
	info, err := os.Lstat(name)
	if errors.Is(err, os.ErrNotExist) {
		return os.Mkdir(name, 0o755)
	}
	if err != nil {
		return err
	}
	if !info.IsDir() {
		return fmt.Errorf("/%s of the image is no folder", name)
	}
	return nil
}

// devices fills /dev with what every program may use, and no disk.
func devices() error {
	old := unix.Umask(0)
	defer unix.Umask(old)
	for name, minor := range map[string]uint32{"null": 3, "zero": 5, "full": 7, "random": 8, "urandom": 9} {
		if err := unix.Mknod("dev/"+name, unix.S_IFCHR|0o666, int(unix.Mkdev(1, minor))); err != nil {
			return fmt.Errorf("/dev/%s: %w", name, err)
		}
	}
	if err := unix.Mknod("dev/tty", unix.S_IFCHR|0o666, int(unix.Mkdev(5, 0))); err != nil {
		return fmt.Errorf("/dev/tty: %w", err)
	}
	for name, to := range map[string]string{"fd": "/proc/self/fd", "stdin": "/proc/self/fd/0", "stdout": "/proc/self/fd/1", "stderr": "/proc/self/fd/2", "ptmx": "pts/ptmx"} {
		if err := os.Symlink(to, "dev/"+name); err != nil {
			return err
		}
	}
	if err := errors.Join(os.Mkdir("dev/pts", 0o755), os.Mkdir("dev/shm", 0o1777)); err != nil {
		return err
	}
	if err := unix.Mount("devpts", "dev/pts", "devpts", unix.MS_NOSUID|unix.MS_NOEXEC, "newinstance,ptmxmode=0666,mode=0620,gid=5"); err != nil {
		return fmt.Errorf("/dev/pts: %w", err)
	}
	return unix.Mount("tmpfs", "dev/shm", "tmpfs", unix.MS_NOSUID|unix.MS_NODEV, "mode=1777")
}

// bring puts what the room is given into its /run: files of this machine, which can be
// read there and not changed.
func (r Room) bring() error {
	if err := os.MkdirAll(own, 0o755); err != nil {
		return err
	}
	show := func(from, at string) error {
		info, err := os.Stat(from)
		if err != nil {
			return err
		}
		if err := os.MkdirAll(filepath.Dir(at), 0o755); err != nil {
			return err
		}
		if info.IsDir() {
			err = os.Mkdir(at, 0o755)
		} else {
			err = os.WriteFile(at, nil, 0o644)
		}
		if err != nil {
			return err
		}
		if err := unix.Mount(from, at, "", unix.MS_BIND, ""); err != nil {
			return fmt.Errorf("%s: %w", from, err)
		}
		if err := unix.Mount("", at, "", unix.MS_BIND|unix.MS_REMOUNT|unix.MS_RDONLY|unix.MS_NOSUID|unix.MS_NODEV, ""); err != nil {
			return fmt.Errorf("%s, not to be changed: %w", from, err)
		}
		return nil
	}
	for i, c := range r.Copy {
		if err := show(c.From, filepath.Join(own, "copy", strconv.Itoa(i), filepath.Base(c.From))); err != nil {
			return err
		}
	}
	for i, repo := range r.Repos {
		if filepath.IsAbs(repo) {
			if err := show(repo, filepath.Join(own, "repo", strconv.Itoa(i))); err != nil {
				return err
			}
		}
	}
	if r.Script == "" {
		return nil
	}
	text, err := os.ReadFile(r.Script)
	if err != nil {
		return err
	}
	return os.WriteFile(own+"/script", text, 0o755)
}

// names lets programs in the image look up names as this machine does. Its own file stays
// as it is: this machine's is laid over it.
func names() error {
	text, err := os.ReadFile("/etc/resolv.conf")
	if err != nil {
		return nil // This machine knows no names either.
	}
	at := "etc/resolv.conf"
	info, err := os.Lstat(at)
	switch {
	case errors.Is(err, os.ErrNotExist):
		return nil // Nothing is added to the image, and /etc/hosts may do.
	case err != nil:
		return err
	case info.Mode()&os.ModeSymlink != 0:
		// The usual one leads to /run, which is empty here.
		to, err := os.Readlink(at)
		if err != nil {
			return err
		}
		if !filepath.IsAbs(to) {
			to = filepath.Join("/etc", to)
		}
		if to = filepath.Clean(to); !strings.HasPrefix(to, "/run/") {
			return nil
		}
		return errors.Join(os.MkdirAll(filepath.Dir(to[1:]), 0o755), os.WriteFile(to[1:], text, 0o644))
	case !info.Mode().IsRegular():
		return nil
	}
	if err := os.WriteFile(own+"/resolv.conf", text, 0o644); err != nil {
		return err
	}
	if err := unix.Mount(own+"/resolv.conf", at, "", unix.MS_BIND, ""); err != nil {
		return err
	}
	// Who writes another one would lose it with the room, so they are told right away.
	return unix.Mount("", at, "", unix.MS_BIND|unix.MS_REMOUNT|unix.MS_RDONLY|unix.MS_NOSUID|unix.MS_NODEV, "")
}

// do runs a program and waits for it. As the first process it also has to take leave of
// what others have left. terminal has the program take the terminal over.
func do(terminal bool, args ...string) int {
	p := exec.Command(args[0], args[1:]...)
	p.Stdin, p.Stdout, p.Stderr = os.Stdin, os.Stdout, os.Stderr
	if terminal { // A group of its own, so that Ctrl-C is for the shell and not for this one.
		p.SysProcAttr = &syscall.SysProcAttr{Setpgid: true, Foreground: true, Ctty: 0}
	}
	if err := p.Start(); err != nil {
		return fail(err)
	}
	for {
		var ws syscall.WaitStatus
		pid, err := syscall.Wait4(-1, &ws, 0, nil)
		switch {
		case errors.Is(err, syscall.EINTR):
		case err != nil:
			return fail(err)
		case pid != p.Process.Pid:
		case ws.Exited():
			return ws.ExitStatus()
		case ws.Signaled():
			return 128 + int(ws.Signal())
		}
	}
}

// Host is a name for the machine in an image. The system takes 64 letters.
func Host(image string) string {
	name := cmp.Or(image, "image")
	return strings.Trim(name[:min(len(name), 63)], ".-")
}
