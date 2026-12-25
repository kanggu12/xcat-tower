//go:build linux

package survey

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"strings"
	"testing"
	"time"

	"github.com/kanggu12/xcat-tower/internal/core/cluster"
	"github.com/kanggu12/xcat-tower/internal/core/fact"
	"github.com/kanggu12/xcat-tower/internal/core/queue"
	"github.com/kanggu12/xcat-tower/internal/core/reason"
	"github.com/kanggu12/xcat-tower/internal/core/rollout"
	"github.com/kanggu12/xcat-tower/internal/core/state"
	"github.com/kanggu12/xcat-tower/internal/core/task"
	"github.com/kanggu12/xcat-tower/internal/core/watch"
	"github.com/kanggu12/xcat-tower/internal/engine/demo"
	"github.com/kanggu12/xcat-tower/internal/engine/look"
	"github.com/kanggu12/xcat-tower/internal/machine/store"
)

// some is the demo with two of its nodes, which are well unless something is said here.
type some struct {
	*demo.Cluster
	down     error // xCAT does not answer.
	queue    error
	silent   map[string]bool
	on       map[string]bool // What its BMC says, where it has one.
	begun    map[string]bool // It has begun to start two minutes ago.
	unlisted map[string]bool // Slurm does not have it.
	queued   map[string]queue.Node
	free     int64
	freeFail error
}

func (s *some) Nodes(ctx context.Context) ([]cluster.Node, error) {
	all, _ := s.Cluster.Nodes(ctx)
	var two []cluster.Node
	for _, n := range all {
		if n.Name == "c001" || n.Name == "c002" {
			if s.begun[n.Name] {
				n.Status, n.StatusAt = "netbooting", time.Now().Add(-2*time.Minute)
			}
			two = append(two, n)
		}
	}
	return two, s.down
}

func (s *some) Running(ctx context.Context, names []string, heard func(map[string]fact.Of[state.Running])) map[string]fact.Of[state.Running] {
	all := s.Cluster.Running(ctx, names, heard)
	for n := range s.silent {
		all[n] = fact.Unknown[state.Running](reason.New(reason.SSH, "refused"))
	}
	return all
}

func (s *some) Power(context.Context, []cluster.Node) map[string]fact.Of[bool] {
	all := map[string]fact.Of[bool]{}
	for n, on := range s.on {
		all[n] = fact.Some(on)
	}
	return all
}

func (s *some) Queue(context.Context) (look.Queue, error) {
	q := look.Queue{Kind: "slurm", Name: func(n string) string { return n }, Nodes: map[string]queue.Node{}}
	for _, n := range []string{"c001", "c002"} {
		q.Nodes[n] = queue.Node{State: "IDLE", Jobs: fact.Some(0)}
		if is, ok := s.queued[n]; ok {
			q.Nodes[n] = is
		}
		if s.unlisted[n] {
			delete(q.Nodes, n)
		}
	}
	return q, s.queue
}

func (s *some) Free(string) (int64, error) { return s.free, s.freeFail }

// records are tasks by their names.
type records struct {
	tasks map[string]*store.Task
	held  map[string]store.Hold
}

func (r records) Unended() (all []*store.Task, _ error) {
	for _, id := range []string{"t1", "t2", "t3", "t4", "t5"} {
		if t := r.tasks[id]; t != nil && t.Alive() {
			all = append(all, t)
		}
	}
	return all, nil
}

func (r records) Task(id string) (*store.Task, error) {
	if t := r.tasks[id]; t != nil {
		return t, nil
	}
	return nil, fs.ErrNotExist
}

func (r records) Holds(string) (map[string]store.Hold, error) { return r.held, nil }

func made(kind, phase, result string, running bool) *store.Task {
	return &store.Task{Plan: task.Plan{Kind: kind}, State: task.State{Phase: phase, Result: result}, Running: running}
}

