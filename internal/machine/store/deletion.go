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
	"time"

	"github.com/kanggu12/xcat-tower/internal/core/image"
	"github.com/kanggu12/xcat-tower/internal/core/task"
)

// Sole keeps other processes from deleting images. Two that go on with the same one
// would each ask xCAT for a name that the other one has just taken away, and xCAT makes
// the folder of another image from that. It returns ErrHeld when there is one.
func (s *Store) Sole() (*Lock, error) {
	for try := 0; ; try++ {
		l, err := s.hold("prune.lock", false)
		if !errors.Is(err, ErrHeld) || try == 20 {
			return l, err
		}
		time.Sleep(10 * time.Millisecond) // Pruning takes a share of it while it looks.
	}
}

// Pruning reports whether a process deletes images now.
func (s *Store) Pruning() (bool, error) { return s.busy("prune.lock") }

// Deleting reports whether an image is being deleted, or was left half gone. Whoever is to
// work with one writes down the task first and asks then. A deletion is written down
// first, and then the tasks are read, so that one of the two always sees the other.
func (s *Store) Deleting(name string) (bool, error) {
	d, err := s.Deletion(name)
	if err != nil || d == nil || !d.Gone.IsZero() {
		return false, err
	}
	if d.Half() {
		return true, nil
	}
	return s.Pruning() // Otherwise its process has ended before it did anything.
}

// deletion is where the record of one is.
func deletion(name string) (string, error) {
	at, err := file(name)
	return filepath.Join("deletions", filepath.Base(at)), err
}

// SaveDeletion writes down that an image is deleted.
func (s *Store) SaveDeletion(d *image.Deletion) error {
	at, err := deletion(d.Name)
	if err != nil {
		return err
	}
	d.Format = task.Format
	text, err := json.MarshalIndent(d, "", "  ")
	if err != nil {
		return err
	}
	return s.write(at, append(text, '\n'))
}

// DropDeletion takes that back, for an image that nothing was done to.
func (s *Store) DropDeletion(name string) error {
	at, err := deletion(name)
	if err != nil {
		return err
	}
	if err := os.Remove(s.path(at)); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	return settle(s.path("deletions"))
}

// Deletion returns what is kept about the deletion of an image, or nil.
func (s *Store) Deletion(name string) (*image.Deletion, error) {
	at, err := deletion(name)
	if err != nil {
		return nil, err
	}
	text, err := os.ReadFile(s.path(at))
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	d := &image.Deletion{}
	if err := json.Unmarshal(text, d); err != nil {
		return nil, fmt.Errorf("%s: %w", s.path(at), err)
	}
	if d.Format > task.Format {
		return nil, &Newer{d.Format}
	}
	if d.Name != name {
		return nil, fmt.Errorf("%s is about %q", s.path(at), d.Name)
	}
	return d, nil
}

// Deletions returns all of them, by the names of the images.
func (s *Store) Deletions() (map[string]*image.Deletion, error) {
	found, err := os.ReadDir(s.path("deletions"))
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return nil, err
	}
	all := map[string]*image.Deletion{}
	for _, f := range found {
		name, ok := strings.CutSuffix(f.Name(), ".json")
		if !ok || strings.HasPrefix(name, ".") {
			continue
		}
		d, err := s.Deletion(name)
		if err != nil {
			return nil, err
		}
		if d != nil {
			all[name] = d
		}
	}
	return all, nil
}
