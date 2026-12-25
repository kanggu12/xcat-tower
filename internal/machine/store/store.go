//go:build linux

// Package store keeps the program's records on the disk: a folder for each task, a
// file for each image, and the list of who did what.
//
// The records say what may be deleted or restarted, so nothing here guesses. A line
// is on the disk before what it announces is done, a file is there whole or not at
// all, and records of a version that is not known are left alone.
package store

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"golang.org/x/sys/unix"

	"github.com/kanggu12/xcat-tower/internal/core/task"
)

// Store is the folder with the records.
type Store struct{ dir string }

// ErrHeld is returned when another process has what was asked for.
var ErrHeld = errors.New("another process has it")

// Newer is returned for records of a later version of the program.
type Newer struct{ Format int }

func (n *Newer) Error() string {
	return fmt.Sprintf("the records are of format %d, and this version knows %d", n.Format, task.Format)
}

// Open returns the records in a folder. It makes what is not there, unless read is
// true: who only looks changes nothing, and there are no records then.
func Open(dir string, read bool) (*Store, error) {
	s := &Store{dir: dir}
	if _, err := os.Lstat(dir); errors.Is(err, fs.ErrNotExist) && read {
		return s, nil
	}
	switch empty, err := closed(dir, read); {
	case err != nil:
		return nil, err
	case empty && read: // Nothing was ever done.
		return s, nil
	}
	if !read {
		if err := os.Mkdir(dir, 0o700); err != nil && !errors.Is(err, fs.ErrExist) {
			return nil, err
		}
	}
	// Whoever can write here can have root delete an image.
	if err := own(dir, true); err != nil {
		return nil, err
	}
	if !read { // Not before: a folder that is refused is left as it was.
		for _, d := range []string{"tasks", "images", "deletions"} {
			if err := os.Mkdir(s.path(d), 0o700); err != nil && !errors.Is(err, fs.ErrExist) {
				return nil, err
			}
		}
	}
	switch text, err := os.ReadFile(s.path("format")); {
	case errors.Is(err, fs.ErrNotExist) && !read:
		if err := s.write("format", []byte(strconv.Itoa(task.Format)+"\n")); err != nil {
			return nil, err
		}
	case errors.Is(err, fs.ErrNotExist): // Nothing was ever done.
	case err != nil:
		return nil, err
	default:
		n, err := strconv.Atoi(strings.TrimSpace(string(text)))
		if err != nil {
			return nil, fmt.Errorf("%s: %w", s.path("format"), err)
		}
		if n > task.Format {
			return nil, &Newer{n}
		}
	}
	if read {
		return s, nil
	}
	return s, s.locks()
}

// path is a file of the records.
func (s *Store) path(parts ...string) string {
	return filepath.Join(append([]string{s.dir}, parts...)...)
}

// closed reports whether a folder has nothing in it. Somebody who names a folder in the
// settings makes it with mkdir, and then everybody can read it. As long as it is empty
// it is closed to them here, unless read is true.
func closed(dir string, read bool) (empty bool, err error) {
	f, err := os.OpenFile(dir, os.O_RDONLY|syscall.O_DIRECTORY|syscall.O_NOFOLLOW, 0)
	if err != nil {
		return false, nil // It is not there, or is something else, and own says what.
	}
	defer f.Close()
	if _, err := f.Readdirnames(1); !errors.Is(err, io.EOF) {
		return false, nil
	}
	st, err := f.Stat()
	if err != nil || int(st.Sys().(*syscall.Stat_t).Uid) != os.Geteuid() {
		return false, err // What another user has made is not taken.
	}
	if !read && st.Mode().Perm()&0o077 != 0 {
		err = f.Chmod(0o700)
	}
	return true, err
}

// own returns an error unless a file or folder is this user's alone.
func own(path string, folder bool) error {
	st, err := os.Lstat(path)
	if err != nil {
		return err
	}
	switch {
	case st.IsDir() != folder, !folder && !st.Mode().IsRegular():
		return fmt.Errorf("%s is not what it should be: %s", path, st.Mode())
	case int(st.Sys().(*syscall.Stat_t).Uid) != os.Geteuid():
		return fmt.Errorf("%s belongs to another user", path)
	case st.Mode().Perm()&0o077 != 0:
		return fmt.Errorf("%s is open to other users: %s. chmod go= %s closes it", path, st.Mode().Perm(), path)
	}
	return nil
}

// locks returns an error where a lock does not keep others out. Some network file
// systems say yes to everybody.
func (s *Store) locks() error {
	first, err := s.hold("probe", false)
	if errors.Is(err, ErrHeld) {
		return nil // Another one is trying it out just now, and it works.
	}
	if err != nil {
		return err
	}
	defer first.Release()
	second, err := s.hold("probe", false)
	if err == nil {
		second.Release()
		return fmt.Errorf("%s is on a file system without locks", s.dir)
	}
	if !errors.Is(err, ErrHeld) {
		return err
	}
	return nil
}

// Lock is something that this process has for itself. The system gives it back when
// the process ends, however it ends.
type Lock struct{ f *os.File }

// hold takes the lock of a file. It waits for it, or returns ErrHeld.
func (s *Store) hold(name string, wait bool) (*Lock, error) {
	f, err := os.OpenFile(s.path(name), os.O_CREATE|os.O_RDWR|syscall.O_NOFOLLOW, 0o600)
	if err != nil {
		return nil, err
	}
	how := unix.LOCK_EX
	if !wait {
		how |= unix.LOCK_NB
	}
	for {
		switch err = unix.Flock(int(f.Fd()), how); {
		case err == nil:
			return &Lock{f}, nil
		case errors.Is(err, unix.EINTR):
			continue
		case errors.Is(err, unix.EWOULDBLOCK):
			err = ErrHeld
		}
		_ = f.Close()
		return nil, err
	}
}

