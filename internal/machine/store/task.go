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
	"strconv"
	"strings"
	"time"

	"golang.org/x/sys/unix"

	"github.com/kanggu12/xcat-tower/internal/core/rollout"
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
	p, lock, err := s.Begin(p, files, nil)
	if err == nil {
		lock.Release()
	}
	return p, err
}

// Begin is New for a task that a process is about to be started for. It has the lock of
// the task already, to be given to that process: there is no moment then in which nobody
// is at the task, and another one could take its nodes. nodes is what is done to nodes,
// and nil for a task that does nothing to any. It returns Taken when others have them.
func (s *Store) Begin(p task.Plan, files map[string][]byte, nodes *rollout.Plan) (task.Plan, *Lock, error) {
	l, err := s.hold("lock", true)
	if err != nil {
		return p, nil, err
	}
	defer l.Release()
	if nodes != nil {
		if err := s.free(nodes); err != nil {
			return p, nil, err
		}
	}
	p, err = s.plan(p, files, nodes)
	if err != nil {
		return p, nil, err
	}
	lock, err := s.lock(p.ID)
	return p, lock, err
}

// plan writes a new task down.
func (s *Store) plan(p task.Plan, files map[string][]byte, nodes *rollout.Plan) (task.Plan, error) {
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
	if nodes != nil {
		nodes.Task = p.ID
		text, err := json.Marshal(nodes) // For thousands of nodes, on one line.
		if err != nil {
			return p, err
		}
		if err := s.write(filepath.Join(at, nodesFile), append(text, '\n')); err != nil {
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

// Unended returns the tasks that have not ended, the first one first. It does not read
// those that have, of which there are many more.
func (s *Store) Unended() ([]*Task, error) {
	ids, err := s.ids()
	if err != nil {
		return nil, err
	}
	var all []*Task
	for _, id := range ids {
		over, err := s.ended(id)
		if err != nil {
			return nil, err
		}
		if over {
			continue
		}
		t, err := s.Task(id)
		if errors.Is(err, fs.ErrNotExist) { // It never got its plan.
			continue
		}
		if err != nil {
			return nil, err
		}
		if t.Alive() { // It can have ended just now.
			all = append(all, t)
		}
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
	if len(events) == 0 { // Its records can have been deleted since the plan was read.
		if _, err := os.Lstat(s.path(at, "plan.json")); err != nil {
			return nil, err
		}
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
	// Others are the nodes that other tasks have for themselves, when this one does
	// something to nodes. From here on they do not get those of this task.
	Others map[string]Hold
	Now    func() time.Time

	s    *Store
	id   string
	lock *Lock
	out  *lines
	seq  int
	seen string // The last request that the task knows of.
	// began is the event with which this process took the task.
	began task.Event
}

// lock takes the lock that a process has as long as it works at a task.
func (s *Store) lock(id string) (*Lock, error) {
	// Whoever looks at the task has the lock for a moment. Only a process that works at
	// it keeps it.
	var lock *Lock
	var err error
	for range 40 {
		if lock, err = s.hold(filepath.Join("tasks", id, "lock"), false); !errors.Is(err, ErrHeld) {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	return lock, err
}

// Lock takes the lock of a task for a process that is about to be started for it. It
// returns ErrHeld when there is one already.
func (s *Store) Lock(id string) (*Lock, error) {
	if _, err := s.Task(id); err != nil { // No lock is made for a task that is not there.
		return nil, err
	}
	return s.lock(id)
}

// Take makes this process the one that works at a task. It returns ErrHeld when
// another one does, and ErrEnded when there is nothing left to work at.
func (s *Store) Take(id string) (*Record, error) {
	lock, err := s.lock(id)
	if err != nil {
		return nil, err
	}
	return s.take(id, lock)
}

// Receive is Take for a process that was given the lock of the task as an open file by
// the one that started it.
func (s *Store) Receive(id string, given *os.File) (*Record, error) {
	unix.CloseOnExec(int(given.Fd())) // Or every program that is run would keep it.
	st, err := given.Stat()
	if err != nil {
		return nil, err
	}
	is, err := os.Stat(s.path("tasks", id, "lock"))
	if err != nil {
		return nil, err
	}
	if !os.SameFile(st, is) {
		return nil, fmt.Errorf("%s is not the lock of %s", given.Name(), id)
	}
	// It is this process's already. When it is not, somebody else has it.
	if err := unix.Flock(int(given.Fd()), unix.LOCK_EX|unix.LOCK_NB); err != nil {
		return nil, ErrHeld
	}
	return s.take(id, &Lock{given})
}

// ErrEnded is returned for a task to which nothing can happen any more.
var ErrEnded = errors.New("the task has ended")

func (s *Store) take(id string, lock *Lock) (r *Record, err error) {
	at := filepath.Join("tasks", id)
	r = &Record{s: s, id: id, lock: lock, Now: time.Now}
	defer func() {
		if err != nil {
			lock.Release()
			r = nil
		}
	}()
	// Nobody takes nodes while it is looked at who has which.
	all, err := s.hold("lock", true)
	if err != nil {
		return r, err
	}
	defer all.Release()
	events, err := s.Events(id)
	if err != nil {
		return r, err
	}
	for _, e := range events {
		if r.seq = e.Seq; e.What == task.Asked {
			r.seen = e.Request
		}
		if e.What == task.Ended {
			return r, ErrEnded
		}
	}
	switch _, err := os.Lstat(s.path(at, nodesFile)); {
	case err == nil:
		if r.Others, err = s.Holds(id); err != nil {
			return r, err
		}
	case !errors.Is(err, fs.ErrNotExist):
		return r, err
	}
	if r.out, err = s.appendTo(filepath.Join(at, "events.jsonl")); err != nil {
		return r, err
	}
	if r.began, err = r.Put(task.Event{What: task.Started, Owner: task.Fold(events).Owner + 1}); err != nil {
		r.out.close()
		return r, err
	}
	return r, nil
}

// Add writes an event down. When that fails, what the event announces must not be
// done.
func (r *Record) Add(e task.Event) error {
	_, err := r.Put(e)
	return err
}

// Put is Add, and returns the event with its number and its time. What is written down is what
// the clock said. What is returned also knows how long ago that was, when somebody sets the
// clock back later: UTC takes that from a time.
func (r *Record) Put(e task.Event) (task.Event, error) {
	now := r.Now()
	r.seq++
	e.Seq, e.At = r.seq, now.UTC()
	if err := r.out.add(e); err != nil {
		r.seq--
		return e, err
	}
	e.At = now
	return e, nil
}

// Events returns all that is written down about the task.
func (r *Record) Events() ([]task.Event, error) {
	all, err := r.s.Events(r.id)
	for i := range all {
		// Those from before are told by how long that was before this process took the task, so
		// that they are as far back whatever the clock is set to meanwhile.
		if all[i].Seq <= r.began.Seq {
			all[i].At = r.began.At.Add(all[i].At.Sub(r.began.At))
		}
	}
	return all, err
}

// Close ends the work of this process at the task.
func (r *Record) Close() {
	r.out.close()
	r.lock.Release()
}

// Request is something that somebody asks a task for.
type Request struct {
	What  string    `json:"what"` // "abort".
	By    string    `json:"by"`
	At    time.Time `json:"at"`
	Nodes []string  `json:"nodes,omitempty"` // Those whose jobs may be ended.
	Name  string    `json:"-"`               // Its file, by which the record says that the task knows of it.
}

// Ask leaves a request where the process that works at a task finds it, and returns the
// name that it has there.
func (s *Store) Ask(id string, r Request) (string, error) {
	text, err := json.Marshal(r)
	if err != nil {
		return "", err
	}
	l, err := s.hold("lock", true) // One after the other, from every terminal.
	if err != nil {
		return "", err
	}
	defer l.Release()
	at := filepath.Join("tasks", id, "requests")
	found, err := os.ReadDir(s.path(at))
	if err != nil {
		return "", err
	}
	// They are read in the order of their names. One that sorts before another that the
	// task knows of would never be, and a clock can go back.
	last := ""
	for _, f := range found {
		if !strings.HasPrefix(f.Name(), ".") {
			last = max(last, f.Name())
		}
	}
	number, _, _ := strings.Cut(last, "-")
	before, _ := strconv.ParseInt(number, 10, 64) // None is 0.
	name := fmt.Sprintf("%020d-%s", max(before+1, r.At.UnixNano()), r.What)
	return name, s.write(filepath.Join(at, name), append(text, '\n'))
}

// Requests returns those that have come since it was last called, or since the last one
// that the record has: what somebody asked of the process before is not asked for again.
func (r *Record) Requests() ([]Request, error) {
	at := filepath.Join("tasks", r.id, "requests")
	found, err := os.ReadDir(r.s.path(at)) // By name.
	if err != nil {
		return nil, err
	}
	var all []Request
	for _, f := range found {
		if f.Name() <= r.seen || strings.HasPrefix(f.Name(), ".") {
			continue
		}
		text, err := os.ReadFile(r.s.path(at, f.Name()))
		if err != nil {
			return all, err
		}
		q := Request{Name: f.Name()}
		if err := json.Unmarshal(text, &q); err != nil {
			return all, fmt.Errorf("%s: %w", f.Name(), err)
		}
		all, r.seen = append(all, q), f.Name()
	}
	return all, nil
}
