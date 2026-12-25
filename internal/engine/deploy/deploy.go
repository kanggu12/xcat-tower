//go:build linux

// Package deploy takes nodes to an image, restarts them and gives them back to the
// scheduler.
//
// It decides nothing by itself: core/rollout does, from what is written down and what was
// read. This package writes down what comes next, does it, reads how it is then, and asks
// again. So it can be killed at any moment, and another process goes on from the record.
package deploy

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"maps"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/kanggu12/xcat-tower/internal/core/fact"
	"github.com/kanggu12/xcat-tower/internal/core/queue"
	"github.com/kanggu12/xcat-tower/internal/core/reason"
	"github.com/kanggu12/xcat-tower/internal/core/rollout"
	"github.com/kanggu12/xcat-tower/internal/core/state"
	"github.com/kanggu12/xcat-tower/internal/core/task"
	"github.com/kanggu12/xcat-tower/internal/machine/store"
)

// Life is what a node says about itself, and what xCAT has heard from it last.
type Life struct {
	Live     fact.Of[state.Running]
	Status   string
	StatusAt string
}

// Places is what nodes get at their next boot, and what is wrong with the osimages.
type Places struct {
	Nodes map[string]rollout.Placed
	// Wrong has the osimages that must not be assigned, and Fine those that can be.
	Wrong map[string]error
	Fine  map[string]bool
	// Loading has the osimages whose kernel is not where nodes load it, and whether nodes
	// that are not in the task may be loading what is there instead.
	Loading map[string]bool
}

// Start is a node that is to be restarted or switched off.
type Start struct {
	*rollout.Node
	On     fact.Of[bool] // Whether it is on, by its BMC.
	UEFI   bool
	Within bool // It is told to do it itself, and not its BMC.
}

// Call is a time that hooks are for, and what they are told.
type Call struct {
	On     string
	ID     string   // The same when it is called again for the same thing.
	Nodes  []string // The node of a hook for one, or all of the task.
	Result string   // How the task has ended or stands.
	Why    task.Why
}

// Cluster is what a task reads and changes. The errors that come for each node are about
// that node, and a missing one says that it worked. An error beside them is about all.
type Cluster interface {
	Queue(ctx context.Context, nodes []*rollout.Node) (map[string]fact.Of[queue.Node], error)
	Life(ctx context.Context, nodes []*rollout.Node) (map[string]Life, error)
	Places(ctx context.Context, nodes []*rollout.Node) (*Places, error)
	Power(ctx context.Context, nodes []*rollout.Node) map[string]fact.Of[bool]
	// Serving asks service nodes what they have of some osimages.
	Serving(ctx context.Context, servers, images []string) (map[string]Serves, error)

	Out(ctx context.Context, nodes []*rollout.Node, reason string) map[string]error
	Back(ctx context.Context, nodes []*rollout.Node) map[string]error
	// Restore has nodes out again as they were before a task took them, for that reason.
	Restore(ctx context.Context, nodes []*rollout.Node, reason string) map[string]error
	// Assign gives nodes an osimage. fresh has the kernel copied to where nodes load it.
	Assign(ctx context.Context, nodes []*rollout.Node, image string, fresh bool) map[string]error
	Start(ctx context.Context, nodes []Start) map[string]error
	Halt(ctx context.Context, nodes []Start) map[string]error
	// Leave and Prepare tell of each node as soon as it is through, or why it is not.
	Leave(ctx context.Context, nodes []*rollout.Node, came func(names []string, why error))
	Prepare(ctx context.Context, nodes []*rollout.Node, came func(names []string, why error))
	Hook(ctx context.Context, c Call) error
	// Carry copies an osimage to a service node.
	Carry(ctx context.Context, server, image string) error

	// Lost finds out why nodes have not come back that were restarted after some time. One
	// that is not in it has left no trace.
	Lost(ctx context.Context, nodes []*rollout.Node, since time.Time) map[string]error

	// Left reports whether commands from before still change some of the nodes, and Keep has
	// a file stay open in those that are run from here on.
	Left(nodes []*rollout.Node) bool
	Keep(f *os.File)
}

