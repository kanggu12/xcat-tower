//go:build linux

package demo

import (
	"context"
	"fmt"
	"io/fs"
	"slices"
	"strings"
	"time"

	"github.com/kanggu12/xcat-tower/internal/core/cluster"
	"github.com/kanggu12/xcat-tower/internal/core/fact"
	"github.com/kanggu12/xcat-tower/internal/core/image"
	"github.com/kanggu12/xcat-tower/internal/core/reason"
	"github.com/kanggu12/xcat-tower/internal/core/rollout"
	"github.com/kanggu12/xcat-tower/internal/core/state"
	"github.com/kanggu12/xcat-tower/internal/core/task"
	"github.com/kanggu12/xcat-tower/internal/engine/build"
	"github.com/kanggu12/xcat-tower/internal/engine/work"
	"github.com/kanggu12/xcat-tower/internal/machine/store"
)

// Records are the tasks of the demo and what is known about its images. One of the tasks is
// a deployment that goes on while somebody looks at it.
type Records struct {
	c      *Cluster
	clock  func() time.Time
	tasks  []recorded // The first one first.
	images map[string]*image.Record
}

// recorded is a task with everything that will ever be written down about it. What is still
// to come is left out of every answer.
type recorded struct {
	plan   task.Plan
	nodes  *rollout.Plan
	events []task.Event
	output string
}

// Records returns them, and has the deployment begin its way through the nodes.
func (c *Cluster) Records(clock func() time.Time) *Records {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.records != nil {
		return c.records
	}
	r := &Records{c: c, clock: clock, images: map[string]*image.Record{}}
	r.made("t31", c.Old, "", 612, 57, 0)
	r.made("t38", c.Before, "", 612, 58, 1)
	r.made("t40", c.GPUBefore, "", 731, 91, 1)
	r.made("t41", c.Last, "kernel update, lustre-client 2.16", 613, 61, 2)
	r.made("t42", c.GPU, "driver 580", 731, 94, 2)
	r.moved("t43", task.Assign, c.GPU, c.GPUBefore, 48*time.Hour, []string{"gpu08"}, "try the driver first")
	r.moved("t44", task.Deploy, c.Last, c.Before, 26*time.Hour, c.with(c.Last), "", c.lost...)
	r.moved("t45", task.Assign, c.GPU, c.GPUBefore, 20*time.Hour, []string{"gpu05", "gpu06", "gpu07"}, "")
	r.broke("t46", 5*time.Hour)
	r.rolls(c.Last, c.Before)
	c.records = r
	return r
}

// with are the nodes that are assigned an image.
func (c *Cluster) with(image string) []string {
	var all []string
	for _, n := range c.nodes {
		if n.Assigned == image {
			all = append(all, n.Name)
		}
	}
	return all
}

func (r *Records) add(k recorded, number, kind string, ago time.Duration, note string, images ...string) {
	k.plan.Format, k.plan.ID, k.plan.Kind, k.plan.At = task.Format, number, kind, r.c.now.Add(-ago)
	k.plan.By, k.plan.Host, k.plan.Images, k.plan.Note = "kim", "mn01", images, note
	for i := range k.events {
		k.events[i].Seq = i + 1
	}
	r.tasks = append(r.tasks, k)
}

// steps are the events of a task that goes through some, each with how long it took.
func steps(at time.Time, all ...any) []task.Event {
	events := []task.Event{{At: at, What: task.Started, Owner: 1}}
	for i := 0; i < len(all); i += 2 {
		name := all[i].(string)
		events = append(events, task.Event{At: at, What: task.Begins, Step: name})
		at = at.Add(all[i+1].(time.Duration))
		events = append(events, task.Event{At: at, What: task.Done, Step: name})
	}
	return events
}

