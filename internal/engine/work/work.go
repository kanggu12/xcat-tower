//go:build linux

// Package work does tasks: in a process of their own, so that they outlive the
// terminal they were asked for in, and with a record from which another process can
// tell how far they came.
package work

import (
	"bytes"
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"slices"
	"time"

	"github.com/kanggu12/xcat-tower/internal/core/reason"
	"github.com/kanggu12/xcat-tower/internal/core/rollout"
	"github.com/kanggu12/xcat-tower/internal/core/task"
	"github.com/kanggu12/xcat-tower/internal/machine/run"
	"github.com/kanggu12/xcat-tower/internal/machine/store"
)

// Output is the file of a task with what the programs that it ran have said.
const Output = "output.log"

// Command is the word that has this program work at a task. It is not in the help:
// nobody has to type it.
const Command = "work"

// Given tells the process that it has the lock of its task already.
const Given = "given"

// Abort is what a task can be asked for.
const Abort = "abort"

// look is how often a running task looks for requests, and somebody who follows it
// for events.
const look = 500 * time.Millisecond

// Step is one part of a task.
type Step struct {
	Name string
	// Do does it. say keeps a short text about it in the record.
	Do func(ctx context.Context, say func(string) error) error
}

// Pass is an error of a step that those after it can do without, such as another image.
// They are done, and the task has failed in the end.
func Pass(why error) error { return &passed{why} }

type passed struct{ why error }

func (p *passed) Error() string { return p.why.Error() }
func (p *passed) Unwrap() error { return p.why }

// Stands is an error of a step that is not cut off, whoever asks for it. What it has come
// to is worth more than who wanted to stop it, and is what the record has.
func Stands(why error) error { return &standing{why} }

type standing struct{ why error }

func (s *standing) Error() string { return s.why.Error() }
func (s *standing) Unwrap() error { return s.why }

// Start writes a task down and starts the process that works at it. It returns when
// that process has it: a task that nobody works at must not look as if it had begun.
// nodes is what it does to nodes, or nil. ready is called in between, when the task has its
// number. It may be nil.
func Start(s *store.Store, p task.Plan, files map[string][]byte, nodes *rollout.Plan, env []string, ready func(task.Plan) error) (task.Plan, error) {
	p, lock, err := s.Begin(p, files, nodes)
	if err != nil {
		return p, err
	}
	defer lock.Release()
	if ready != nil {
		if err := ready(p); err != nil {
			return p, err
		}
	}
	return p, start(s, p.ID, lock, env)
}

// start starts a process for a task and gives it the lock. It returns when the process
// has written down that it has it.
func start(s *store.Store, id string, lock *store.Lock, env []string) error {
	before, err := s.Task(id)
	if err != nil {
		return err
	}
	out, err := os.OpenFile(s.Path(id, Output), os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return err
	}
	defer func() { _ = out.Close() }()
	self, err := os.Executable()
	if err != nil {
		return err
	}
	_, ended, err := run.Detach([]string{self, Command, id, Given}, env, out, lock.File())
	if err != nil {
		return err
	}
	for over := false; ; {
		now, err := s.Task(id)
		if err != nil || now.Owner > before.Owner {
			return err
		}
		if over { // It said why, but not in a record.
			said, _ := s.File(id, Output)
			return reason.New(reason.NotStarted, last(said))
		}
		select {
		case <-ended:
			over = true // What it wrote last can still be unread.
		case <-time.After(20 * time.Millisecond):
		}
	}
}

// Ask asks a task for something, and returns when the process that works at it has written
// down that it knows. Where there is none, or it ends without having seen it, another one
// is started.
func Ask(ctx context.Context, s *store.Store, id string, q store.Request, env []string) error {
	name, err := s.Ask(id, q)
	if err != nil {
		return err
	}
	for {
		t, err := s.Task(id)
		if err != nil {
			return err
		}
		events, err := s.Events(id)
		if err != nil {
			return err
		}
		switch {
		case slices.ContainsFunc(events, func(e task.Event) bool { return e.What == task.Asked && e.Request >= name }):
			return nil
		case !t.Alive(): // It came to its end just then.
			return store.ErrEnded
		case !t.Running:
			lock, err := s.Lock(id)
			if errors.Is(err, store.ErrHeld) { // Somebody else has started one.
				break
			}
			if err != nil {
				return err
			}
			err = start(s, id, lock, env) // One that finds the task at its end says so.
			lock.Release()
			if err != nil {
				return err
			}
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(look / 5):
		}
	}
}

// last is the last line of a text.
func last(text []byte) string {
	for len(text) > 0 && text[len(text)-1] == '\n' {
		text = text[:len(text)-1]
	}
	return string(text[bytes.LastIndexByte(text, '\n')+1:])
}