// Record is where the task is written down.
type Record interface {
	Events() ([]task.Event, error)
	Put(e task.Event) (task.Event, error)
	Requests() ([]store.Request, error)
	Calls(ctx context.Context, waits func(names []string)) (*os.File, error)
}

// Engine works at one task.
type Engine struct {
	Plan    *rollout.Plan
	Record  Record
	Cluster Cluster
	Others  map[string]store.Hold // The nodes that other tasks have.
	Hooks   map[string]bool       // The times that the site has hooks for.
	Why     string                // What Slurm shows as the reason why a node is out.
	Now     func() time.Time
	Tick    time.Duration // How often it is looked whether something is due. 0 is a second.
	Say     func(string)  // Is told what is waited for. It may be nil.

	run    *rollout.Run
	world  rollout.World
	of     map[string]*rollout.Node
	doing  []*rollout.Work
	ended  chan func() error // What is to be done here when something has come to its end.
	mark   int               // The number of the event with which nodes or the task last went on.
	kept   *os.File          // Is locked for as long as a command runs that changes nodes.
	still  func()            // Ends what copies osimages, which goes by copies.
	copies context.Context

	reading  map[rollout.What]map[string]bool // The nodes of which something is being read.
	readings int                              // How many readings run.
	rests    map[rollout.What]time.Time       // Nothing is read before that.
}

const (
	// slots is how many readings run side by side: each is a command of xCAT's.
	slots = 4
	// lone is how many nodes one that has a silent BMC can hold up.
	lone = 64
	// rests is the time after a reading that could not be done at all.
	rests = 10 * time.Second
	// looks is how long it may take to find out why nodes have not come back.
	looks = 20 * time.Second
)

// Run works at the task until it has ended or stopped, or ctx has. An error is about the
// record, without which nothing can be done.
func (e *Engine) Run(ctx context.Context) error {
	defer func() {
		if e.kept != nil { // A command that still runs has it open for itself.
			_ = e.kept.Close()
		}
	}()
	if err := e.open(ctx); err != nil {
		return err
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	tick := time.NewTicker(max(time.Millisecond, e.tick()))
	defer tick.Stop()
	for {
		over, err := e.next(ctx)
		if err == nil && !over && ctx.Err() != nil {
			err = ctx.Err()
		}
		if over || err != nil {
			cancel() // Whatever only reads. What changes nodes is waited for.
			return errors.Join(err, e.close(err))
		}
		select {
		case do := <-e.ended:
			err = do()
		case <-tick.C:
			err = e.requests()
		case <-ctx.Done():
		}
		for err == nil { // Whatever has ended meanwhile is one decision.
			select {
			case do := <-e.ended:
				err = do()
				continue
			default:
			}
			break
		}
		if err != nil {
			cancel()
			return errors.Join(err, e.close(err))
		}
	}
}

func (e *Engine) tick() time.Duration {
	if e.Tick == 0 {
		return time.Second
	}
	return e.Tick
}

// open reads the record, and waits for whatever a process from before has left behind.
func (e *Engine) open(ctx context.Context) error {
	events, err := e.Record.Events()
	if err != nil {
		return err
	}
	e.run = rollout.Fold(e.Plan, events)
	for _, v := range events {
		if v.What == task.Goes || v.What == task.Turns {
			e.mark = v.Seq
		}
	}
	e.world = rollout.World{Nodes: map[string]rollout.Seen{}, Servers: map[string]rollout.Server{}, Wrong: map[string]error{}, Loading: map[string]bool{}, Hooks: e.Hooks}
	e.of = make(map[string]*rollout.Node, len(e.Plan.Nodes))
	for i := range e.Plan.Nodes {
		n := &e.Plan.Nodes[i]
		e.of[n.Name] = n
		e.world.Loading[n.To] = true // Until it is known.
	}
	e.reading, e.rests = map[rollout.What]map[string]bool{}, map[rollout.What]time.Time{}
	e.ended = make(chan func() error)
	if err := e.requests(); err != nil {
		return err
	}
	if e.run.Phase == rollout.Paused || e.run.Phase == rollout.Resting {
		return nil // Nobody wants it to go on.
	}
	e.kept, err = e.Record.Calls(ctx, func(names []string) { e.say("waits for " + strings.Join(names, ", ")) })
	if err != nil {
		return err
	}
	e.Cluster.Keep(e.kept)
	if e.run.Owner > 1 {
		if err := e.rest(ctx); err != nil {
			return err
		}
	}
	return e.others()
}

func (e *Engine) say(text string) {
	if e.Say != nil {
		e.Say(text)
	}
}

// rest waits until xCAT's daemon has done what the process from before has asked it for.
func (e *Engine) rest(ctx context.Context) error {
	var on []*rollout.Node
	for name := range e.run.Has(false) {
		on = append(on, e.of[name])
	}
	end := e.Now().Add(10 * time.Minute) // It can hang, too.
	for len(on) > 0 && e.Cluster.Left(on) && e.Now().Before(end) {
		e.say("waits for xcatd")
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(e.tick()):
		}
	}
	return nil
}

