//go:build linux

package inuse

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"

	"golang.org/x/sys/unix"
)

// Where the system tells about its processes and its disks. Tests have others.
var proc, blocks = "/proc", "/sys/block"

// readlink returns the name that a process has for something. That is not always one that
// this machine has for it.
var readlink = os.Readlink

// By returns who uses any of some folders: programs that work in one, have a file of it
// open or have it for their root, and mounts of one, on one or in one, whoever made
// them. Folders that are not there are used by nobody.
//
// An error means that something could not be read, and nobody knows then.
func By(ctx context.Context, folders ...string) ([]string, error) {
	text, err := os.ReadFile(filepath.Join(proc, "self", "mountinfo"))
	if err != nil {
		return nil, err
	}
	own, err := parse(string(text))
	if err != nil {
		return nil, err
	}
	var tops []place
	var names []string // Of the same, without links.
	var files []thing
	for _, f := range folders {
		real, err := filepath.EvalSymlinks(f)
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			return nil, err
		}
		at, ok := own.find(real)
		if !ok {
			return nil, fmt.Errorf("%s is on no mount", real)
		}
		id, err := know(real)
		if err != nil {
			return nil, err
		}
		tops, names, files = append(tops, at), append(names, real), append(files, id)
	}
	l := &looker{tops: tops, names: names, files: files, own: own, spaces: map[string]space{}, told: map[string]bool{}}
	if l.space, err = os.Readlink(filepath.Join(proc, "self", "ns", "mnt")); err != nil {
		return nil, err
	}
	l.spaces[l.space], l.told[l.space] = own, true
	if err := l.mounts(own, ""); err != nil {
		return nil, err
	}
	if err := l.loops(); err != nil {
		return nil, err
	}
	found, err := os.ReadDir(proc)
	if err != nil {
		return nil, err
	}
	var all []string
	for _, d := range found {
		if pid, err := strconv.Atoi(d.Name()); err == nil && pid != os.Getpid() {
			all = append(all, filepath.Join(proc, d.Name()))
		}
	}
	for _, dir := range all {
		l.whole(dir)
	}
	for _, dir := range all {
		if err := l.process(ctx, dir); err != nil {
			return nil, err
		}
	}
	return l.users, nil
}

// looker goes through the processes.
type looker struct {
	tops  []place
	names []string
	files []thing
	own   space
	space string // The name of the own one.
	// What was read of others, by the names that the system has for them, and whether it
	// was looked at.
	spaces map[string]space
	told   map[string]bool
	users  []string
}

func (l *looker) add(user string) {
	if !slices.Contains(l.users, user) {
		l.users = append(l.users, user)
	}
}

func (l *looker) uses(p place) bool {
	return slices.ContainsFunc(l.tops, p.in)
}

// mounts looks at what is mounted in a space. by is a process that sees it, or "" for
// this machine's own.
func (l *looker) mounts(s space, by string) error {
	say := func(m mount) {
		if by != "" {
			l.add(by)
			return
		}
		l.add("what is mounted at " + m.at)
	}
	for _, m := range s {
		// Most programs of a service have a space of their own, in which the mounts of the
		// machine show up, too. To name each of them would say the same many times.
		if by != "" && slices.ContainsFunc(l.own, func(o mount) bool { return o.place == m.place && o.at == m.at }) {
			continue
		}
		if l.uses(m.place) { // A part of the folder, seen from elsewhere.
			say(m)
			continue
		}
		if on, ok := s.point(m); ok && l.uses(on) { // Something that lies on it.
			say(m)
			continue
		}
		for _, dir := range m.layers() {
			real, err := filepath.EvalSymlinks(dir)
			if err != nil {
				if errors.Is(err, fs.ErrNotExist) { // It is seen by other names there, or is gone.
					continue
				}
				return err
			}
			if at, ok := l.own.find(real); ok && l.uses(at) {
				say(m)
			}
		}
	}
	return nil
}

