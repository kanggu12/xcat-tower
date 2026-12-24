//go:build linux

package store

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"golang.org/x/sys/unix"

	"github.com/kanggu12/xcat-tower/internal/core/image"
	"github.com/kanggu12/xcat-tower/internal/core/task"
)

// file is where the record of an image is.
func file(name string) (string, error) {
	if !image.Plain(name) || strings.Contains(name, "/") || name[0] == '.' {
		return "", fmt.Errorf("%q cannot be the name of an image", name)
	}
	return filepath.Join("images", name+".json"), nil
}

// Reserve writes the record of an image that is not there yet. It returns an error for
// which fs.ErrExist holds when the name is taken.
func (s *Store) Reserve(r *image.Record) error {
	name, err := file(r.Name)
	if err != nil {
		return err
	}
	l, err := s.hold("lock", true) // Two builds that begin together ask for the same name.
	if err != nil {
		return err
	}
	defer l.Release()
	if _, err := os.Lstat(s.path(name)); err == nil {
		return &fs.PathError{Op: "reserve", Path: r.Name, Err: fs.ErrExist}
	} else if !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	return s.SaveImage(r)
}

// SaveImage writes the record of an image.
func (s *Store) SaveImage(r *image.Record) error {
	name, err := file(r.Name)
	if err != nil {
		return err
	}
	r.Format = task.Format
	text, err := json.MarshalIndent(r, "", "  ")
	if err != nil {
		return err
	}
	return s.write(name, append(text, '\n'))
}

// Image reads the record of an image. For one that this program did not make it
// returns an error for which fs.ErrNotExist holds.
func (s *Store) Image(name string) (*image.Record, error) {
	at, err := file(name)
	if err != nil {
		return nil, err
	}
	text, err := os.ReadFile(s.path(at))
	if err != nil {
		return nil, err
	}
	r := &image.Record{}
	if err := json.Unmarshal(text, r); err != nil {
		return nil, fmt.Errorf("%s: %w", s.path(at), err)
	}
	if r.Format > task.Format {
		return nil, &Newer{r.Format}
	}
	if r.Name != name { // Somebody copied or renamed it, and it proves nothing about this one.
		return nil, fmt.Errorf("%s is about %q", s.path(at), r.Name)
	}
	return r, nil
}

// Images reads the records of all images, by name.
func (s *Store) Images() (map[string]*image.Record, error) {
	found, err := os.ReadDir(s.path("images"))
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return nil, err
	}
	all := map[string]*image.Record{}
	for _, f := range found {
		name, ok := strings.CutSuffix(f.Name(), ".json")
		if !ok || strings.HasPrefix(name, ".") { // One that was being written when the machine went down.
			continue
		}
		if all[name], err = s.Image(name); err != nil {
			return nil, err
		}
	}
	return all, nil
}

// Alone keeps other processes from working at an image. It returns ErrHeld when one does.
func (s *Store) Alone(name string) (*Lock, error) {
	if _, err := file(name); err != nil {
		return nil, err
	}
	return s.hold(filepath.Join("images", name+".lock"), false)
}

// Around brackets something that several processes need at the same time, such as a
// tunnel: the first one opens it, and the last one closes it.
type Around struct {
	s     *Store
	in    *Lock // Shared, while it is needed.
	close func() error
}

// Enter opens it with open, unless another process has it open. What a process that
// died has left open is closed first.
func (s *Store) Enter(open, shut func() error) (*Around, error) {
	door, err := s.hold("around.door", true) // Nobody comes or goes meanwhile.
	if err != nil {
		return nil, err
	}
	defer door.Release()
	mark := s.path("around.open")
	a := &Around{s: s, close: shut}
	alone, err := s.hold("around", false)
	switch {
	case err == nil:
		if _, err := os.Lstat(mark); err == nil {
			_ = shut() // It may have gone with whoever opened it.
		}
		// The mark is there before anything is open, so that it is closed whatever happens.
		if err := s.write("around.open", []byte("open\n")); err != nil {
			alone.Release()
			return nil, err
		}
		if err := open(); err != nil {
			_ = shut()
			_ = os.Remove(mark)
			alone.Release()
			return nil, err
		}
		a.in = alone
	case errors.Is(err, ErrHeld):
		f, err := os.OpenFile(s.path("around"), os.O_RDWR|unix.O_CLOEXEC, 0)
		if err != nil {
			return nil, err
		}
		a.in = &Lock{f}
	default:
		return nil, err
	}
	// From here on others can have it too.
	if err := unix.Flock(int(a.in.f.Fd()), unix.LOCK_SH); err != nil {
		a.in.Release()
		return nil, err
	}
	return a, nil
}

// Leave closes it, unless another process still needs it. It can be called again.
func (a *Around) Leave() error {
	if a == nil || a.in == nil {
		return nil
	}
	door, err := a.s.hold("around.door", true)
	if err != nil {
		return err
	}
	defer door.Release()
	a.in.Release()
	a.in = nil
	alone, err := a.s.hold("around", false)
	if errors.Is(err, ErrHeld) {
		return nil // The last one to leave does it.
	}
	if err != nil {
		return err
	}
	defer alone.Release()
	err = a.close()
	return errors.Join(err, os.Remove(a.s.path("around.open")))
}