// others leaves the nodes alone that another task has taken since this one stopped. When
// that is about to do something to nodes that this one is in the middle of, it stops.
func (e *Engine) others() error {
	mine := e.run.Has(true)
	theirs := map[string][]string{}
	for i := range e.Plan.Nodes {
		n := e.Plan.Nodes[i].Name
		h, ok := e.Others[n]
		at, has := mine[n]
		if !ok || !has {
			continue
		}
		if at == rollout.Waiting {
			theirs[h.Task.ID] = append(theirs[h.Task.ID], n)
		} else if h.Task.Running {
			return e.add(task.Event{What: task.Turns, To: string(rollout.Paused), Code: reason.InTask, About: h.Task.ID})
		}
	}
	var ids []string
	for id := range theirs {
		ids = append(ids, id)
	}
	slices.SortFunc(ids, func(a, b string) int { return task.Number(a) - task.Number(b) })
	for _, id := range ids {
		if err := e.add(task.Event{What: task.Goes, To: string(rollout.Skipped), Nodes: theirs[id], Code: reason.InTask, About: id}); err != nil {
			return err
		}
	}
	return nil
}

// add writes an event down and goes by it.
func (e *Engine) add(v task.Event) error {
	v, err := e.Record.Put(v)
	if err != nil {
		return err
	}
	if v.What == task.Goes || v.What == task.Turns {
		e.mark = v.Seq
	}
	e.run.Add(v)
	return nil
}

// lost adds the event of nodes that have not come back, with what is known about each. It
// is written down in one go with their failing: hooks are told it, too.
func (e *Engine) lost(ctx context.Context, v task.Event) error {
	nodes := make([]*rollout.Node, 0, len(v.Nodes))
	since := e.Now()
	for _, n := range v.Nodes {
		nodes = append(nodes, e.of[n])
		if at := e.run.Nodes[n].Since; at.Before(since) {
			since = at
		}
	}
	asks, stop := context.WithTimeout(ctx, looks) // Everything else waits for it.
	defer stop()
	known := e.Cluster.Lost(asks, nodes, since)
	groups := map[task.Why][]string{}
	for _, n := range v.Nodes {
		is := task.Why{Code: v.Code, About: v.About}
		if err := known[n]; err != nil {
			is = why(err)
		}
		groups[is] = append(groups[is], n)
	}
	for _, is := range slices.SortedFunc(maps.Keys(groups), func(a, b task.Why) int {
		return cmp.Or(cmp.Compare(a.Code, b.Code), cmp.Compare(a.About, b.About))
	}) {
		v.Nodes, v.Code, v.About = groups[is], is.Code, is.About
		if err := e.add(v); err != nil {
			return err
		}
	}
	return nil
}

// requests reads what somebody asks for.
func (e *Engine) requests() error {
	all, _ := e.Record.Requests() // Not to know it is no reason to stop.
	for _, q := range all {
		if err := e.add(task.Event{What: task.Asked, About: q.What, By: q.By, Request: q.Name, Nodes: q.Nodes}); err != nil {
			return err
		}
	}
	return nil
}