// made is a build that went well, and the image that it made. step says how new its packages
// are.
func (r *Records) made(number, name, note string, packages int, tens int64, step int) {
	at := r.c.made(name)
	of := name[:strings.LastIndexByte(name, '.')]
	events := steps(at, build.Define, 3*time.Second, build.Generate, 4*time.Minute+21*time.Second, build.Pack, 71*time.Second, build.Check, 9*time.Second)
	end := events[len(events)-1].At
	r.add(recorded{events: append(events, task.Event{At: end, What: task.Ended, Result: task.OK})}, number, task.Build, r.c.now.Sub(at), note, name)
	r.images[name] = &image.Record{Format: 1, Name: name, Recipe: of, Kind: task.Build, Task: number, At: at, By: "kim", Note: note,
		Folder: folder(name), Whole: end, Checked: end, ID: id(name), Unpacked: tens * 100_000_000,
		Files: []image.File{{Name: "rootimg.cpio.gz", Size: 1_640_000_000, At: end}}}
	contents(r.images[name], packages, step)
}

// broke is a build that did not go well.
func (r *Records) broke(id string, ago time.Duration) {
	at := r.c.now.Add(-ago)
	name := compute + at.Format(".20060102-") + "1"
	events := steps(at, build.Define, 3*time.Second)
	at = events[len(events)-1].At
	events = append(events, task.Event{At: at, What: task.Begins, Step: build.Generate})
	at = at.Add(48 * time.Second)
	why := task.Event{At: at, Code: reason.Other, About: "Error: Unable to find a match: lustre-client-2.17"}
	failed, ended := why, why
	failed.What, failed.Step = task.Failed, build.Generate
	ended.What, ended.Result = task.Ended, task.Broke
	r.add(recorded{events: append(events, failed, ended), output: `Rocky Linux 9 - BaseOS                          6.1 MB/s | 2.4 MB     00:00
Rocky Linux 9 - AppStream                       9.8 MB/s | 8.3 MB     00:00
No match for argument: lustre-client-2.17
Error: Unable to find a match: lustre-client-2.17
yum invocation failed
`}, id, task.Build, ago, "", name)
}

// moved is a change of nodes that went well.
func (r *Records) moved(id, kind, image, before string, ago time.Duration, names []string, note string, lost ...string) {
	p := &rollout.Plan{Task: id, Assign: true, Fanout: 25}
	for _, n := range names {
		p.Nodes = append(p.Nodes, rollout.Node{Name: n, To: image, Had: before, Well: true, Stay: kind == task.Assign})
	}
	at := r.c.now.Add(-ago)
	end := at.Add(4 * time.Second)
	events := []task.Event{{At: at, What: task.Started, Owner: 1}, {At: at, What: task.Goes, To: string(rollout.Assigning), Nodes: names}}
	if kind == task.Deploy {
		p.Drain, p.Boot, p.Back, p.Canary = true, true, true, 1
		end = at.Add(68 * time.Minute)
	}
	well := slices.DeleteFunc(slices.Clone(names), func(n string) bool { return slices.Contains(lost, n) })
	events = append(events, task.Event{At: end, What: task.Goes, To: string(rollout.Ready), Nodes: well})
	result := task.OK
	if len(lost) > 0 {
		result = task.Broke
		events = append(events, task.Event{At: end, What: task.Goes, To: string(rollout.Failed), Nodes: lost, Code: reason.NotBack, About: "powering-on"})
	}
	events = append(events, task.Event{At: end, What: task.Ended, Result: result})
	k := recorded{nodes: p, events: events}
	k.plan.Nodes = len(names)
	r.add(k, id, kind, ago, note, image)
}

// scratch is what keeps one of the nodes from working.
const scratch = "filesystems: /scratch is not mounted"

// on is a node of the deployment that goes on, with when it comes to each of its states.
type on struct {
	drains, assigned, boots, back, ends time.Time
	fails                               bool
	image                               string
}