// loops looks at the files that are used as disks. The system itself holds those.
func (l *looker) loops() error {
	all, err := filepath.Glob(filepath.Join(blocks, "loop*", "loop", "backing_file"))
	if err != nil {
		return err
	}
	for _, f := range all {
		text, err := os.ReadFile(f)
		if errors.Is(err, fs.ErrNotExist) || errors.Is(err, syscall.ENXIO) { // Let go since.
			continue
		}
		if err != nil {
			return err
		}
		name := strings.TrimSuffix(strings.TrimSuffix(string(text), "\n"), " (deleted)")
		if at, ok := l.own.find(name); ok && l.uses(at) {
			l.add("the disk " + filepath.Base(filepath.Dir(filepath.Dir(f))) + " made of " + name)
		}
	}
	return nil
}

// whole reads what is mounted in the space of a process, if that sees all of it. One that
// has another folder for its / only sees what is below that. What cannot be read shows when
// it is the turn of the process.
func (l *looker) whole(dir string) {
	id, err := os.Readlink(filepath.Join(dir, "ns", "mnt"))
	root, err2 := os.Readlink(filepath.Join(dir, "root"))
	if err != nil || err2 != nil || root != "/" || l.spaces[id] != nil {
		return
	}
	text, err := os.ReadFile(filepath.Join(dir, "mountinfo"))
	if err != nil {
		return
	}
	if s, err := parse(string(text)); err == nil && len(s) > 0 {
		l.spaces[id] = s
	}
}

// process looks at what one process uses.
func (l *looker) process(ctx context.Context, dir string) error {
	for try := 0; ; try++ {
		at, bad := living(dir)
		if bad == nil && at == "" { // One that has ended holds nothing, also when nobody has waited for it yet.
			return nil
		}
		err := bad
		if err == nil {
			if err = l.look(at); err == nil {
				return nil
			}
		}
		if try == 50 {
			return err
		}
		// It gives back what it has before it has ended, and there is a moment between.
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(10 * time.Millisecond):
		}
	}
}

// living returns where the system tells about a process, or "" when it has ended. Its first
// thread can have ended while the others go on, and then it is about one of those.
func living(dir string) (string, error) {
	_, alive, err := status(dir)
	if err != nil || alive {
		return dir, err
	}
	threads, err := os.ReadDir(filepath.Join(dir, "task"))
	if err != nil { // It is gone.
		return "", nil
	}
	for _, t := range threads {
		at := filepath.Join(dir, "task", t.Name())
		if _, alive, err := status(at); err != nil || alive {
			return at, err
		}
	}
	return "", nil
}

// look returns an error for whatever it cannot read. process knows which of them count.
func (l *looker) look(dir string) error {
	name, alive, err := status(dir)
	if err != nil || !alive {
		return err
	}
	id, err := os.Readlink(filepath.Join(dir, "ns", "mnt"))
	if err != nil {
		return err
	}
	s, ok := l.spaces[id]
	if !ok { // Nobody sees all of it, so there is a part for each folder that somebody has for a /.
		root, err := readlink(filepath.Join(dir, "root"))
		if err != nil {
			return err
		}
		id += " " + root
		if s, ok = l.spaces[id]; !ok {
			text, err := os.ReadFile(filepath.Join(dir, "mountinfo"))
			if err != nil {
				return err
			}
			if s, err = parse(string(text)); err != nil {
				return err
			}
			for i := range s { // The other names of a process are from the top, too.
				s[i].at = filepath.Join(root, s[i].at)
			}
			l.spaces[id] = s
		}
	}
	if !l.told[id] {
		if err := l.mounts(s, name); err != nil {
			return err
		}
		l.told[id] = true
	}
	if strings.HasPrefix(name, "xcatd") {
		// It is the one that deletes, and what it finds by these names has to be the same.
		for i, n := range l.names {
			if at, ok := s.find(n); !ok || at != l.tops[i] {
				return fmt.Errorf("%s has another folder at %s", name, n)
			}
		}
	}
	links := []string{filepath.Join(dir, "cwd"), filepath.Join(dir, "root"), filepath.Join(dir, "exe")}
	open, err := os.ReadDir(filepath.Join(dir, "fd"))
	if err != nil {
		return err
	}
	for _, f := range open {
		links = append(links, filepath.Join(dir, "fd", f.Name()))
	}
	// A file server can have each of its threads in another folder.
	if threads, err := os.ReadDir(filepath.Join(dir, "task")); err == nil && len(threads) > 1 {
		for _, t := range threads {
			links = append(links, filepath.Join(dir, "task", t.Name(), "cwd"), filepath.Join(dir, "task", t.Name(), "root"))
		}
	}
	for _, link := range links {
		to, err := readlink(link)
		if errors.Is(err, fs.ErrNotExist) { // Closed since. And the kernel's own have no program.
			continue
		}
		if err != nil {
			return err
		}
		to = strings.TrimSuffix(to, " (deleted)")
		if !filepath.IsAbs(to) { // "socket:[4711]".
			continue
		}
		var in bool
		if at, ok := s.find(to); ok {
			in = l.uses(at)
		} else if in, err = l.hidden(dir, link, to); err != nil {
			return fmt.Errorf("%s: %w", name, err)
		}
		if in {
			l.add(name)
			return nil
		}
	}
	return nil
}