// next has everything begin that comes next. It reports whether there is nothing left to do
// for this process.
func (e *Engine) next(ctx context.Context) (over bool, err error) {
	for {
		doing := make([]rollout.Work, len(e.doing))
		for i, d := range e.doing {
			doing[i] = *d
		}
		if e.still != nil && (e.run.Phase == rollout.Stopping || e.run.Phase == rollout.Aborting) {
			e.still() // Nobody waits for them any more.
			e.still = nil
		}
		s := rollout.Next(e.Plan, e.run, doing, e.world, e.Now())
		for _, v := range s.Events {
			if v.What == task.Goes && v.Code == reason.NotBack {
				err = e.lost(ctx, v)
			} else {
				err = e.add(v)
			}
			if err != nil {
				return false, err
			}
		}
		if s.Over {
			return true, nil
		}
		if len(s.Events) > 0 {
			continue
		}
		for _, w := range s.Do {
			if w.Verb == rollout.Copy { // It can take minutes in which nothing else happens.
				if err := e.add(task.Event{What: task.Does, Verb: string(w.Verb), On: w.On, To: w.Image}); err != nil {
					return false, err
				}
			}
			e.begin(ctx, w)
		}
		for _, r := range s.Read {
			e.read(ctx, r)
		}
		return false, nil
	}
}

// nodes are those with these names.
func (e *Engine) nodes(names []string) []*rollout.Node {
	all := make([]*rollout.Node, len(names))
	for i, n := range names {
		all[i] = e.of[n]
	}
	return all
}

// begin starts something that is written down already, and has it written down how it went.
func (e *Engine) begin(ctx context.Context, w rollout.Work) {
	work := &w
	e.doing = append(e.doing, work)
	if w.Verb == rollout.Leave || w.Verb == rollout.Prepare {
		e.walk(ctx, work)
		return
	}
	do := e.deed(ctx, w)
	go func() {
		note := do()
		e.ended <- func() error {
			e.doing = slices.DeleteFunc(e.doing, func(d *rollout.Work) bool { return d == work })
			return e.add(note)
		}
	}()
}

// walk has nodes taken through steps. How it went is written down for each as soon as it is
// known: one that hangs holds up no other.
func (e *Engine) walk(ctx context.Context, work *rollout.Work) {
	do := e.Cluster.Prepare
	if work.Verb == rollout.Leave {
		do = e.Cluster.Leave
	}
	verb, nodes := work.Verb, e.nodes(work.Nodes)
	work.Nodes = slices.Clone(work.Nodes) // It gets shorter.
	go do(ctx, nodes, func(names []string, err error) {
		v := task.Event{What: task.Did, Verb: string(verb), Nodes: names}
		if err != nil {
			v.Failed = map[string]task.Why{}
			for _, n := range names {
				v.Failed[n] = why(err)
			}
		}
		e.ended <- func() error {
			work.Nodes = slices.DeleteFunc(work.Nodes, func(n string) bool { return slices.Contains(names, n) })
			if len(work.Nodes) == 0 {
				e.doing = slices.DeleteFunc(e.doing, func(d *rollout.Work) bool { return d == work })
			}
			return e.add(v)
		}
	})
}

