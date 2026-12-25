//go:build linux

// Package survey looks at a whole cluster for what somebody should know of.
package survey

import (
	"cmp"
	"context"
	"errors"
	"path"
	"strconv"
	"time"

	"github.com/kanggu12/xcat-tower/internal/core/fact"
	"github.com/kanggu12/xcat-tower/internal/core/reason"
	"github.com/kanggu12/xcat-tower/internal/core/rollout"
	"github.com/kanggu12/xcat-tower/internal/core/state"
	"github.com/kanggu12/xcat-tower/internal/core/task"
	"github.com/kanggu12/xcat-tower/internal/core/watch"
	"github.com/kanggu12/xcat-tower/internal/engine/doctor"
	"github.com/kanggu12/xcat-tower/internal/engine/look"
	"github.com/kanggu12/xcat-tower/internal/machine/store"
)

// Source is what a survey reads: the cluster, and how full its disk is.
type Source interface {
	look.Source
	Free(dir string) (int64, error)
}

// Records are the tasks.
type Records interface {
	Unended() ([]*store.Task, error)
	Task(id string) (*store.Task, error)
	Holds(but string) (map[string]store.Hold, error)
}

// Seen is what was found at one time.
type Seen struct {
	At    time.Time
	View  *look.View // nil: xCAT did not tell anything.
	Err   error      // Why.
	Tasks []*store.Task
	Found []watch.Finding

	Folder  string // Where the images are,
	Free    int64  // and how much room is there.
	FreeErr error

	held map[string]store.Hold
}

// starting is how long a node may be on its way. A machine with a lot of memory tests that
// for half an hour, and one that starts again and again looks the same at each look.
const starting = time.Hour

// Look surveys the cluster. That xCAT does not answer is something that is found. An error
// is only about the records, or about being stopped. back is false where the site itself
// gives nodes back to the scheduler.
func Look(ctx context.Context, src Source, records Records, back bool, now func() time.Time) (*Seen, error) {
	s := &Seen{}
	// What a task does to its nodes is read before the nodes are. One that ends meanwhile
	// has them for one look more, and one that begins is seen at the next one.
	var err error
	if s.held, err = records.Holds(""); err != nil {
		return nil, err
	}
	s.View, s.Err = look.Look(ctx, src, look.Options{})
	if ctx.Err() != nil {
		return nil, reason.New(reason.Stopped, "")
	}
	if s.Err == nil {
		var site map[string]string
		if site, s.FreeErr = src.Site(ctx); s.FreeErr == nil {
			s.Folder = path.Clean(cmp.Or(site["installdir"], "/install"))
			s.Free, s.FreeErr = src.Free(s.Folder)
		}
	} else {
		s.FreeErr = s.Err
	}
	if s.Tasks, err = records.Unended(); err != nil {
		return nil, err
	}
	s.At = now()

	add := func(what, name, is string, why error) {
		f := watch.Finding{What: what, Name: name, State: is}
		if what == watch.Node && is == state.Booting.String() {
			f.Wait = starting
		}
		var r *reason.Reason
		if errors.As(why, &r) {
			f.Code, f.About = r.Code, r.About
		} else if why != nil {
			f.Code, f.About = reason.Other, why.Error()
		}
		s.Found = append(s.Found, f)
	}
	if s.Err != nil {
		add(watch.Read, "xcat", "", s.Err)
	} else {
		if s.View.QueueErr != nil {
			add(watch.Read, cmp.Or(s.View.Scheduler, "scheduler"), "", s.View.QueueErr)
		}
		if s.FreeErr != nil {
			add(watch.Read, s.Folder, "", s.FreeErr)
		} else if s.Free < doctor.Room {
			add(watch.Room, s.Folder, "", reason.New(reason.LowRoom, strconv.FormatInt(s.Free, 10)))
		}
		if err := s.nodes(records, back, add); err != nil {
			return nil, err
		}
	}
	for _, t := range s.Tasks {
		if is := stands(t); is != "" {
			add(watch.Task, t.ID, is, t.Err)
		}
	}
	return s, nil
}

// nodes adds the nodes that somebody should look at.
func (s *Seen) nodes(records Records, back bool, add func(what, name, state string, why error)) error {
	tasks := map[string]*store.Task{} // Those that have left nodes out of the scheduler.
	for _, n := range s.View.Nodes {
		if s.busy(n.Name) {
			continue // Whoever works at it looks after it.
		}
		q, listed := n.Queue.Get()
		if why := q.Alone(); listed && why != "" && n.Running.Known() { // One that is silent is found for that.
			add(watch.Out, n.Name, "", reason.New(reason.SlurmOut, why))
		}
		out, off := q.Marked(), false
		if _, held := s.held[n.Name]; out != "" && !held {
			if _, ok := tasks[out]; !ok {
				t, err := records.Task(out)
				if err != nil { // It was so long ago that there is no record of it.
					t = &store.Task{}
				}
				tasks[out] = t
			}
			off = tasks[out].Kind == task.PowerOff && !n.Running.Known() && !fact.Is(n.Power, true)
			if back && !off && n.State != state.Off && n.State != state.Unknown {
				add(watch.Out, n.Name, "", reason.New(reason.LeftOut, out))
			}
		}
		switch {
		case off: // It was switched off, and has no BMC that would say otherwise.
		case n.State == state.Booting:
			add(watch.Node, n.Name, n.State.String(), reason.New(reason.LongStart, ""))
		case !n.NeedsLook():
		case n.Blind && !n.State.NeedsLook():
			add(watch.Node, n.Name, watch.Unknown, n.Why)
		default:
			add(watch.Node, n.Name, n.State.String(), n.Why)
		}
	}
	return nil
}

// busy reports whether a process works at a node just now.
func (s *Seen) busy(node string) bool {
	h, ok := s.held[node]
	return ok && h.Task.Running
}

// Unsure reports whether this survey says nothing about something that was found before.
func (s *Seen) Unsure(f watch.Finding) bool {
	switch f.What {
	case watch.Read: // What comes after a question that failed was not asked.
		return s.Err != nil && f.Name != "xcat"
	case watch.Node:
		return s.Err != nil || s.busy(f.Name)
	case watch.Out:
		return s.Err != nil || s.View.QueueErr != nil || s.busy(f.Name) || s.lost(f.Name)
	case watch.Room:
		return s.FreeErr != nil
	}
	return false
}

// lost reports whether the scheduler has not told how a node is.
func (s *Seen) lost(node string) bool {
	for _, n := range s.View.Nodes {
		if n.Name == node {
			return n.Queue.Why() != nil // That it does not have the node is an answer.
		}
	}
	return false
}

// stands is how a task stands that does not go on by itself, or "".
func stands(t *store.Task) string {
	switch {
	case t.Running, !t.Alive():
		return ""
	case t.Phase == string(rollout.Paused):
		return "paused"
	case t.Phase == string(rollout.Resting):
		return "held"
	}
	return "cut-off"
}