// hidden finds out whether a process uses something that is on what its / hides from it,
// when nobody else sees that either. The names that it has say nothing then, but the
// system still leads to the thing itself. link is that way, and to the name.
func (l *looker) hidden(dir, link, to string) (bool, error) {
	it, err := know(link)
	if errors.Is(err, fs.ErrNotExist) { // Closed since.
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if !slices.ContainsFunc(l.files, func(top thing) bool { return top.disk == it.disk }) {
		return false, nil
	}
	// Mostly it is what this machine has by the same name: a space begins as a copy.
	root := filepath.Join(dir, "root")
	top, err := readlink(root)
	if err != nil {
		return false, err
	}
	if alike(link, to) || alike(root, top) {
		at, ok := l.own.find(to)
		return ok && l.uses(at), nil
	}
	// The way up from a folder leads out of its /, too.
	for at := link; it.folder; {
		if slices.Contains(l.files, it) {
			return true, nil
		}
		at += "/.." // Not Join, which would leave out the link instead.
		up, err := know(at)
		if err != nil {
			return false, err
		}
		if up == it {
			break
		}
		it = up
	}
	return false, fmt.Errorf("nobody can tell where its %s is", to)
}

// alike reports whether a name leads to the same thing for a process and for this machine.
func alike(link, name string) bool {
	theirs, err := know(link)
	ours, err2 := know(name)
	return err == nil && err2 == nil && theirs == ours
}

// thing is what the system knows a file or a folder by, whatever its name.
type thing struct {
	disk   [2]uint32
	number uint64
	folder bool
}

func know(path string) (thing, error) {
	var st unix.Statx_t
	// What is on another machine is not asked for: that can take forever.
	if err := unix.Statx(unix.AT_FDCWD, path, unix.AT_STATX_DONT_SYNC, unix.STATX_INO|unix.STATX_TYPE, &st); err != nil {
		return thing{}, &fs.PathError{Op: "statx", Path: path, Err: err}
	}
	return thing{[2]uint32{st.Dev_major, st.Dev_minor}, st.Ino, st.Mode&unix.S_IFMT == unix.S_IFDIR}, nil
}

// status returns the name of a process with its number, and whether it still runs.
func status(dir string) (name string, alive bool, err error) {
	text, err := os.ReadFile(filepath.Join(dir, "stat"))
	if errors.Is(err, fs.ErrNotExist) || errors.Is(err, syscall.ESRCH) {
		return "", false, nil
	}
	if err != nil {
		return "", false, err
	}
	// "4711 (its name) S 1 ...", and a name can have brackets and spaces in it.
	open, shut := bytes.IndexByte(text, '('), bytes.LastIndexByte(text, ')')
	if open < 0 || shut < open || shut+2 >= len(text) {
		return "", false, fmt.Errorf("%s: cannot read %q", dir, text)
	}
	name = string(text[open+1:shut]) + " (" + filepath.Base(dir) + ")"
	return name, !strings.ContainsRune("ZXx", rune(text[shut+2])), nil
}