func TestLook(t *testing.T) {
	now := time.Date(2026, 12, 25, 9, 0, 0, 0, time.UTC)
	out := func(why string) queue.Node {
		return queue.Node{State: "IDLE+DRAIN", Reason: why, Jobs: fact.Some(0)}
	}
	mark := func(id string) map[string]queue.Node {
		return map[string]queue.Node{"c001": out(queue.Mark(id, "deploy"))}
	}
	deploy, off := made(task.Deploy, "", task.Broke, false), made(task.PowerOff, "", task.OK, false)
	paused := made(task.Deploy, string(rollout.Paused), "", false)
	going := made(task.Deploy, string(rollout.Window), "", true)
	for name, c := range map[string]struct {
		is     some
		r      records
		stays  bool // The site gives nodes back by itself.
		want   string
		unsure string // What this says nothing about.
	}{
		"all is well":                          {},
		"one is silent":                        {is: some{silent: map[string]bool{"c002": true}}, want: "node c002 no-answer ssh"},
		"somebody works at it":                 {is: some{silent: map[string]bool{"c002": true}}, r: records{held: map[string]store.Hold{"c002": {Task: going}}}, unsure: "node c002, out c002"},
		"its task is paused":                   {is: some{silent: map[string]bool{"c002": true}}, r: records{held: map[string]store.Hold{"c002": {Task: paused}}}, want: "node c002 no-answer ssh"},
		"a task has left it out":               {is: some{queued: mark("t1")}, r: records{tasks: map[string]*store.Task{"t1": deploy}}, want: "out c001  left-out"},
		"a task from long ago":                 {is: some{queued: mark("t1")}, want: "out c001  left-out"},
		"the task has it still":                {is: some{queued: mark("t1")}, r: records{tasks: map[string]*store.Task{"t1": paused}, held: map[string]store.Hold{"c001": {Task: paused}}}, want: "task t1 paused "},
		"the site gives it back":               {is: some{queued: mark("t1")}, r: records{tasks: map[string]*store.Task{"t1": deploy}}, stays: true},
		"it was switched off":                  {is: some{queued: mark("t1"), silent: map[string]bool{"c001": true}}, r: records{tasks: map[string]*store.Task{"t1": off}}},
		"switched off, and it is on":           {is: some{queued: mark("t1"), silent: map[string]bool{"c001": true}, on: map[string]bool{"c001": true}}, r: records{tasks: map[string]*store.Task{"t1": off}}, want: "out c001  left-out, node c001 no-answer ssh"},
		"it starts":                            {is: some{silent: map[string]bool{"c001": true}, begun: map[string]bool{"c001": true}}, want: "node c001 booting long-start"},
		"Slurm does not have it":               {is: some{unlisted: map[string]bool{"c001": true}}},
		"it was switched off, and somebody on": {is: some{queued: mark("t1")}, r: records{tasks: map[string]*store.Task{"t1": off}}, want: "out c001  left-out"},
		"Slurm has it down":                    {is: some{queued: map[string]queue.Node{"c001": {State: "DOWN", Reason: "Node unexpectedly rebooted", Jobs: fact.Some(0)}}}, want: "out c001  slurm-out"},
		"somebody keeps it out":                {is: some{queued: map[string]queue.Node{"c001": out("bad fan")}}},
		"it is silent, and so down":            {is: some{silent: map[string]bool{"c001": true}, queued: map[string]queue.Node{"c001": {State: "DOWN+NOT_RESPONDING"}}}, want: "node c001 no-answer ssh"},
		"xCAT is down":                         {is: some{down: errors.New("refused")}, want: "read xcat  error", unsure: "node c001, node c002, out c001, out c002, room /install, read slurm"},
		"Slurm is down":                        {is: some{queue: errors.New("refused")}, want: "read slurm  error", unsure: "out c001, out c002"},
		"little room":                          {is: some{free: 1 << 30}, want: "room /install  low-room"},
		"the room is not known":                {is: some{freeFail: errors.New("stale")}, want: "read /install  error", unsure: "room /install"},
		"tasks":                                {r: records{tasks: map[string]*store.Task{"t1": paused, "t2": going, "t3": deploy, "t4": made(task.Deploy, string(rollout.Resting), "", false), "t5": made(task.Build, "", "", false)}}, want: "task t1 paused , task t4 held , task t5 cut-off "},
	} {
		c.is.Cluster = demo.New(now, 200)
		if c.is.free == 0 {
			c.is.free = 100 << 30
		}
		for id, k := range c.r.tasks {
			k.ID = id
		}
		s, err := Look(t.Context(), &c.is, c.r, !c.stays, func() time.Time { return now })
		if err != nil {
			t.Fatal(err)
		}
		var all, unsure []string
		for _, f := range s.Found {
			all = append(all, fmt.Sprintf("%s %s %s %s", f.What, f.Name, f.State, f.Code))
		}
		if got := strings.Join(all, ", "); got != c.want {
			t.Errorf("%s: got %q, want %q", name, got, c.want)
		}
		for _, f := range []watch.Finding{{What: watch.Node, Name: "c001"}, {What: watch.Node, Name: "c002"}, {What: watch.Out, Name: "c001"}, {What: watch.Out, Name: "c002"},
			{What: watch.Room, Name: "/install"}, {What: watch.Task, Name: "t1"}, {What: watch.Read, Name: "xcat"}, {What: watch.Read, Name: "slurm"}} {
			if s.Unsure(f) {
				unsure = append(unsure, f.What+" "+f.Name)
			}
		}
		if got := strings.Join(unsure, ", "); got != c.unsure {
			t.Errorf("%s: unsure of %q, want %q", name, got, c.unsure)
		}
	}
}

func TestMetrics(t *testing.T) {
	now := time.Unix(1798145734, 0)
	is := some{Cluster: demo.New(now, 200), free: 5 << 30, silent: map[string]bool{"c002": true}}
	s, err := Look(t.Context(), &is, records{}, true, func() time.Time { return now })
	if err != nil {
		t.Fatal(err)
	}
	got := s.Metrics(s.Found)
	for _, line := range []string{"xcat_tower_up 1", "xcat_tower_read_timestamp_seconds 1798145734", `xcat_tower_nodes{state="match"} 1`, `xcat_tower_nodes{state="off"} 0`,
		`xcat_tower_needs_look{what="node",name="c002",state="no-answer",code="ssh"} 1`, `xcat_tower_images_free_bytes{folder="/install"} 5368709120`} {
		if !strings.Contains(got, line+"\n") {
			t.Errorf("no line %s in\n%s", line, got)
		}
	}
	if got := s.Metrics(nil); strings.Contains(got, "c002") { // Nobody is to look at it yet.
		t.Errorf("got\n%s", got)
	}
	is.down = errors.New("refused")
	if s, err = Look(t.Context(), &is, records{}, true, func() time.Time { return now }); err != nil {
		t.Fatal(err)
	}
	if got := s.Metrics(s.Found); !strings.Contains(got, "xcat_tower_up 0\n") || strings.Contains(got, "nodes") {
		t.Errorf("got\n%s", got)
	}
	if got := labels("a", "x\"y\\z\nw", "b", ""); got != `{a="x\"y\\z\nw"}` {
		t.Errorf("got %s", got)
	}
}