// deed is what a verb stands for. It is put together here, and may be done anywhere.
func (e *Engine) deed(ctx context.Context, w rollout.Work) func() task.Event {
	c, nodes := e.Cluster, e.nodes(w.Nodes)
	if w.Verb == rollout.Copy {
		if e.still == nil {
			e.copies, e.still = context.WithCancel(ctx) // It changes no node, so it need not come to its end.
		}
		on := e.copies
		return func() task.Event {
			v := task.Event{What: task.Did, Verb: string(w.Verb), On: w.On, To: w.Image}
			if err := c.Carry(on, w.On, w.Image); err != nil {
				is := why(err)
				v.Code, v.About = is.Code, is.About
			}
			return v
		}
	}
	// xCAT goes on with a command when nobody waits for it any more, so its end is waited
	// for. All of them have a time limit of their own.
	whole := context.WithoutCancel(ctx)
	did := func(failed map[string]error) task.Event {
		v := task.Event{What: task.Did, Verb: string(w.Verb), Nodes: w.Nodes}
		for n, err := range failed {
			if v.Failed == nil {
				v.Failed = map[string]task.Why{}
			}
			v.Failed[n] = why(err)
		}
		return v
	}
	switch w.Verb {
	case rollout.Out:
		return func() task.Event { return did(e.out(whole, nodes)) }
	case rollout.Return:
		was := e.was(nodes)
		return func() task.Event { return did(e.back(whole, nodes, was)) }
	case rollout.Give, rollout.Undo:
		return func() task.Event { return did(c.Assign(whole, nodes, w.Image, w.Fresh)) }
	case rollout.Restart, rollout.Halt:
		starts, do := make([]Start, len(nodes)), c.Start
		if w.Verb == rollout.Halt {
			do = c.Halt
		}
		for i, n := range nodes {
			s := e.world.Nodes[n.Name]
			live, up := s.Live.Get()
			starts[i] = Start{Node: n, On: s.Power, UEFI: up && live.UEFI || !up && n.UEFI, Within: !s.Power.Known() && up && n.InNode}
			if w.Verb == rollout.Halt { // A clean way down, unless that was tried.
				starts[i].Within = up && e.run.Nodes[n.Name].Did[rollout.Halt].Times == 0
			}
		}
		sure := e.sure(starts)
		return func() task.Event { return did(last(whole, c, starts, sure, 10*e.tick(), do)) }
	default:
		call := e.call(w)
		return func() task.Event {
			v := task.Event{What: task.Hooked, On: w.On, Nodes: w.Nodes}
			if err := c.Hook(ctx, call); err != nil {
				is := why(err)
				v.Code, v.About = is.Code, is.About
			}
			return v
		}
	}
}

// call is what the hooks for a time are told.
func (e *Engine) call(w rollout.Work) Call {
	c := Call{On: w.On, Nodes: w.Nodes, ID: fmt.Sprintf("%s:%d:%s", e.Plan.Task, e.mark, w.On), Why: e.run.Why}
	if len(w.Nodes) == 1 {
		c.ID += ":" + w.Nodes[0]
		c.Why = e.run.Nodes[w.Nodes[0]].Why
		return c
	}
	bad := false
	for i := range e.Plan.Nodes {
		n := e.Plan.Nodes[i].Name
		c.Nodes = append(c.Nodes, n)
		bad = bad || e.run.Nodes[n].State == rollout.Failed || e.run.Nodes[n].State == rollout.Skipped
	}
	switch w.On {
	case rollout.Done:
		switch {
		case e.run.Phase == rollout.Aborting:
			c.Result = task.Stopped
		case bad:
			c.Result = task.Broke
		default:
			c.Result = task.OK
		}
	case rollout.Stopped:
		c.Result = string(rollout.Paused)
		if e.run.Phase != rollout.Stopping {
			c.Result = string(rollout.Resting)
		}
	}
	return c
}

// out takes nodes out of the scheduler. It is looked once more whether somebody else has just
// done that: their reason is the one that stays. That of an earlier task does not, and a node
// that has restarted since then is down as well.
func (e *Engine) out(ctx context.Context, nodes []*rollout.Node) map[string]error {
	now, err := e.Cluster.Queue(ctx, nodes)
	if err != nil {
		return each(nodes, err)
	}
	return e.Cluster.Out(ctx, slices.DeleteFunc(slices.Clone(nodes), func(n *rollout.Node) bool {
		q, _ := now[n.Name].Get()
		return q.Drain() && q.Marked() == "" || q.Down() && !q.Drain() && q.ByHand()
	}), queue.Mark(e.Plan.Task, e.Why))
}

// was returns why nodes were out before this task took them, for those that go back like that.
func (e *Engine) was(nodes []*rollout.Node) map[string]string {
	all := map[string]string{}
	for _, n := range nodes {
		if at := e.run.Nodes[n.Name]; at.Bad() {
			all[n.Name] = at.Was
		}
	}
	return all
}