// busy reports whether a process has the lock of a file. It makes no file, and asks
// for a share only: two that look at the same time must not take each other for the
// one that works.
func (s *Store) busy(name string) (bool, error) {
	f, err := os.OpenFile(s.path(name), os.O_RDONLY|syscall.O_NOFOLLOW, 0)
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil // No process ever had it.
	}
	if err != nil {
		return false, err
	}
	defer func() { _ = f.Close() }()
	for {
		switch err = unix.Flock(int(f.Fd()), unix.LOCK_SH|unix.LOCK_NB); {
		case err == nil:
			return false, nil
		case errors.Is(err, unix.EWOULDBLOCK):
			return true, nil
		case !errors.Is(err, unix.EINTR):
			return false, err
		}
	}
}

// Release gives the lock back. A process that was started with its file still has it.
func (l *Lock) Release() { _ = l.f.Close() }

// File is the open file that the lock is on, to be given to another process.
func (l *Lock) File() *os.File { return l.f }

// write puts a whole file in place: after a crash there is the old one or the new
// one, and nothing in between.
func (s *Store) write(name string, text []byte) (err error) {
	full := s.path(name)
	f, err := os.CreateTemp(filepath.Dir(full), ".new-*")
	if err != nil {
		return err
	}
	defer func() {
		if err != nil {
			_ = os.Remove(f.Name())
		}
	}()
	_, err = f.Write(text)
	if err = errors.Join(err, f.Sync(), f.Close()); err != nil {
		return err
	}
	if err = os.Rename(f.Name(), full); err != nil {
		return err
	}
	return settle(filepath.Dir(full))
}

// settle makes the names in a folder last.
func settle(dir string) error {
	d, err := os.Open(dir)
	if err != nil {
		return err
	}
	return errors.Join(d.Sync(), d.Close())
}

// lines appends to a file whose lines are JSON.
type lines struct{ f *os.File }

// appendTo opens such a file. What a crash left half written at its end is taken
// away: the next line would become part of it.
func (s *Store) appendTo(name string) (*lines, error) {
	f, err := os.OpenFile(s.path(name), os.O_CREATE|os.O_RDWR|syscall.O_NOFOLLOW, 0o600)
	if err != nil {
		return nil, err
	}
	l := &lines{f}
	end, err := l.whole()
	if err == nil {
		if err = f.Truncate(end); err == nil {
			_, err = f.Seek(end, 0)
		}
	}
	if err != nil {
		_ = f.Close()
		return nil, err
	}
	return l, nil
}

// whole is the length of the file up to its last complete line.
func (l *lines) whole() (int64, error) {
	st, err := l.f.Stat()
	if err != nil {
		return 0, err
	}
	const piece = 4096
	for end := st.Size(); end > 0; {
		from := max(0, end-piece)
		b := make([]byte, end-from)
		if _, err := l.f.ReadAt(b, from); err != nil {
			return 0, err
		}
		if i := strings.LastIndexByte(string(b), '\n'); i >= 0 {
			return from + int64(i) + 1, nil
		}
		end = from
	}
	return 0, nil
}

// add writes a line and waits until it is on the disk.
func (l *lines) add(value any) error {
	text, err := json.Marshal(value)
	if err != nil {
		return err
	}
	at, err := l.f.Seek(0, 1)
	if err != nil {
		return err
	}
	if _, err = l.f.Write(append(text, '\n')); err == nil {
		err = l.f.Sync()
	}
	if err != nil { // A full disk. Half a line would spoil the next one.
		_ = l.f.Truncate(at)
		_, _ = l.f.Seek(at, 0)
	}
	return err
}

func (l *lines) close() { _ = l.f.Close() }

// read returns the lines of such a file, each as it is given to take. A last line
// without its end was not finished, and says nothing.
func (s *Store) read(name string, take func([]byte) error) error {
	text, err := os.ReadFile(s.path(name))
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	n := 0
	for line := range strings.Lines(string(text)) {
		if n++; !strings.HasSuffix(line, "\n") {
			return nil
		}
		if err := take([]byte(line)); err != nil {
			return fmt.Errorf("%s:%d: %w", s.path(name), n, err)
		}
	}
	return nil
}

// Entry is one line of the list of who did what.
type Entry struct {
	At      time.Time `json:"at"`
	By      string    `json:"by"`
	Host    string    `json:"host"`
	Command []string  `json:"command"`
	Task    string    `json:"task,omitempty"`
	Images  []string  `json:"images,omitempty"`
	Nodes   []string  `json:"nodes,omitempty"`
	Result  string    `json:"result,omitempty"` // "" when it began.
}

// Note adds an entry.
func (s *Store) Note(e Entry) error {
	l, err := s.hold("lock", true) // One line at a time, from every process.
	if err != nil {
		return err
	}
	defer l.Release()
	f, err := s.appendTo("audit.jsonl")
	if err != nil {
		return err
	}
	defer f.close()
	return f.add(e)
}

// Entries returns the list, the oldest first.
func (s *Store) Entries() ([]Entry, error) {
	var all []Entry
	err := s.read("audit.jsonl", func(line []byte) error {
		var e Entry
		if err := json.Unmarshal(line, &e); err != nil {
			return err
		}
		all = append(all, e)
		return nil
	})
	return all, err
}
