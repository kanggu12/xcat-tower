//go:build linux

package store

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"syscall"
	"time"

	"github.com/kanggu12/xcat-tower/internal/core/rollout"
	"github.com/kanggu12/xcat-tower/internal/core/task"
	"github.com/kanggu12/xcat-tower/internal/machine/run"
)

// nodesFile has what a task is to do to each of its nodes, and how they were before.
const nodesFile = "nodes.json"

// Nodes returns what a task is to do to nodes, or nil for one that does nothing to any.
func (s *Store) Nodes(id string) (*rollout.Plan, error) {
	text, err := s.File(id, nodesFile)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	p := &rollout.Plan{}
	if err := json.Unmarshal(text, p); err != nil {
		return nil, fmt.Errorf("%s: %w", s.Path(id, nodesFile), err)
	}
	return p, nil
}

// Hold is a node that a task has for itself.
type Hold struct {
	Task  *Task
	State rollout.State
}

// Holds returns who has each node that some task has for itself, but for those of one task.
// It is worked out from the records of the tasks. A list beside them would be wrong as
// soon as a process is killed between the two.
func (s *Store) Holds(but string) (map[string]Hold, error) {
	ids, err := s.ids()
	if err != nil {
		return nil, err
	}
	all := map[string]Hold{}
	for _, id := range ids {
		if id == but {
			continue
		}
		// Most tasks have ended long ago, and the last line says so.
		if over, err := s.ended(id); err != nil || over {
			if err != nil {
				return nil, err
			}
			continue
		}
		p, err := s.Nodes(id)
		if err != nil {
			return nil, err
		}
		if p == nil {
			continue
		}
		t, err := s.Task(id)
		if errors.Is(err, fs.ErrNotExist) { // It never got its plan.
			continue
		}
		if err != nil {
			return nil, err
		}
		events, err := s.Events(id)
		if err != nil {
			return nil, err
		}
		for name, state := range rollout.Fold(p, events).Has(t.Running) {
			// Two have a node when one waits for it to be switched on, and the other does that.
			if other, ok := all[name]; !ok || !other.Task.Running {
				all[name] = Hold{t, state}
			}
		}
	}
	return all, nil
}

// Past is what the tasks from before say about a node.
type Past struct {
	Seen bool   // One of them has seen it run an image.
	By   string // The last one that has.
	// Of the last one that has given it another image, and has ended. Had is what it was
	// assigned until then, and Ran what it ran.
	Task, Had, Ran, RanID string
}

// Past returns that for every node that a task has ever done something to.
func (s *Store) Past() (map[string]Past, error) {
	ids, err := s.ids()
	if err != nil {
		return nil, err
	}
	all := map[string]Past{}
	for _, id := range slices.Backward(ids) {
		p, err := s.Nodes(id)
		if err != nil {
			return nil, err
		}
		if p == nil {
			continue
		}
		events, err := s.Events(id)
		if err != nil {
			return nil, err
		}
		r := rollout.Fold(p, events)
		for i := range p.Nodes {
			n := &p.Nodes[i]
			b := all[n.Name]
			// A new one ran nothing before, and has its image since.
			if !b.Seen && !n.Disk && (n.Ran != "" || n.To != "" && r.Nodes[n.Name].Right) {
				b.Seen, b.By = true, id
			}
			at := r.Nodes[n.Name].State
			if b.Task == "" && p.Assign && r.Result != "" && at.Final() && at != rollout.Skipped {
				b.Task, b.Had, b.Ran, b.RanID = id, n.Had, n.Ran, n.RanID
			}
			all[n.Name] = b
		}
	}
	return all, nil
}