// Run does the steps of a task in this process, one after the other, and writes down
// how each went. A step that fails ends it, and so does a request to abort. The error
// is about the record: without one there is nothing to go on with.
func Run(ctx context.Context, r *store.Record, steps []Step) error {
	ctx, cancel := context.WithCancelCause(ctx)
	defer cancel(nil)
	add := make(chan func() error)    // The record is written by one goroutine only.
	result := make(chan error, 1)     // What the steps came to.
	broken := errors.New("no record") // The cause when writing failed.
	write := func(e task.Event) error {
		done := make(chan error, 1)
		add <- func() error { err := r.Add(e); done <- err; return err }
		return <-done
	}
	var bad error // The first thing that went wrong with the record.
	// asked reads what somebody asks for.
	asked := func() {
		all, _ := r.Requests() // Not to know it is no reason to stop.
		for _, q := range all {
			if err := r.Add(task.Event{What: task.Asked, About: q.What, By: q.By, Request: q.Name}); err != nil && bad == nil {
				bad = err
				cancel(broken)
			}
			if q.What == Abort {
				cancel(reason.New(reason.Aborted, q.By))
			}
		}
	}
	asked() // Before the first step: this process can have been started to be told.
	go func() {
		result <- func() error {
			var first error // Of those that the others can do without.
			for _, step := range steps {
				if err := ctx.Err(); err != nil {
					return stopped(ctx, err)
				}
				// First the line, then what it announces.
				if err := write(task.Event{What: task.Begins, Step: step.Name}); err != nil {
					return err
				}
				did := step.Do(ctx, func(text string) error {
					return write(task.Event{What: task.Says, Step: step.Name, About: text})
				})
				var pass *passed
				goes := errors.As(did, &pass)
				var stands *standing
				err := did
				if !errors.As(did, &stands) {
					err = stopped(ctx, did)
				}
				e := task.Event{What: task.Done, Step: step.Name}
				if err != nil {
					e.What = task.Failed
					e.Code, e.About = parts(err)
				}
				if bad := write(e); bad != nil {
					return bad
				}
				switch {
				case err == nil:
				case goes && ctx.Err() == nil:
					first = cmp.Or(first, err)
				default:
					return err
				}
			}
			return first
		}()
	}()

	tick := time.NewTicker(look)
	defer tick.Stop()
	for {
		select {
		case do := <-add:
			if err := do(); err != nil && bad == nil {
				bad = err
				cancel(broken)
			}
		case <-tick.C:
			asked()
		case err := <-result:
			if bad != nil {
				return bad
			}
			e := task.Event{What: task.Ended, Result: task.OK}
			if err != nil {
				e.Result = task.Broke
				e.Code, e.About = parts(err)
				if e.Code == reason.Aborted {
					e.Result = task.Stopped
				}
			}
			return r.Add(e)
		}
	}
}

// stopped puts who asked for it in the place of "was stopped", when somebody did.
func stopped(ctx context.Context, err error) error {
	var asked *reason.Reason
	if err != nil && errors.As(context.Cause(ctx), &asked) {
		return asked
	}
	if err != nil && ctx.Err() != nil { // The system goes down, or somebody ended the process.
		return reason.New(reason.Stopped, "")
	}
	return err
}

// parts is an error as the record keeps it.
func parts(err error) (code, about string) {
	var r *reason.Reason
	if errors.As(err, &r) {
		return r.Code, r.About
	}
	return reason.Other, err.Error()
}

// View is somebody who follows a task. Each part can be nil.
type View struct {
	Event  func(task.Event)
	Output io.Writer // Gets what the programs of the task say.
	Tick   func()    // Is called about twice a second.
}

// Follow shows a task from its beginning until it has ended or nobody works at it any
// more. It returns the task as it is then.
func Follow(ctx context.Context, s *store.Store, id string, v View) (*store.Task, error) {
	var from int64
	after := 0
	for {
		// First whether it runs, then its events: the other way round the last ones would
		// be missed.
		t, err := s.Task(id)
		if err != nil {
			return nil, err
		}
		events, err := s.Events(id)
		if err != nil {
			return nil, err
		}
		if v.Output != nil {
			if from, err = more(s.Path(id, Output), from, v.Output); err != nil && !errors.Is(err, fs.ErrNotExist) {
				return nil, err
			}
		}
		for _, e := range events {
			if e.Seq > after && v.Event != nil {
				v.Event(e)
			}
			after = max(after, e.Seq)
		}
		if v.Tick != nil {
			v.Tick()
		}
		if !t.Alive() || !t.Running {
			return t, nil
		}
		select {
		case <-ctx.Done():
			return t, ctx.Err()
		case <-time.After(look):
		}
	}
}

// more copies what a file has from a place on.
func more(name string, from int64, out io.Writer) (int64, error) {
	f, err := os.Open(name)
	if err != nil {
		return from, err
	}
	defer func() { _ = f.Close() }()
	if _, err := f.Seek(from, io.SeekStart); err != nil {
		return from, err
	}
	n, err := io.Copy(out, f)
	if err != nil {
		err = fmt.Errorf("%s: %w", name, err)
	}
	return from + n, err
}
