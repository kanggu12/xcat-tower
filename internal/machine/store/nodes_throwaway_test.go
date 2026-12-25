//go:build linux && throwaway

package store

import (
	"context"
	"errors"
	"os"
	"slices"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/kanggu12/xcat-tower/internal/core/rollout"
	"github.com/kanggu12/xcat-tower/internal/core/task"
	"github.com/kanggu12/xcat-tower/internal/machine/run"
)

func nodes(assign bool, names ...string) *rollout.Plan {
	p := &rollout.Plan{Assign: assign, Boot: true}
	for _, n := range names {
		p.Nodes = append(p.Nodes, rollout.Node{Name: n, To: "a.1", Had: "a.0"})
	}
	return p
}

// ask writes down a task for some nodes, as if its process was about to start.
func ask(t *testing.T, s *Store, p *rollout.Plan) (string, *Lock) {
	t.Helper()
	k, lock, err := s.Begin(task.Plan{Kind: "deploy"}, nil, p)
	if err != nil {
		t.Fatal(err)
	}
	return k.ID, lock
}

// who is the tasks that have nodes: "n1:t1 n2:t1".
func who(t *testing.T, s *Store, but string) string {
	t.Helper()
	all, err := s.Holds(but)
	if err != nil {
		t.Fatal(err)
	}
	var list []string
	for n, h := range all {
		list = append(list, n+":"+h.Task.ID)
	}
	slices.Sort(list)
	return strings.Join(list, " ")
}

func add(t *testing.T, r *Record, events ...task.Event) {
	t.Helper()
	for _, e := range events {
		if err := r.Add(e); err != nil {
			t.Fatal(err)
		}
	}
}

func goes(to rollout.State, nodes ...string) task.Event {
	return task.Event{What: task.Goes, To: string(to), Nodes: nodes}
}

func TestATaskHasItsNodesForItself(t *testing.T) {
	s := open(t)
	begin(t, s) // An image that is made has no nodes.
	id, lock := ask(t, s, nodes(true, "n1", "n2", "n3", "n4"))
	defer lock.Release()
	if p, err := s.Nodes(id); err != nil || p.Task != id || len(p.Nodes) != 4 || p.Nodes[1].Had != "a.0" {
		t.Fatalf("%v, got %+v", err, p)
	}
	// Its process is not there yet, and it has them already.
	var taken *Taken
	if _, _, err := s.Begin(task.Plan{Kind: "deploy"}, nil, nodes(true, "n4", "n5")); !errors.As(err, &taken) ||
		len(taken.By) != 1 || taken.By["n4"].Task.ID != id || !taken.By["n4"].Task.Running {
		t.Fatalf("got %v", err)
	}
	if got, err := s.Tasks(); err != nil || len(got) != 2 {
		t.Errorf("%v, and %d tasks: the one that was refused is on record", err, len(got))
	}
	lock.Release()
	r, err := s.Take(id)
	if err != nil {
		t.Fatal(err)
	}
	add(t, r, goes(rollout.Draining, "n1", "n2"), goes(rollout.Ready, "n1"), goes(rollout.Held, "n3"))
	if got := who(t, s, ""); got != "n2:"+id+" n3:"+id+" n4:"+id {
		t.Errorf("while it works %s", got)
	}
	if got := who(t, s, id); got != "" {
		t.Errorf("besides it %s", got)
	}
	// It is at work, so it will see that n3 was switched on.
	if _, _, err := s.Begin(task.Plan{Kind: "power"}, nil, nodes(false, "n3")); !errors.As(err, &taken) {
		t.Errorf("got %v", err)
	}
	r.Close() // It was killed. Nothing was done to n4.
	if got := who(t, s, ""); got != "n2:"+id+" n3:"+id {
		t.Errorf("without a process %s", got)
	}
	if _, _, err := s.Begin(task.Plan{Kind: "deploy"}, nil, nodes(true, "n3")); !errors.As(err, &taken) {
		t.Errorf("got %v", err)
	}
	// What waits to be switched on can be switched on.
	for assign, want := range map[bool]int{false: 0, true: 1} {
		if by, err := s.Others(nodes(assign, "n3", "n4")); err != nil || len(by) != want {
			t.Errorf("assign %v: others have %+v, %v", assign, by, err)
		}
	}
	power, other := ask(t, s, nodes(false, "n3", "n4"))
	defer other.Release()

	r, err = s.Take(id)
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	if len(r.Others) != 2 || r.Others["n4"].State != rollout.Waiting || r.Others["n3"].Task.ID != power {
		t.Errorf("others have %+v", r.Others)
	}
	add(t, r, task.Event{What: task.Ended, Result: task.OK})
	if got := who(t, s, power); got != "" {
		t.Errorf("after its end %s", got)
	}
}