// back gives those of some nodes back to the scheduler that this task has taken out. That
// is looked at once more: somebody can have written another reason since. One that was out
// before is so again: nothing was done about what it was out for.
func (e *Engine) back(ctx context.Context, nodes []*rollout.Node, was map[string]string) map[string]error {
	now, err := e.Cluster.Queue(ctx, nodes)
	if err != nil {
		return each(nodes, err)
	}
	well, failed := []*rollout.Node{}, map[string]error{}
	bad := map[string][]*rollout.Node{}
	for _, n := range nodes {
		if q, _ := now[n.Name].Get(); q.Marked() != e.Plan.Task {
			continue
		}
		if why := was[n.Name]; why != "" {
			bad[why] = append(bad[why], n)
		} else {
			well = append(well, n)
		}
	}
	if len(well) > 0 {
		maps.Copy(failed, e.Cluster.Back(ctx, well))
	}
	for _, why := range slices.Sorted(maps.Keys(bad)) {
		maps.Copy(failed, e.Cluster.Restore(ctx, bad[why], why))
	}
	return failed
}

// sure are the nodes among some that must have no jobs when they go down, and
// whether those that are there may be ended.
func (e *Engine) sure(nodes []Start) map[*rollout.Node]bool {
	all := map[*rollout.Node]bool{}
	for _, n := range nodes {
		if e.Plan.Drain && !n.Outside {
			all[n.Node] = e.run.Cuts[n.Name]
		}
	}
	return all
}

// last has nodes go down. For those that the scheduler has it is looked once more whether a
// job has come: between the last look and this one a person can have given a node back.
func last(ctx context.Context, c Cluster, nodes []Start, sure map[*rollout.Node]bool, pause time.Duration, do func(context.Context, []Start) map[string]error) map[string]error {
	failed := map[string]error{}
	if len(sure) > 0 {
		asked := slices.Collect(maps.Keys(sure))
		now, err := c.Queue(ctx, asked)
		for try := 1; err != nil && try < 12; try++ { // Another controller can be about to take over.
			time.Sleep(pause)
			now, err = c.Queue(ctx, asked)
		}
		for n, cut := range sure {
			q, ok := now[n.Name].Get()
			jobs, counted := q.Jobs.Get()
			switch {
			case err != nil:
				failed[n.Name] = err
			case !ok:
				failed[n.Name] = now[n.Name].Why()
			case !q.Drain(), !counted, jobs > 0 && !cut:
				failed[n.Name] = reason.New(reason.GivenBack, "")
			}
		}
	}
	some := slices.DeleteFunc(slices.Clone(nodes), func(n Start) bool { return failed[n.Name] != nil })
	if len(some) == 0 {
		return failed
	}
	maps.Copy(failed, do(ctx, some))
	return failed
}

// each says the same about some nodes.
func each(nodes []*rollout.Node, err error) map[string]error {
	all := make(map[string]error, len(nodes))
	for _, n := range nodes {
		all[n.Name] = err
	}
	return all
}

// why is an error as the record has it.
func why(err error) task.Why {
	var r *reason.Reason
	if errors.As(err, &r) {
		return task.Why{Code: r.Code, About: r.About}
	}
	return task.Why{Code: reason.Other, About: err.Error()}
}

// close waits for what still changes nodes, and writes down how that went. broken is what
// has gone wrong with the record, or nil.
func (e *Engine) close(broken error) error {
	var err error
	for len(e.doing) > 0 || e.readings > 0 {
		if bad := (<-e.ended)(); err == nil {
			err = bad
		}
	}
	if broken == nil || errors.Is(broken, context.Canceled) {
		return err
	}
	// The disk is full, for one. Nodes that are only taken out are given back even though
	// that cannot be written down: the scheduler has the mark of the task, and nothing else
	// was changed.
	var out []*rollout.Node
	for i := range e.Plan.Nodes {
		if n := &e.Plan.Nodes[i]; e.run.Nodes[n.Name].State == rollout.Draining && !n.Outside {
			out = append(out, n)
		}
	}
	if len(out) > 0 {
		e.back(context.Background(), out, e.was(out))
	}
	return nil // The first error says it.
}