// ended reports whether the last thing in the record of a task is that it has ended.
func (s *Store) ended(id string) (bool, error) {
	f, err := os.OpenFile(s.path("tasks", id, "events.jsonl"), os.O_RDONLY|syscall.O_NOFOLLOW, 0)
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	defer func() { _ = f.Close() }()
	end, err := (&lines{f}).whole()
	if err != nil || end == 0 {
		return false, err
	}
	// Such a line is short. One that does not fit is another one.
	text := make([]byte, min(end, 4096))
	if _, err := f.ReadAt(text, end-int64(len(text))); err != nil {
		return false, err
	}
	text = text[:len(text)-1] // Its own end.
	for i := len(text) - 1; i >= 0; i-- {
		if text[i] == '\n' {
			text = text[i+1:]
			break
		}
	}
	var e task.Event
	if json.Unmarshal(text, &e) != nil { // The first half of it is missing, or it is damaged, which Events says.
		return false, nil
	}
	return e.What == task.Ended, nil
}

// Taken is returned for nodes that other tasks have.
type Taken struct{ By map[string]Hold }

func (t *Taken) Error() string { return fmt.Sprintf("other tasks have %d of the nodes", len(t.By)) }

// free returns an error when another task has a node.
func (s *Store) free(p *rollout.Plan) error {
	by, err := s.Others(p)
	if err == nil && len(by) > 0 {
		return &Taken{by}
	}
	return err
}

// Others are those of a plan's nodes that it can not have now, and which task has each.
func (s *Store) Others(p *rollout.Plan) (map[string]Hold, error) {
	holds, err := s.Holds("")
	if err != nil {
		return nil, err
	}
	by := map[string]Hold{}
	for i := range p.Nodes {
		h, ok := holds[p.Nodes[i].Name]
		// A node that waits for somebody to switch it on can be switched on, which is what
		// it waits for. While a process is at the task, that one takes it from there.
		if !ok || h.State == rollout.Held && !h.Task.Running && !p.Assign {
			continue
		}
		by[p.Nodes[i].Name] = h
	}
	return by, nil
}

// Calls returns the file that every command gets that changes nodes: as long as one of them
// runs, it is locked, also after the process that called it was killed. So a process that
// takes over waits for them here before it looks at a node. waits is told what for.
func (r *Record) Calls(ctx context.Context, waits func(names []string)) (*os.File, error) {
	name := filepath.Join("tasks", r.id, "call.lock")
	for {
		l, err := r.s.hold(name, false)
		if err == nil {
			return l.f, nil
		}
		if !errors.Is(err, ErrHeld) {
			return nil, err
		}
		waits(run.Holding(r.s.path(name)))
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(time.Second):
		}
	}
}

// Touch is what a task did last to a node.
type Touch struct {
	Task  *Task
	State rollout.State
	Why   task.Why
	At    time.Time
}

// lately is how many tasks are looked through for the last one that had a node.
const lately = 100

// Touched returns the last task that had each of these nodes. A node that none of the last
// ones had is not in it.
func (s *Store) Touched(names []string) (map[string]Touch, error) {
	ids, err := s.ids()
	if err != nil {
		return nil, err
	}
	all := map[string]Touch{}
	for _, id := range slices.Backward(ids[max(0, len(ids)-lately):]) {
		if len(all) == len(names) {
			break
		}
		p, err := s.Nodes(id)
		if err != nil {
			return nil, err
		}
		if p == nil || !slices.ContainsFunc(p.Nodes, func(n rollout.Node) bool { return slices.Contains(names, n.Name) }) {
			continue
		}
		t, err := s.Task(id)
		if errors.Is(err, fs.ErrNotExist) { // It never got its plan.
			continue
		}
		if err != nil {
			return nil, err
		}
		events, err := s.Events(id)
		if err != nil {
			return nil, err
		}
		r := rollout.Fold(p, events)
		for _, n := range p.Nodes {
			at := r.Nodes[n.Name]
			if _, ok := all[n.Name]; !ok && slices.Contains(names, n.Name) && at.State != rollout.Skipped {
				all[n.Name] = Touch{Task: t, State: at.State, Why: at.Why, At: at.Since}
			}
		}
	}
	return all, nil
}