// Of those that want the same node at the same moment, one gets it.
func TestOneGetsTheNode(t *testing.T) {
	s := open(t)
	var all sync.WaitGroup
	var mu sync.Mutex
	got := 0
	for range 12 {
		all.Go(func() {
			_, lock, err := s.Begin(task.Plan{Kind: "deploy"}, nil, nodes(true, "n1"))
			var taken *Taken
			switch {
			case err == nil:
				mu.Lock()
				got++
				mu.Unlock()
				time.Sleep(200 * time.Millisecond)
				lock.Release()
			case !errors.As(err, &taken):
				t.Error(err)
			}
		})
	}
	all.Wait()
	if got == 0 || got > 1 && who(t, s, "") != "" {
		t.Errorf("%d got it", got)
	}
}

func TestATaskThatHasEndedIsNotTaken(t *testing.T) {
	s := open(t)
	id, lock := ask(t, s, nodes(true, "n1"))
	lock.Release()
	r, err := s.Take(id)
	if err != nil {
		t.Fatal(err)
	}
	add(t, r, task.Event{What: task.Ended, Result: task.OK, About: strings.Repeat("long ", 2000)})
	r.Close()
	if _, err := s.Take(id); !errors.Is(err, ErrEnded) {
		t.Errorf("got %v", err)
	}
	if got, err := s.Task(id); err != nil || got.Running || got.Owner != 1 {
		t.Errorf("%v, got %+v", err, got)
	}
	if got := who(t, s, ""); got != "" { // Its last line is longer than what is read of it at first.
		t.Errorf("it still has %s", got)
	}
}

// The lock of a task goes from the process that asks to the one that works.
func TestALockIsGivenOn(t *testing.T) {
	s := open(t)
	id, lock := ask(t, s, nodes(true, "n1"))
	other, theirs := ask(t, s, nodes(true, "n2"))
	defer theirs.Release()
	// As the other process has it: another number for the same open file.
	copied := func(l *Lock) *os.File {
		fd, err := syscall.Dup(int(l.File().Fd()))
		if err != nil {
			t.Fatal(err)
		}
		return os.NewFile(uintptr(fd), "given")
	}
	if _, err := s.Receive(id, copied(theirs)); err == nil {
		t.Error("it took the lock of " + other)
	}
	r, err := s.Receive(id, copied(lock))
	if err != nil {
		t.Fatal(err)
	}
	lock.Release()
	if got, err := s.Task(id); err != nil || !got.Running {
		t.Errorf("%v, got %+v", err, got)
	}
	r.Close()
	if got, err := s.Task(id); err != nil || got.Running {
		t.Errorf("%v, got %+v", err, got)
	}
}

// What was asked of the process before is not asked again, and a clock that was set back
// makes nobody's request come too early to be seen.
func TestRequestsAreReadOnce(t *testing.T) {
	s := open(t)
	id := begin(t, s)
	now := time.Now()
	for i, what := range []string{"pause", "resume", "abort"} {
		if _, err := s.Ask(id, Request{What: what, At: now.Add(-time.Duration(i) * time.Hour)}); err != nil {
			t.Fatal(err)
		}
		r, err := s.Take(id)
		if err != nil {
			t.Fatal(err)
		}
		got, err := r.Requests()
		if err != nil || len(got) != 1 || got[0].What != what {
			t.Errorf("%v, got %+v", err, got)
		}
		if i == 0 { // It was killed before it could write that down.
			r.Close()
			if r, err = s.Take(id); err != nil {
				t.Fatal(err)
			}
			if got, err = r.Requests(); err != nil || len(got) != 1 {
				t.Errorf("after that %v, got %+v", err, got)
			}
		}
		add(t, r, task.Event{What: task.Asked, About: what, Request: got[0].Name})
		r.Close()
	}
}

