//go:build linux

package store

import (
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/kanggu12/xcat-tower/internal/core/task"
)

// gone is what the folder of a task is called while it is deleted. It is no task then.
const gone = ".old-"

// Trim deletes the records of tasks that ended before some time, and what the list of who
// did what has from before it. It keeps what something still goes by: the way back of each
// node, the task that has seen it run an image, and those that made the images there are.
//
// It looks at most once a day.
func (s *Store) Trim(before, now time.Time) error {
	l, err := s.hold("lock", true) // Nobody takes a task or adds a line meanwhile.
	if err != nil {
		return err
	}
	defer l.Release()
	if st, err := os.Lstat(s.path("trimmed")); err == nil && now.Sub(st.ModTime()).Abs() < 24*time.Hour {
		return nil
	}
	if err := s.trimTasks(before); err != nil {
		return err
	}
	if err := s.trimImages(before); err != nil {
		return err
	}
	if err := s.trimEntries(before); err != nil {
		return err
	}
	return s.write("trimmed", nil)
}

// trimImages takes what was in an image out of the record of one that is long gone. That it
// was made, when, by whom and from what stays.
func (s *Store) trimImages(before time.Time) error {
	made, err := s.Images()
	if err != nil {
		return err
	}
	deleted, err := s.Deletions()
	if err != nil {
		return err
	}
	for name, r := range made {
		d := deleted[name]
		if d == nil || d.Gone.IsZero() || !d.Gone.Before(before) || r.Packages == nil && r.Lists == nil && r.Attrs == nil {
			continue
		}
		r.Packages, r.Lists, r.Attrs = nil, nil, nil
		if err := s.SaveImage(r); err != nil {
			return err
		}
	}
	return nil
}

func (s *Store) trimTasks(before time.Time) error {
	// Some process before this one can have been killed in the middle.
	left, err := filepath.Glob(s.path("tasks", gone+"*"))
	if err != nil {
		return err
	}
	for _, dir := range left {
		if err := empty(dir); err != nil {
			return err
		}
	}
	ids, err := s.ids()
	if err != nil || len(ids) == 0 {
		return err
	}
	var old []string
	for _, id := range ids[:len(ids)-1] { // The next task gets the number after the last one.
		is, err := s.old(id, before)
		if err != nil {
			return err
		}
		if is {
			old = append(old, id)
		}
	}
	if len(old) == 0 {
		return nil
	}
	needed, err := s.needed()
	if err != nil {
		return err
	}
	for _, id := range old {
		if needed[id] {
			continue
		}
		if err := s.drop(id); err != nil {
			return err
		}
	}
	return settle(s.path("tasks"))
}

// old reports whether a task ended before some time. One that has not ended never is.
func (s *Store) old(id string, before time.Time) (bool, error) {
	over, err := s.ended(id)
	if err != nil || !over {
		return false, err
	}
	events, err := s.Events(id)
	if err != nil {
		return false, err
	}
	last := events[len(events)-1]
	return last.What == task.Ended && last.At.Before(before), nil
}

// needed are the tasks that something still goes by.
func (s *Store) needed() (map[string]bool, error) {
	all := map[string]bool{}
	past, err := s.Past()
	if err != nil {
		return nil, err
	}
	for _, p := range past {
		all[p.Task], all[p.By] = true, true
	}
	made, err := s.Images()
	if err != nil {
		return nil, err
	}
	deleted, err := s.Deletions()
	if err != nil {
		return nil, err
	}
	for name, r := range made {
		if d := deleted[name]; d == nil || d.Gone.IsZero() {
			all[r.Task] = true
		}
	}
	return all, nil
}

// drop deletes the records of a task. From the first moment on they are none: half of
// them would look like a task that never ended.
func (s *Store) drop(id string) error {
	lock, err := s.hold(filepath.Join("tasks", id, "lock"), false)
	if errors.Is(err, ErrHeld) {
		return nil // Somebody looks at it. There is another day.
	}
	if err != nil {
		return err
	}
	defer lock.Release()
	to := s.path("tasks", gone+id)
	if err := os.Rename(s.path("tasks", id), to); err != nil {
		return err
	}
	// On NFS a file that is deleted while it is open stays, by another name, and the folder
	// could not go. Nobody can take it for a task any more.
	lock.Release()
	return empty(to)
}

// empty deletes the folder of a task with its files. A task has one folder with files in
// it, for requests, and no other. What else is there was put there by somebody, and stays:
// the folder that it is in cannot be deleted then, which is an error.
func empty(dir string) error {
	for _, in := range []string{filepath.Join(dir, "requests"), dir} {
		found, err := os.ReadDir(in)
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			return err
		}
		for _, f := range found {
			if f.IsDir() {
				continue
			}
			if err := os.Remove(filepath.Join(in, f.Name())); err != nil {
				return err
			}
		}
		if err := os.Remove(in); err != nil {
			return err
		}
	}
	return nil
}

// trimEntries takes old lines out of the list of who did what.
func (s *Store) trimEntries(before time.Time) error {
	text, err := os.ReadFile(s.path("audit.jsonl"))
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	from := 0
	for line := range strings.Lines(string(text)) { // They are in the order of their times.
		var e Entry
		// A line that cannot be read stays: Entries says what is wrong with it.
		if json.Unmarshal([]byte(line), &e) != nil || !e.At.Before(before) {
			break
		}
		from += len(line)
	}
	if from == 0 {
		return nil
	}
	return s.write("audit.jsonl", text[from:])
}