// rolls is that deployment. An eighth of the compute nodes still have the image from before.
func (r *Records) rolls(image, before string) {
	c := r.c
	var some []int
	for i := range c.nodes {
		if c.nodes[i].Groups[0] == "compute" {
			some = append(some, i)
		}
	}
	some = some[len(some)-max(1, len(some)/8):]
	const id, fanout, ahead = "t47", 6, 4
	p := &rollout.Plan{Task: id, Drain: true, Assign: true, Boot: true, Back: true, Canary: 1, Fanout: fanout, DrainAhead: ahead, StopAfter: 3, PerCall: 25,
		DrainWait: 24 * time.Hour, BootTimeout: 15 * time.Minute, PostTimeout: 10 * time.Minute}
	began := c.now.Add(-6*time.Minute - 40*time.Second)
	events := []task.Event{{At: began, What: task.Started, Owner: 1}}
	goes := func(at time.Time, to rollout.State, name string, why ...string) {
		e := task.Event{At: at, What: task.Goes, To: string(to), Nodes: []string{name}}
		if len(why) > 0 {
			e.Code, e.About = why[0], why[1]
		}
		events = append(events, e)
	}
	c.rolling = map[string]*on{}
	// free is when each place among those on their way is free again.
	var free [fanout]time.Time
	var window, end time.Time
	for k, i := range some {
		n := &c.nodes[i]
		n.Assigned, c.runs[n.Name], c.boots[n.Name] = before, running(before, c.now.Add(-26*time.Hour)), before
		p.Nodes = append(p.Nodes, rollout.Node{Name: n.Name, To: image, Had: before, Ran: before, Well: true, Busy: k%3 == 1})
		w := &on{image: image, fails: k == 9}
		place := 0
		if k == 0 { // It goes alone.
			w.drains, w.assigned = began.Add(time.Second), began.Add(2*time.Second)
		} else {
			for j := range free {
				if free[j].Before(free[place]) {
					place = j
				}
			}
			// Those with jobs are taken out of the scheduler some time before there is a place.
			w.drains = free[place].Add(-time.Duration(k%4) * 20 * time.Second)
			if w.drains.Before(window) {
				w.drains = window
			}
			w.assigned = free[place]
			if k%3 == 1 {
				w.assigned = w.assigned.Add(time.Duration(10+k*7%50) * time.Second)
			}
		}
		w.boots = w.assigned.Add(time.Duration(6+k%5) * time.Second)
		w.back = w.boots.Add(time.Duration(82+k*13%31) * time.Second)
		w.ends = w.back.Add(time.Duration(14+k*5%17) * time.Second)
		free[place] = w.ends
		c.rolling[n.Name] = w
		goes(w.drains, rollout.Draining, n.Name)
		goes(w.assigned, rollout.Assigning, n.Name)
		goes(w.boots, rollout.Booting, n.Name)
		goes(w.back, rollout.Checking, n.Name)
		if w.fails {
			goes(w.ends, rollout.Failed, n.Name, reason.NotReady, scratch)
		} else {
			goes(w.ends, rollout.Ready, n.Name)
		}
		if k == 0 {
			window = w.ends.Add(time.Second)
			events = append(events, task.Event{At: window, What: task.Turns, To: string(rollout.Window)})
			for j := range free {
				free[j] = window
			}
		}
		if w.ends.After(end) {
			end = w.ends
		}
	}
	result := task.OK
	if len(some) > 9 {
		result = task.Broke
	}
	events = append(events, task.Event{At: end.Add(time.Second), What: task.Ended, Result: result})
	slices.SortStableFunc(events, func(a, b task.Event) int { return a.At.Compare(b.At) })
	k := recorded{nodes: p, events: events}
	k.plan.Nodes = len(p.Nodes)
	r.add(k, id, task.Deploy, c.now.Sub(began), "", image)
	c.clock = r.clock
}

// moves has the nodes of the deployment be as far as they are by now.
func (c *Cluster) moves() {
	if c.rolling == nil {
		return
	}
	now := c.clock()
	for i := range c.nodes {
		n := &c.nodes[i]
		w := c.rolling[n.Name]
		if w == nil {
			continue
		}
		if !now.Before(w.assigned) {
			n.Assigned, c.boots[n.Name] = w.image, w.image
		}
		switch {
		case now.Before(w.boots):
		case now.Before(w.back):
			n.Status, n.StatusAt = "netbooting", w.boots
			c.runs[n.Name] = fact.Unknown[state.Running](reason.New(reason.SSH, "Connection refused"))
		default:
			n.Status, n.StatusAt = "booted", w.back
			c.runs[n.Name] = running(w.image, w.back.Add(-20*time.Second))
		}
	}
}