// A process that takes over waits for the commands of the one before.
func TestCallsOfTheProcessBefore(t *testing.T) {
	s := open(t)
	id := begin(t, s)
	r, err := s.Take(id)
	if err != nil {
		t.Fatal(err)
	}
	calls, err := r.Calls(t.Context(), func([]string) { t.Error("it waits for nobody") })
	if err != nil {
		t.Fatal(err)
	}
	if _, err := (run.Local{}).Run(t.Context(), run.Cmd{Args: []string{"/bin/sh", "-c", "sleep 2 >/dev/null 2>&1 &"}, Timeout: time.Minute, Keep: calls}); err != nil {
		t.Fatal(err)
	}
	_ = calls.Close() // The process is killed.
	r.Close()
	if r, err = s.Take(id); err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	var saw []string
	short, cancel := context.WithTimeout(t.Context(), 100*time.Millisecond)
	defer cancel()
	if _, err := r.Calls(short, func(names []string) { saw = names }); !errors.Is(err, context.DeadlineExceeded) || len(saw) != 1 || !strings.HasPrefix(saw[0], "sleep (") {
		t.Errorf("got %v, waiting for %v", err, saw)
	}
	calls, err = r.Calls(t.Context(), func([]string) {})
	if err != nil {
		t.Fatal(err)
	}
	_ = calls.Close()
}

// What a node had before is what the last task has found that has given it something else.
func TestWhatNodesHadBefore(t *testing.T) {
	s := open(t)
	do := func(p *rollout.Plan, events ...task.Event) {
		id, lock := ask(t, s, p)
		lock.Release()
		r, err := s.Take(id)
		if err != nil {
			t.Fatal(err)
		}
		defer r.Close()
		add(t, r, events...)
	}
	over := task.Event{What: task.Ended, Result: task.OK}
	p := nodes(true, "n1", "n2", "n3")
	p.Nodes[0].Ran, p.Nodes[0].RanID = "a.9", "id-9"
	do(p, goes(rollout.Ready, "n1", "n2"), goes(rollout.Skipped, "n3"), over)
	p = nodes(true, "n1", "n2")
	p.Nodes[1].Had, p.Nodes[1].Ran = "a.1", "a.1"
	do(p, goes(rollout.Skipped, "n1"), goes(rollout.Failed, "n2"), over)
	do(nodes(false, "n1"), goes(rollout.Ready, "n1"), over)    // It has only restarted it.
	do(nodes(true, "n2"), goes(rollout.Assigning, "n2"), over) // It was cut off.
	do(nodes(true, "n1", "n2"), goes(rollout.Assigning, "n1")) // And this one goes on.
	// New ones, of which one came up with its image and the other did not.
	do(nodes(true, "n4", "n5"), goes(rollout.Checking, "n4", "n5"), task.Event{What: task.Did, Verb: string(rollout.Prepare), Nodes: []string{"n4"}},
		goes(rollout.Failed, "n4", "n5"), over)
	// One that was only given its services back has not been looked at.
	do(nodes(true, "n6"), goes(rollout.Leaving, "n6"), goes(rollout.Mending, "n6"), task.Event{What: task.Did, Verb: string(rollout.Prepare), Nodes: []string{"n6"}},
		goes(rollout.Failed, "n6"), over)
	got, err := s.Past()
	if err != nil {
		t.Fatal(err)
	}
	for n, want := range map[string]Past{"n1": {true, "t1", "t1", "a.0", "a.9", "id-9"}, "n2": {true, "t2", "t2", "a.1", "a.1", ""}, "n3": {}, "n4": {true, "t6", "t6", "a.0", "", ""}, "n5": {false, "", "t6", "a.0", "", ""}, "n6": {false, "", "t7", "a.0", "", ""}} {
		if got[n] != want {
			t.Errorf("%s: got %+v, want %+v", n, got[n], want)
		}
	}
}
