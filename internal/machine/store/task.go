//go:build linux

package store

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/kanggu12/xcat-tower/internal/core/task"
)

// Task is one task as its records have it.
type Task struct {
	task.Plan
	task.State
	Running bool // A process is at it now.
}

// Alive reports whether something can still happen.
func (t *Task) Alive() bool { return t.Result == "" }

// New writes the plan of a task down, with the files that it works with, and returns
// it with its ID. A task without the last file, its plan, was never asked for.
func (s *Store) New(p task.Plan, files map[string][]byte) (task.Plan, error) {
	l, err := s.hold("lock", true)
	if err != nil {
		return p, err
	}
	defer l.Release()
	ids, err := s.ids()
	if err != nil {
		return p, err
	}
	last := 0
	if len(ids) > 0 {
		last = task.Number(ids[len(ids)-1])
	}
	p.Format, p.ID = task.Format, task.ID(last+1)
	at := filepath.Join("tasks", p.ID)
	if err := os.Mkdir(s.path(at), 0o700); err != nil {
		return p, err
	}
	if err := os.Mkdir(s.path(at, "requests"), 0o700); err != nil {
		return p, err
	}
	for name, text := range files {
		if err := s.write(filepath.Join(at, name), text); err != nil {
			return p, err
		}
	}
	text, err := json.MarshalIndent(p, "", "  ")
	if err != nil {
		return p, err
	}
	return p, errors.Join(s.write(filepath.Join(at, "plan.json"), append(text, '\n')), settle(s.path("tasks")))
}

// ids returns the folders of tasks in the order of their numbers.
func (s *Store) ids() ([]string, error) {
	found, err := os.ReadDir(s.path("tasks"))
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var ids []string
	for _, f := range found {
		if f.IsDir() && task.Number(f.Name()) > 0 {
			ids = append(ids, f.Name())
		}
	}
	slices.SortFunc(ids, func(a, b string) int { return task.Number(a) - task.Number(b) })
	return ids, nil
}

// Tasks returns every task, the last one first.
func (s *Store) Tasks() ([]*Task, error) {
	ids, err := s.ids()
	if err != nil {
		return nil, err
	}
	var all []*Task
	for _, id := range slices.Backward(ids) {
		t, err := s.Task(id)
		if errors.Is(err, fs.ErrNotExist) { // It is being written down right now, or never was.
			continue
		}
		if err != nil {
			return nil, err
		}
		all = append(all, t)
	}
	return all, nil
}

// Task reads one task.
func (s *Store) Task(id string) (*Task, error) {
	if task.Number(id) == 0 {
		return nil, fmt.Errorf("%s: %w", id, fs.ErrNotExist)
	}
	at := filepath.Join("tasks", id)
	text, err := os.ReadFile(s.path(at, "plan.json"))
	if err != nil {
		return nil, err
	}
	t := &Task{}
	if err := json.Unmarshal(text, &t.Plan); err != nil {
		return nil, fmt.Errorf("%s: %w", s.path(at, "plan.json"), err)
	}
	if t.Format > task.Format {
		return nil, &Newer{t.Format}
	}
	// The lock first: a process that ends in between has written its last event by
	// then. In the other order the task would look as if it had been cut off.
	if t.Running, err = s.busy(filepath.Join(at, "lock")); err != nil {
		return nil, err
	}
	events, err := s.Events(id)
	if err != nil {
		return nil, err
	}
	t.State = task.Fold(events)
	return t, nil
}

// Events returns what is written down about a task.
func (s *Store) Events(id string) ([]task.Event, error) {
	var all []task.Event
	err := s.read(filepath.Join("tasks", id, "events.jsonl"), func(line []byte) error {
		var e task.Event
		if err := json.Unmarshal(line, &e); err != nil {
			return err
		}
		all = append(all, e)
		return nil
	})
	return all, err
}

// File returns one of the files that a task was given.
func (s *Store) File(id, name string) ([]byte, error) { return os.ReadFile(s.path("tasks", id, name)) }

// Path is where a file of a task is.
func (s *Store) Path(id, name string) string { return s.path("tasks", id, name) }

// Record is the record of a task that this process works at.
type Record struct {
	s    *Store
	id   string
	lock *Lock
	out  *lines
	seq  int
	Now  func() time.Time
}

// Take makes this process the one that works at a task. It returns ErrHeld when
// another one does.
func (s *Store) Take(id string) (*Record, error) {
	at := filepath.Join("tasks", id)
	// Whoever looks at the task has the lock for a moment. Only a process that works at
	// it keeps it.
	var lock *Lock
	var err error
	for range 40 {
		if lock, err = s.hold(filepath.Join(at, "lock"), false); !errors.Is(err, ErrHeld) {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	if err != nil {
		return nil, err
	}
	r := &Record{s: s, id: id, lock: lock, Now: time.Now}
	events, err := s.Events(id)
	if err == nil {
		r.out, err = s.appendTo(filepath.Join(at, "events.jsonl"))
	}
	if err != nil {
		lock.Release()
		return nil, err
	}
	if n := len(events); n > 0 {
		r.seq = events[n-1].Seq
	}
	if err := r.Add(task.Event{What: task.Started, Owner: task.Fold(events).Owner + 1}); err != nil {
		r.Close()
		return nil, err
	}
	return r, nil
}

// Add writes an event down. When that fails, what the event announces must not be
// done.
func (r *Record) Add(e task.Event) error {
	r.seq++
	e.Seq, e.At = r.seq, r.Now().UTC()
	if err := r.out.add(e); err != nil {
		r.seq--
		return err
	}
	return nil
}

// Close ends the work of this process at the task.
func (r *Record) Close() {
	r.out.close()
	r.lock.Release()
}

// Request is something that somebody asks a task for.
type Request struct {
	What string    `json:"what"` // "abort".
	By   string    `json:"by"`
	At   time.Time `json:"at"`
}

// Ask leaves a request where the process that works at a task finds it.
func (s *Store) Ask(id string, r Request) error {
	text, err := json.Marshal(r)
	if err != nil {
		return err
	}
	// The name has the time, so that they are read in the order they came.
	return s.write(filepath.Join("tasks", id, "requests", fmt.Sprintf("%020d-%s", r.At.UnixNano(), r.What)), append(text, '\n'))
}

// Requests returns those that this process has not seen, given the name of the last
// one that it has, and the name of the last one now.
func (r *Record) Requests(seen string) ([]Request, string, error) {
	at := filepath.Join("tasks", r.id, "requests")
	found, err := os.ReadDir(r.s.path(at)) // By name.
	if err != nil {
		return nil, seen, err
	}
	var all []Request
	for _, f := range found {
		if f.Name() <= seen || strings.HasPrefix(f.Name(), ".") {
			continue
		}
		text, err := os.ReadFile(r.s.path(at, f.Name()))
		if err != nil {
			return nil, seen, err
		}
		var q Request
		if err := json.Unmarshal(text, &q); err != nil {
			return nil, seen, fmt.Errorf("%s: %w", f.Name(), err)
		}
		all, seen = append(all, q), f.Name()
	}
	return all, seen, nil
}