// now is a task as it is by now.
func (r *Records) now(k recorded) *store.Task {
	t := &store.Task{Plan: k.plan}
	t.State = task.Fold(r.until(k))
	t.Running = t.Result == ""
	return t
}

// until are the events of a task until now.
func (r *Records) until(k recorded) []task.Event {
	now := r.clock()
	i := slices.IndexFunc(k.events, func(e task.Event) bool { return e.At.After(now) })
	if i < 0 {
		i = len(k.events)
	}
	return k.events[:i]
}

func (r *Records) find(id string) (recorded, error) {
	for _, k := range r.tasks {
		if k.plan.ID == id {
			return k, nil
		}
	}
	return recorded{}, fmt.Errorf("%s: %w", id, fs.ErrNotExist)
}

// Tasks returns every task, the last one first.
func (r *Records) Tasks() ([]*store.Task, error) {
	var all []*store.Task
	for _, k := range slices.Backward(r.tasks) {
		all = append(all, r.now(k))
	}
	return all, nil
}

// Unended returns those that go on, the first one first.
func (r *Records) Unended() ([]*store.Task, error) {
	var all []*store.Task
	for _, k := range r.tasks {
		if t := r.now(k); t.Alive() {
			all = append(all, t)
		}
	}
	return all, nil
}

// Task returns one task.
func (r *Records) Task(id string) (*store.Task, error) {
	k, err := r.find(id)
	if err != nil {
		return nil, err
	}
	return r.now(k), nil
}

// Nodes returns what a task does to nodes, or nil.
func (r *Records) Nodes(id string) (*rollout.Plan, error) {
	k, err := r.find(id)
	return k.nodes, err
}

// Events returns what was written down about a task until now.
func (r *Records) Events(id string) ([]task.Event, error) {
	k, err := r.find(id)
	return r.until(k), err
}

// File returns a file of a task. There is only what its programs have said.
func (r *Records) File(id, name string) ([]byte, error) {
	k, err := r.find(id)
	if err == nil && (name != work.Output || k.output == "") {
		err = fs.ErrNotExist
	}
	return []byte(k.output), err
}

// Images returns what is known about the images.
func (r *Records) Images() (map[string]*image.Record, error) { return r.images, nil }

// Deletions are none.
func (r *Records) Deletions() (map[string]*image.Deletion, error) {
	return map[string]*image.Deletion{}, nil
}

// The rest is what a plan is made from.

// Image returns what is known about one image, or nil.
func (r *Records) Image(name string) (*image.Record, error) { return r.images[name], nil }

// Seen are the nodes that some task has seen run an image: all of them.
func (r *Records) Seen() (map[string]bool, error) {
	all := map[string]bool{}
	for _, n := range r.c.nodes {
		all[n.Name] = true
	}
	return all, nil
}

// Taken are the nodes that the deployment has for itself.
func (r *Records) Taken() (map[string]string, error) {
	by := map[string]string{}
	for _, k := range r.tasks {
		if k.nodes != nil {
			for n := range rollout.Fold(k.nodes, r.until(k)).Has(true) {
				by[n] = k.plan.ID
			}
		}
	}
	return by, nil
}

// Members are the profiles of the nodes, of which the demo has none.
func (c *Cluster) Members(context.Context) (map[string]string, error) { return nil, nil }

// Stamps tells the files of an image apart from others.
func (c *Cluster) Stamps(i cluster.Image) (map[string]string, error) {
	return map[string]string{"kernel": id(i.Name)}, nil
}

// Copies finds every image to be whole.
func (c *Cluster) Copies(string, cluster.Image, time.Time) error { return nil }
