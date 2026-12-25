package rollout

import (
	"cmp"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/kanggu12/xcat-tower/internal/core/fact"
	"github.com/kanggu12/xcat-tower/internal/core/queue"
	"github.com/kanggu12/xcat-tower/internal/core/reason"
	"github.com/kanggu12/xcat-tower/internal/core/state"
	"github.com/kanggu12/xcat-tower/internal/core/task"
)

// Placed is what a node gets at its next boot.
type Placed struct {
	Assigned fact.Of[string] // By xCAT's database.
	Boots    fact.Of[string] // By its boot file.
	Loads    fact.Of[bool]   // The kernel that this makes it load is that of the image.
	Has      fact.Of[bool]   // The kernel of the image that it is to run is there to be loaded.
}

// gives reports whether the next boot gives the node an image.
func (p Placed) gives(image string) bool {
	return fact.Is(p.Assigned, image) && fact.Is(p.Boots, image) && fact.Is(p.Loads, true)
}

// lacks says why the next boot does not give a node an image.
func (p Placed) lacks(image string) task.Why {
	assigned, _ := p.Assigned.Get()
	boots, some := p.Boots.Get()
	switch {
	case assigned != image || !p.Boots.Known() || !p.Loads.Known():
		return task.Why{Code: reason.NotAssigned, About: assigned}
	case !some:
		return task.Why{Code: reason.BootsNothing}
	case boots != image:
		return task.Why{Code: reason.BootsOther, About: boots}
	}
	return task.Why{Code: reason.OldKernel, About: image} // nodeset says that it has copied it.
}

// Seen is what was read about a node, and when each reading began. The times with Came are
// those of the answers, where one was not there at once.
type Seen struct {
	Queue    fact.Of[queue.Node]
	QueueAt  time.Time
	Live     fact.Of[state.Running]
	LiveAt   time.Time
	Placed   Placed
	PlacedAt time.Time
	// Since when the readings of the scheduler and of what it is assigned have not told
	// all of it, or zero. The jobs are a part of it.
	QueueOff, PlacedOff time.Time
	Power               fact.Of[bool]
	PowerAt             time.Time
	Status              string // What xCAT last heard: "booted", ...
	StatusAt            string // When, in its own words.

	QueueCame, LiveCame, PlacedCame, PowerCame time.Time
}

// Server is what was read about a service node.
type Server struct {
	At   time.Time
	Came time.Time // As for a node.
	Why  error     // Why it does not answer, or nil,
	Off  time.Time // and since when, or zero.
	Back time.Time // When it last answered again after that.
	// Has tells by osimage why nodes cannot load it from there, or nil.
	Has map[string]error
}

// World is everything outside of the task.
type World struct {
	Nodes   map[string]Seen
	Servers map[string]Server
	// Wrong has the osimages that must not be assigned now, and why: they have changed,
	// are gone, or are about to be deleted.
	Wrong map[string]error
	// Loading has the osimages whose kernel nodes outside of the task may be loading.
	Loading map[string]bool
	// Mute is since when the scheduler has not answered, or zero, and Down the same of xCAT.
	Mute, Down time.Time
	// Unheard is when xCAT did last not answer. What nodes had to say then is lost.
	Unheard time.Time

	Hooks map[string]bool // The times that the site has hooks for.
}

// What is a kind of reading.
type What string

// The readings.
const (
	Queue   What = "queue"   // The scheduler.
	Live    What = "live"    // What a node says about itself, and what xCAT heard from it.
	Placing What = "placed"  // Its assignment, its boot file and the kernel that this loads.
	Power   What = "power"   // Its BMC.
	Serving What = "serving" // Not a node: whether a service node answers, and what it has.
)

// Work is something to do. The record has it already, as the state that its nodes are in.
type Work struct {
	Verb  Verb
	Nodes []string
	Image string // For Give, Undo and Copy.
	// Fresh has nodeset copy the kernel to where nodes load it. It writes over the files
	// that are there, so no node may be loading them.
	Fresh bool
	On    string // For RunHooks, and for Copy the service node.
}

// Read is something that has to be known before a node can go on.
type Read struct {
	What  What
	Nodes []string // Or service nodes, for Serving.
}

// Step is what comes next. Events are written first, and then there is another step.
type Step struct {
	Events []task.Event
	Do     []Work
	Read   []Read
	// Over is set when this process has nothing more to do, after the events.
	Over bool
}

const (
	// recent is how old something may be that a decision rests on.
	recent = 30 * time.Second
	// often is how soon it is read again while something is waited for, and seldom how
	// soon where nothing is about to happen.
	often, seldom = 10 * time.Second, time.Minute
	// pause is the time between two tries of the same thing, and tries how many there are.
	pause, tries = time.Minute, 5
	// gather is how long nodes are collected for one nodeset.
	gather = 10 * time.Second
	// settle is how long a node must still be in the boot from before, until it is
	// certain that whoever worked at the task before has not told it to restart.
	settle = 2 * time.Minute
	// back is how long Slurm may take to have a node in service again.
	back = 5 * time.Minute
	// mute is how long the scheduler may be silent while a node waits for it.
	mute = 30 * time.Minute
	// first is how many nodes follow at first, after those that went ahead.
	first = 5
	// hooks is how many hooks for single nodes run side by side.
	hooks = 4
	// copies is how many service nodes get an osimage side by side. All of them load it from
	// the same disk here.
	copies = 4
)

// Next says what comes next. doing is what this process has started and what has not
// come to an end yet: it is not asked for a second time.
func Next(p *Plan, r *Run, doing []Work, w World, now time.Time) Step {
	j := &judge{p: p, r: r, w: w, now: now, doing: doing, busy: map[string]bool{},
		reads: map[What][]string{}, work: map[together][]string{}, inside: map[string]int{}}
	for i := range p.Nodes {
		if n := &p.Nodes[i]; !p.works(n) && r.Nodes[n.Name].In {
			j.count(n)
		}
	}
	for _, d := range doing {
		for _, n := range d.Nodes {
			if d.Verb != RunHooks {
				j.busy[n] = true
			}
		}
	}
	if r.Result != "" || r.Phase == Paused || r.Phase == Resting {
		return Step{Over: true}
	}
	if !j.begin() {
		return j.step()
	}
	for i := range p.Nodes {
		if n := &p.Nodes[i]; !j.busy[n.Name] {
			j.node(n, r.Nodes[n.Name])
		}
	}
	for _, n := range j.ranked() { // Those that go first have theirs first.
		j.served(n)
	}
	j.pick()
	if len(j.events) == 0 {
		j.phase()
	}
	return j.step()
}

// together is what nodes have in common that one command can be given together.
type together struct {
	verb  Verb
	image string
	tftp  string
	fresh bool
	on    string
	node  string // For a hook that is for one node.
}

// going is what nodes have in common that one event can say together.
type going struct {
	to, then State
	why      task.Why
}

type judge struct {
	p     *Plan
	r     *Run
	w     World
	now   time.Time
	doing []Work
	busy  map[string]bool

	going  []going // In the order they came up.
	events []task.Event
	work   map[together][]string
	order  []together
	reads  map[What][]string
	over   bool

	inside map[string]int // The nodes on their way, by service node.
	empty  []*Node        // Out of the scheduler, without jobs, and waiting for a place.
	asked  bool           // A node that somebody has to switch on has not been asked yet whether that was done.
}

// step puts together what was decided.
func (j *judge) step() Step {
	if len(j.events) > 0 {
		return Step{Events: j.events, Over: j.over}
	}
	s := Step{Over: j.over}
	for _, k := range j.order {
		if len(j.work[k]) == 0 { // A hook that is for no node, or a copy.
			s.Do = append(s.Do, Work{Verb: k.verb, On: k.on, Image: k.image})
		}
		most := max(1, len(j.work[k]))
		if k.verb == Give || k.verb == Undo {
			most = max(1, j.p.PerCall)
		}
		for part := range slices.Chunk(j.work[k], most) {
			s.Do = append(s.Do, Work{Verb: k.verb, Nodes: part, Image: k.image, Fresh: k.fresh, On: k.on})
			if k.fresh { // The others go when the files are there.
				break
			}
		}
	}
	for _, what := range []What{Queue, Live, Placing, Power, Serving} {
		if len(j.reads[what]) > 0 {
			s.Read = append(s.Read, Read{what, j.reads[what]})
		}
	}
	return s
}

// goes has a node go on to a state.
func (j *judge) goes(n *Node, to, then State, why task.Why) *task.Event {
	g := going{to, then, why}
	at := slices.Index(j.going, g)
	if at < 0 {
		at = len(j.going)
		j.going = append(j.going, g)
		j.events = append(j.events, task.Event{What: task.Goes, To: string(to), Then: string(then), Code: why.Code, About: why.About})
	}
	e := &j.events[at]
	e.Nodes = append(e.Nodes, n.Name)
	j.busy[n.Name] = true // It has its event, and nothing else in this step.
	return e
}

// from has a node go on to a state, and writes down which boot it is in now.
func (j *judge) from(n *Node, to State, boot string) *task.Event {
	e := j.goes(n, to, "", task.Why{})
	if e.Boots == nil {
		e.Boots = map[string]string{}
	}
	e.Boots[n.Name] = boot
	return e
}

// do has something done to a node.
func (j *judge) do(n *Node, k together) {
	if _, ok := j.work[k]; !ok {
		j.order = append(j.order, k)
	}
	j.work[k] = append(j.work[k], n.Name)
}

// turns has the whole task go on. The events of nodes come first.
func (j *judge) turns(to Phase, why task.Why) {
	j.events = append(j.events, task.Event{What: task.Turns, To: string(to), Code: why.Code, About: why.About})
}

// known reports whether something can be used that was asked at a time: that was not before
// after, and the answer that came is recent. What cannot, or came longer than every ago, is
// asked for. One node that hangs can hold up the answers of others for longer than they are
// recent, so it is not the question that counts for that.
func (j *judge) known(what What, n *Node, at, came, after time.Time, every time.Duration) bool {
	old := j.now.Sub(latest(at, came))
	limit := recent
	if every > recent { // Nothing is about to happen to the node.
		limit = every + recent
	}
	ok := !at.IsZero() && at.After(after) && old <= limit
	if !ok || old >= every {
		j.reads[what] = append(j.reads[what], n.Name)
	}
	return ok
}

// queue is what the scheduler says about a node. ok is false until that is known.
func (j *judge) queue(n *Node, after time.Time) (queue.Node, bool) {
	s := j.w.Nodes[n.Name]
	if !j.known(Queue, n, s.QueueAt, s.QueueCame, after, often) {
		return queue.Node{}, false
	}
	return s.Queue.Get()
}

// deaf reports whether the scheduler was asked about a node for so long and has not told all
// about it. That it was not asked yet, or not since something that took long, says nothing.
func (j *judge) deaf(n *Node, long time.Duration) bool {
	since := func(at time.Time) bool { return !at.IsZero() && j.now.Sub(at) >= long }
	return since(j.w.Nodes[n.Name].QueueOff) || since(j.w.Mute)
}

// live is what a node says itself. read is false until it was asked, and ok is false when
// it did not answer.
func (j *judge) live(n *Node, after time.Time, every time.Duration) (r state.Running, ok, read bool) {
	s := j.w.Nodes[n.Name]
	if !j.known(Live, n, s.LiveAt, s.LiveCame, after, every) {
		return state.Running{}, false, false
	}
	r, ok = s.Live.Get()
	return r, ok, true
}

// placed is what a node gets at its next boot. ok is false until all of that is known.
func (j *judge) placed(n *Node, after time.Time) (Placed, bool) {
	s := j.w.Nodes[n.Name]
	if !j.known(Placing, n, s.PlacedAt, s.PlacedCame, after, often) {
		return Placed{}, false
	}
	return s.Placed, s.Placed.Assigned.Known() && s.Placed.Boots.Known() && s.Placed.Loads.Known()
}

// stops reports whether no more nodes are taken.
func (j *judge) stops() bool { return j.r.Phase == Stopping || j.r.Phase == Aborting }

// began is the time from which on this process knows what was done: what was begun
// before that may have been cut off.
func (j *judge) began(at *At) time.Time {
	if at.Since.After(j.r.OwnerAt) {
		return at.Since
	}
	return j.r.OwnerAt
}

// begin does what comes before any node. It reports whether nodes can go on.
func (j *judge) begin() bool {
	if j.stops() || !j.w.Hooks[Before] {
		return true
	}
	switch did := j.r.Hooks[Before]; {
	case did.Times == 0:
		j.hook(Before, "")
		return false
	case !did.OK():
		if j.r.untouched() { // Nobody has to come back to it.
			j.events = append(j.events, task.Event{What: task.Ended, Result: task.Broke, Code: did.Why.Code, About: did.Why.About})
			j.over = true
			return false
		}
		j.turns(Stopping, did.Why)
		return false
	}
	return true
}

// hook has the hooks for a time run, unless they do already.
func (j *judge) hook(on, node string) {
	for _, d := range j.doing {
		if d.Verb == RunHooks && d.On == on && (node == "" || slices.Contains(d.Nodes, node)) {
			return
		}
	}
	k := together{verb: RunHooks, on: on, node: node}
	j.order = append(j.order, k)
	j.work[k] = nil
	if node != "" {
		j.work[k] = []string{node}
	}
}

// untouched reports whether no node has gone anywhere yet.
func (r *Run) untouched() bool {
	for _, at := range r.Nodes {
		if !at.Since.IsZero() {
			return false
		}
	}
	return true
}

// node decides about a node that is on its way.
func (j *judge) node(n *Node, at *At) {
	if !j.reached(n, at) {
		return
	}
	switch at.State {
	case Draining:
		j.draining(n, at)
	case Assigning:
		j.assigning(n, at)
	case Leaving:
		j.leaving(n, at)
	case Booting:
		j.booting(n, at)
	case Halting:
		j.halting(n, at)
	case Checking:
		j.checking(n, at)
	case Returning:
		j.returning(n, at)
	case Undoing:
		j.undoing(n, at)
	case Mending:
		j.mending(n, at)
	case Held:
		j.held(n, at)
	}
}

// reached reports whether something can be said about a node that is on its way. Nobody can
// ask one, and it asks nobody, while its service nodes are silent: then it is only waited,
// for some time.
func (j *judge) reached(n *Node, at *At) bool {
	if len(j.behind(n)) == 0 || at.State.Final() || at.State == Waiting || at.State == Draining || at.State == Returning && at.Then != Ready {
		return true // Its jobs and the scheduler are asked for by other ways.
	}
	j.served(n) // It is asked for, whatever comes next.
	for _, s := range j.behind(n) {
		if j.w.Servers[s].At.IsZero() {
			return false
		}
	}
	if j.silent(n, 0) == nil {
		return true
	}
	why := j.silent(n, mute)
	if why == nil {
		return false
	}
	switch at.State {
	case Booting, Halting, Checking:
		j.goes(n, Failed, "", *why) // It may have done anything since.
		return false
	case Assigning, Leaving:
		j.retreat(n, at, Skipped, *why)
		return false
	}
	return true
}

// again reports whether something can be done once more that did not work. It gives up
// after some tries.
func (j *judge) again(did Result) (now, never bool) {
	return j.now.Sub(did.At) >= pause, did.Times >= tries
}

// draining waits until a node is out of the scheduler and has no jobs.
func (j *judge) draining(n *Node, at *At) {
	if j.stops() {
		j.goes(n, Returning, Waiting, task.Why{})
		return
	}
	did := at.Did[Out]
	q, ok := j.queue(n, latest(at.Since, did.At))
	switch {
	case !ok:
		if j.now.Sub(at.Since) > j.p.DrainWait && j.deaf(n, 0) {
			j.goes(n, Returning, Skipped, task.Why{Code: reason.QueueSilent})
		}
		return
	case q.Down() && !q.Drain() && q.ByHand():
		j.goes(n, Returning, Skipped, task.Why{Code: reason.DownByHand, About: q.Words()})
		return
	// A node that another task of this program has left like that is taken over: with the
	// number of this one on it, it is given back in the end.
	case !q.Drain(), q.Marked() != "" && q.Marked() != j.p.Task:
		switch now, never := j.again(did); {
		case never && did.OK(): // It was out each time, and then it was not.
			j.goes(n, Returning, Skipped, task.Why{Code: reason.GivenBack})
		case never:
			j.goes(n, Returning, Skipped, did.Why)
		case did.Times == 0 || did.OK() || now:
			j.do(n, together{verb: Out})
		}
		return
	}
	jobs, counted := q.Jobs.Get()
	switch {
	case counted && (jobs == 0 || j.cut(n)):
		if why := j.stuck(n, mute); why != nil {
			j.goes(n, Returning, Skipped, *why)
			return
		}
		if j.served(n) {
			j.empty = append(j.empty, n)
		}
	case j.now.Sub(at.Since) > j.p.DrainWait && j.p.Off:
		// Somebody wants it to be off. It is left out, so that it is empty at some time.
		j.goes(n, Failed, "", task.Why{Code: reason.JobsStay, About: strconv.Itoa(jobs)})
	case j.now.Sub(at.Since) > j.p.DrainWait:
		j.goes(n, Returning, Skipped, task.Why{Code: reason.JobsStay, About: strconv.Itoa(jobs)})
	}
}

// cut reports whether the jobs of a node may be ended.
func (j *judge) cut(n *Node) bool { return j.r.Cuts[n.Name] }

func latest(a, b time.Time) time.Time {
	if a.After(b) {
		return a
	}
	return b
}

// enter gives a node a place among those on their way, once everything is known that is
// written down then.
func (j *judge) enter(n *Node) bool {
	if !j.served(n) {
		return false
	}
	at := j.r.Nodes[n.Name]
	live, _, read := j.live(n, at.Since, often)
	var had string
	if j.p.Assign { // Or it makes no difference.
		placed, whole := j.placed(n, at.Since)
		if !whole {
			return false
		}
		had, _ = placed.Assigned.Get()
	}
	if !read {
		return false
	}
	switch {
	case j.p.Assign && had != n.Had && had != n.To: // Somebody else wants it to run something else by now.
		if why := (task.Why{Code: reason.AssignedOther, About: had}); at.State == Waiting {
			j.goes(n, Skipped, "", why)
		} else {
			j.goes(n, Returning, Skipped, why)
		}
	case j.p.Off:
		j.off(n, at)
	case !j.p.Assign && !j.p.Boot: // It is up, and only has to be made ready to work.
		j.from(n, Checking, live.BootID)
	case !j.p.Assign:
		j.down(n, at, live)
	default:
		e := j.from(n, Assigning, live.BootID)
		if e.Had == nil {
			e.Had = map[string]string{}
		}
		e.Had[n.Name] = had
	}
	return true
}

// assigning gives a node its image and looks whether it has it.
func (j *judge) assigning(n *Node, at *At) {
	if j.r.Phase == Aborting {
		j.goes(n, Undoing, Waiting, task.Why{})
		return
	}
	did := at.Did[Give]
	placed, whole := j.placed(n, latest(j.began(at), did.At))
	assigned, _ := placed.Assigned.Get()
	switch {
	case !whole:
		if j.now.Sub(latest(j.began(at), did.At)) > 2*tries*pause { // Nobody can tell what it has.
			j.goes(n, Undoing, Failed, task.Why{Code: reason.NotAssigned})
		}
	case placed.gives(n.To):
		j.down(n, at, state.Running{})
	case did.Times == 0 && j.w.Wrong[n.To] != nil:
		j.goes(n, Undoing, Waiting, task.Why{})
	case did.Times == 0:
		j.give(n, placed)
	case assigned != n.To && assigned != at.Had: // Somebody else wants it to run something else.
		j.goes(n, Returning, Failed, task.Why{Code: reason.AssignedOther, About: assigned})
	case did.OK() && did.Times < tries && len(n.Servers) > 0: // One of them was gone just then, and has not heard it.
		if now, _ := j.again(did); now {
			j.give(n, placed)
		}
	default:
		why := did.Why
		if why.Code == "" {
			why = placed.lacks(n.To)
		}
		j.goes(n, Undoing, Failed, why)
	}
}

// give has nodeset assign a node its image.
func (j *judge) give(n *Node, placed Placed) {
	k := together{verb: Give, image: n.To, tftp: n.TFTP, fresh: !fact.Is(placed.Has, true)}
	// Two of them at the same time could be writing one file, and one file must not be
	// written while a node loads it.
	for _, d := range j.doing {
		if d.Verb == Give && d.Image == n.To && (k.fresh || d.Fresh) {
			return
		}
	}
	if k.fresh && (j.w.Loading[n.To] || j.loads(n.To)) {
		return
	}
	j.do(n, k)
}

// loads reports whether a node of this task may be loading the kernel of an image.
func (j *judge) loads(image string) bool {
	for i := range j.p.Nodes {
		if n := &j.p.Nodes[i]; n.To == image && j.r.Nodes[n.Name].State == Booting {
			return true
		}
	}
	return false
}

// other returns why a node does not run what it should, or nil.
func (j *judge) other(n *Node, live state.Running) *task.Why {
	root := j.p.Roots[n.To]
	switch {
	case n.ToID != "":
		if live.ID == n.ToID {
			return nil
		}
	case n.To == "" || n.Disk || !j.p.Assign && !j.p.Boot: // It is to start from its disk, or goes on with what it runs.
		return nil
	case live.Disk:
	// Without a build it is known by its folder, and by the name in there where a node does
	// not say which one it was started from.
	case root != "" && live.Root.Folder != "":
		if live.Root.Folder == root {
			return nil
		}
	case live.Image == n.To:
		return nil
	}
	if live.Disk {
		return &task.Why{Code: reason.OnDisk}
	}
	return &task.Why{Code: reason.Runs, About: cmp.Or(live.Image, live.Root.Folder)}
}

// down takes a node that has its image to its restart. It is where nothing may be left
// to chance: from here on, whatever runs on it ends.
func (j *judge) down(n *Node, at *At, live state.Running) {
	switch {
	case n.Stay && j.p.Boot: // It was said that it runs it already.
		switch live, up, read := j.live(n, at.Since, often); {
		case !read:
		case !up:
			j.goes(n, Failed, "", task.Why{Code: reason.Silent})
		case j.other(n, live) != nil:
			j.goes(n, Failed, "", *j.other(n, live))
		default:
			j.goes(n, Ready, "", task.Why{})
		}
		return
	case j.p.Off:
		j.off(n, at)
		return
	case !j.p.Boot: // It keeps running what it runs.
		j.goes(n, Ready, "", task.Why{})
		return
	case n.ByHand:
		j.goes(n, Returning, Held, task.Why{})
		return
	}
	after := latest(at.Since, latest(at.Did[Give].At, at.Did[Leave].At))
	live, up, read := j.live(n, after, often)
	if !read || !j.clear(n, at, after) {
		return
	}
	s := j.w.Nodes[n.Name]
	if !j.known(Power, n, s.PowerAt, s.PowerCame, at.Since.Add(-seldom), seldom) {
		return
	}
	restarted := up && at.Boots != "" && live.BootID != at.Boots
	switch {
	case j.speechless(n, at):
	case up && live.ID != "" && live.ID == n.ToID && (restarted || !n.Again):
		j.from(n, Checking, live.BootID) // Somebody was faster.
	case !s.Power.Known() && !(n.InNode && up):
		j.retreat(n, at, Held, task.Why{Code: reason.NoPower, About: text(s.Power.Why())})
	case n.Leave && up && (!at.Left || restarted) && at.State != Leaving:
		j.from(n, Leaving, live.BootID)
	default:
		boot := live.BootID
		if !up { // The last one that is known tells whether it was restarted.
			boot = cmp.Or(at.Boots, n.Boot)
		}
		j.from(n, Booting, boot)
	}
}

// hangs returns why nothing is known of a node that has said nothing and may be on all the
// same, or nil. ssh says it of one that is off. One that hangs takes the connection, and one
// whose service node is silent was not asked at all.
func (j *judge) hangs(n *Node) *reason.Reason {
	var why *reason.Reason
	if errors.As(j.w.Nodes[n.Name].Live.Why(), &why) && (why.Code == reason.AskFailed || why.Code == reason.ServerSilent) {
		return why
	}
	return nil
}

// speechless reports whether a node that has steps before it goes down hangs, so that they
// cannot be done. It has some time to come round. Then it goes down without them, unless
// they must have passed.
func (j *judge) speechless(n *Node, at *At) bool {
	why := j.hangs(n)
	switch {
	case !n.Leave || at.Left || why == nil || fact.Is(j.w.Nodes[n.Name].Power, false): // Nothing is on it then.
		return false
	case j.now.Sub(j.began(at)) <= back, why.Code == reason.ServerSilent: // How long that may be is looked at elsewhere.
		return true
	case n.LeaveMust:
		j.retreat(n, at, Failed, task.Why{Code: why.Code, About: why.About})
		return true
	}
	return false
}

// off takes a node to being switched off.
func (j *judge) off(n *Node, at *At) {
	after := latest(at.Since, at.Did[Leave].At)
	live, up, read := j.live(n, after, often)
	if !read || !j.clear(n, at, after) {
		return
	}
	power := j.power(n, at.Since.Add(-seldom))
	switch {
	case j.w.Nodes[n.Name].PowerAt.IsZero(), j.speechless(n, at):
	case !up && fact.Is(power, false):
		j.goes(n, Ready, "", task.Why{})
	case !up && !power.Known(): // Nobody can tell, and nobody can do anything about it.
		j.goes(n, Failed, "", task.Why{Code: reason.NoPower, About: text(power.Why())})
	case n.Leave && up && !at.Left:
		j.from(n, Leaving, live.BootID)
	default:
		j.from(n, Halting, live.BootID)
	}
}

// halting has a node switched off and waits until it is. It is told to do that itself
// first, and its BMC is asked when that has not helped.
func (j *judge) halting(n *Node, at *At) {
	did := at.Did[Halt]
	if did.Times == 0 && !j.r.OwnerAt.After(at.Since) {
		if !j.spared(n, at) {
			j.do(n, together{verb: Halt})
		}
		return
	}
	after := latest(j.began(at), did.At)
	_, up, read := j.live(n, after, often)
	power := j.power(n, after)
	waited := j.now.Sub(after)
	switch {
	case !read || j.w.Nodes[n.Name].PowerAt.Before(after):
	// Without a BMC, silence has to do. One that takes the connection and then hangs is not off.
	case fact.Is(power, false), !power.Known() && !up && j.hangs(n) == nil && waited > settle:
		j.goes(n, Ready, "", task.Why{})
	case did.Times == 0 && up && j.r.Phase == Aborting: // Or it is still about to go down.
		if waited > back {
			j.spared(n, at)
		}
	// Whoever had the task before need not have told it. To do that again does no harm,
	// unless somebody has given the node back since, whether it answers or not.
	case did.Times == 0, did.Times < 3 && (waited > back || !did.OK() && waited > pause):
		if j.clear(n, at, after) {
			j.do(n, together{verb: Halt})
		}
	case did.Times >= 3 && waited > back:
		why := did.Why
		if why.Code == "" {
			why = task.Why{Code: reason.NotOff}
		}
		j.goes(n, Failed, "", why)
	}
}

func text(err error) string {
	if err == nil {
		return ""
	}
	return err.Error()
}

// clear reports whether nothing on a node would be lost by a restart, and whether that
// would give it its image. If not, the node goes back.
func (j *judge) clear(n *Node, at *At, after time.Time) bool {
	var placed Placed
	whole := true
	if j.p.Assign {
		placed, whole = j.placed(n, after)
	}
	if why := j.unserved(n, mute); why != nil { // It works as it did, for as long as nobody restarts it.
		j.retreat(n, at, Skipped, *why)
		return false
	}
	if why := j.dark(n, mute); why != nil {
		j.retreat(n, at, Failed, *why)
		return false
	}
	if !whole {
		return false
	}
	if j.p.Assign && !placed.gives(n.To) {
		assigned, _ := placed.Assigned.Get()
		if assigned == n.To || assigned == at.Had {
			j.retreat(n, at, Failed, placed.lacks(n.To))
		} else {
			j.retreat(n, at, Failed, task.Why{Code: reason.AssignedOther, About: assigned})
		}
		return false
	}
	if !j.p.scheduled(n) {
		return true
	}
	q, ok := j.queue(n, after)
	if !ok {
		return false
	}
	jobs, counted := q.Jobs.Get()
	switch {
	case !counted:
		return false
	case q.Drain() && (jobs == 0 || j.cut(n)):
		return true
	}
	then := Waiting
	if at.Tries >= 2 { // Somebody does not want it to be taken.
		then = Skipped
	}
	j.retreat(n, at, then, task.Why{Code: reason.GivenBack})
	return false
}

// retreat has a node go back that has not been restarted: everything that was done to it
// is taken back, and then it goes on to a state.
func (j *judge) retreat(n *Node, at *At, then State, why task.Why) {
	switch {
	case then == Held && at.Left:
		j.goes(n, Mending, then, why)
	case then == Held: // It keeps its image.
		j.goes(n, Returning, then, why)
	case j.p.Assign:
		j.goes(n, Undoing, then, why)
	case at.Left:
		j.goes(n, Mending, then, why)
	default:
		j.goes(n, Returning, then, why)
	}
}

// spared has a node go back that was not told to go down, when nobody wants it to any more.
func (j *judge) spared(n *Node, at *At) bool {
	if j.r.Phase != Aborting {
		return false
	}
	j.retreat(n, at, Waiting, task.Why{})
	return true
}

// leaving waits until a node is ready to go down.
func (j *judge) leaving(n *Node, at *At) {
	did := at.Did[Leave]
	if did.Times == 0 {
		// Whoever had the task before may have come further than this.
		live, up, read := j.live(n, j.began(at), often)
		switch {
		case !read:
		case up && live.BootID == at.Boots:
			// Its jobs lose their files by this, and somebody can have given it back since.
			if j.spared(n, at) {
				return
			}
			if j.clear(n, at, j.began(at)) {
				j.do(n, together{verb: Leave})
			}
		default: // There is nobody to say goodbye to.
			j.down(n, at, live)
		}
		return
	}
	if !did.OK() && n.LeaveMust {
		j.retreat(n, at, Failed, did.Why)
		return
	}
	j.down(n, at, state.Running{})
}

// new reports whether a node has been restarted since that was written down.
func (at *At) new(live state.Running) bool {
	if at.Boots == "" { // Nobody knows the boot from before.
		return live.Since.After(at.Since.Add(-time.Minute))
	}
	return live.BootID != at.Boots
}

// booting has a node restart and waits until it is back.
func (j *judge) booting(n *Node, at *At) {
	did := at.Did[Restart]
	taken := j.r.OwnerAt.After(at.Since) // By a process that does not know whether it was told.
	if did.Times == 0 && !taken {
		if !j.spared(n, at) {
			j.do(n, together{verb: Restart})
		}
		return
	}
	if now, never := j.again(did); did.Why.Code == reason.ServerSilent && !never { // Nobody has told it.
		if now && !j.spared(n, at) && j.clear(n, at, did.At) {
			j.do(n, together{verb: Restart})
		}
		return
	}
	if did.Times > 0 && !did.OK() && did.Why.Code != reason.TooSlow {
		j.retreat(n, at, Failed, did.Why)
		return
	}
	since := latest(at.Since, did.At)
	if did.Times == 0 { // The time in which nobody was there to tell it does not count.
		since = j.began(at)
	}
	live, up, read := j.live(n, latest(j.began(at), did.At), often)
	late := j.now.Sub(since) > j.p.BootTimeout
	back := j.back(n)
	astray := did.Times > 0 && !up && back.After(since) // Nobody gave it anything while it started.
	switch {
	case !read:
	case up && at.new(live):
		j.from(n, Checking, live.BootID)
	case did.Times == 0 && (up || fact.Is(j.power(n, j.r.OwnerAt), false)) && j.now.Sub(j.r.OwnerAt) > settle:
		// It is as it was, long after the command would have reached it.
		if up && j.spared(n, at) {
			return
		}
		if j.clear(n, at, j.r.OwnerAt) {
			j.do(n, together{verb: Restart})
		}
	case astray && did.Times < tries && j.now.Sub(back) <= j.p.BootTimeout/2:
		// It may still come: whoever got no answer goes on asking.
	case astray && did.Times < tries && j.now.Sub(back) <= j.p.BootTimeout:
		// It hangs, or runs without the keys that its service node gives it. Then it needs
		// another start, if nobody has given it to somebody else since.
		placed, whole := j.placed(n, back)
		q, ok := j.queue(n, back)
		jobs, counted := q.Jobs.Get()
		free := !j.p.scheduled(n) || ok && counted && q.Drain() && (jobs == 0 || j.cut(n))
		if free && (!j.p.Assign || whole && placed.gives(n.To)) {
			j.do(n, together{verb: Restart})
		}
	case !late:
	case up:
		j.retreat(n, at, Failed, task.Why{Code: reason.NotRestarted})
	default:
		j.goes(n, Failed, "", task.Why{Code: reason.NotBack, About: j.w.Nodes[n.Name].Status})
	}
}

// power is what the BMC of a node says.
func (j *judge) power(n *Node, after time.Time) fact.Of[bool] {
	s := j.w.Nodes[n.Name]
	if !j.known(Power, n, s.PowerAt, s.PowerCame, after, seldom) {
		return fact.Unknown[bool](nil)
	}
	return s.Power
}

// under are the words that xCAT has for a node until the scripts of its boot have ended.
var under = map[string]bool{"powering-on": true, "powering-off": true, "netbooting": true, "booting": true,
	"postbooting": true, "configuring": true, "installing": true, "": true}

// told are those that come from the node itself: it has begun, and will say when it is done.
var told = map[string]bool{"netbooting": true, "booting": true, "postbooting": true, "configuring": true, "installing": true}

// checking makes a node ready that is back.
func (j *judge) checking(n *Node, at *At) {
	live, up, read := j.live(n, at.Since, often)
	waited := j.now.Sub(at.Since)
	switch {
	case !read:
		return
	case !up: // One answer can be lost, and before that something else can have taken long.
		if j.now.Sub(latest(j.began(at), at.Did[Prepare].At)) > j.p.PostTimeout {
			j.goes(n, Failed, "", task.Why{Code: reason.Silent})
		}
		return
	case j.other(n, live) != nil:
		j.goes(n, Failed, "", *j.other(n, live))
		return
	case live.BootID != at.Boots: // It has restarted by itself, and what was done to it is gone.
		j.recheck(n, at, live.BootID)
		return
	}
	if j.p.scheduled(n) { // Nobody took a node out that was switched on by hand.
		q, ok := j.queue(n, latest(at.Since, at.Did[Out].At))
		if !ok {
			if j.deaf(n, mute) {
				j.goes(n, Failed, "", task.Why{Code: reason.QueueSilent})
			}
			return
		}
		// One that an earlier task has left out, and that was back in that state while this one
		// waited for somebody to start it, is taken over: nobody else would give it back.
		if !q.Drain() || q.Marked() != "" && q.Marked() != j.p.Task {
			switch now, never := j.again(at.Did[Out]); {
			case never:
				j.goes(n, Failed, "", task.Why{Code: reason.GivenBack})
			case at.Did[Out].Times == 0 || now:
				j.do(n, together{verb: Out})
			}
			return
		}
	}
	// xCAT's own scripts come first: ssh answers long before they have ended.
	s := j.w.Nodes[n.Name]
	if at.Back && !j.p.NoStatus {
		switch heard := s.StatusAt != n.StatusAt; {
		case heard && s.Status == "failed" && !j.p.AnyPosts:
			j.goes(n, Failed, "", task.Why{Code: reason.BootFailed})
			return
		case heard && !under[s.Status]:
		case waited <= j.p.PostTimeout:
			return
		// Of the others nothing was heard, which says nothing about them. Nor does a word that
		// nobody was there to hear.
		case heard && told[s.Status] && !j.p.AnyPosts && !j.missed(n, live.Since):
			j.goes(n, Failed, "", task.Why{Code: reason.PostsLate, About: s.Status})
			return
		}
	} else if !j.p.NoStatus && told[s.Status] && j.now.Sub(live.Since) <= j.p.PostTimeout {
		return // It has started by itself just now, as after a power cut.
	}
	switch did := at.Did[Prepare]; {
	case did.Times == 0:
		j.do(n, together{verb: Prepare})
	case did.OK():
		j.goes(n, Returning, Ready, task.Why{})
	default:
		// It may have failed because the node went down by itself, and then it begins anew.
		if _, up, read := j.live(n, latest(at.Since, did.At), often); read && up {
			j.goes(n, Failed, "", did.Why)
		}
	}
}

// missed reports whether something that a node has said since a time can have been lost. It
// says each thing for about two minutes and then never again.
func (j *judge) missed(n *Node, since time.Time) bool {
	if !since.After(j.r.OwnerAt) || j.w.Unheard.After(since) { // This machine, or xCAT on it, was away.
		return true
	}
	for _, name := range j.behind(n) { // What it says goes by way of its service node.
		if s := j.w.Servers[name]; !s.Off.IsZero() || s.Back.After(since) {
			return true
		}
	}
	return false
}

// recheck begins once more to make a node ready.
func (j *judge) recheck(n *Node, at *At, boot string) {
	if at.Checks >= tries {
		j.goes(n, Failed, "", task.Why{Code: reason.KeepsRestarting})
		return
	}
	j.from(n, Checking, boot)
}

// Bad reports whether a node goes back as something that did not work before, and that
// nothing was done about.
func (at *At) Bad() bool { return at.Was != "" && at.Then != Ready }

// returning gives a node back to the scheduler and looks whether that has it.
func (j *judge) returning(n *Node, at *At) {
	then := func() { j.goes(n, at.Then, "", at.Why) }
	if at.Then == Ready && j.p.Boot { // It must still be what was made ready.
		switch live, up, read := j.live(n, at.Since, often); {
		case !read:
			return
		case !up, live.BootID != at.Boots:
			j.recheck(n, at, cmp.Or(live.BootID, at.Boots))
			return
		}
	}
	if !j.p.scheduled(n) {
		then()
		return
	}
	did := at.Did[Return]
	waited := j.now.Sub(at.Since)
	q, ok := j.queue(n, latest(j.began(at), did.At))
	switch {
	case !ok:
		if j.deaf(n, mute) {
			j.goes(n, Failed, "", task.Why{Code: reason.QueueSilent})
		}
	case q.Marked() == j.p.Task && at.Then == Ready && !j.p.Back:
		then() // The site gives its nodes back by itself.
	case q.Marked() == j.p.Task && q.Unfit() && !at.Bad():
		j.goes(n, Failed, "", task.Why{Code: reason.LowReg, About: q.State})
	case q.Marked() == j.p.Task:
		switch now, _ := j.again(did); {
		case did.Times > 0 && waited > mute:
			j.goes(n, Failed, "", task.Why{Code: reason.NotTaken, About: cmp.Or(did.Why.About, q.State)})
		case did.Times == 0 || now:
			j.do(n, together{verb: Return})
		}
	case q.Drain(): // Somebody else has it out. It is theirs to give back.
		then()
	case at.Then != Ready:
		then()
	default:
		// An older Slurm says for some minutes that a node is idle that it has not heard of
		// since the node restarted. So the node is asked for the daemon as well.
		live, _, read := j.live(n, at.Since, often)
		switch {
		case q.Takes() && read && live.Slurmd:
			then()
		case waited <= back:
		case q.Takes():
			j.goes(n, Failed, "", task.Why{Code: reason.NoDaemon})
		default:
			j.goes(n, Failed, "", task.Why{Code: reason.NotTaken, About: q.State})
		}
	}
}

// undoing assigns a node what it had before.
func (j *judge) undoing(n *Node, at *At) {
	on := func(then State, why task.Why) {
		if at.Left {
			j.goes(n, Mending, then, why)
		} else {
			j.goes(n, Returning, then, why)
		}
	}
	did := at.Did[Undo]
	placed, whole := j.placed(n, latest(j.began(at), did.At))
	assigned, _ := placed.Assigned.Get()
	switch {
	case whole && assigned != n.To && assigned != at.Had: // Somebody else has assigned it something.
		on(at.Then, at.Why)
	case whole && assigned == at.Had && (at.Had == n.To || !fact.Is(placed.Boots, n.To)):
		// It is as it was, which need not have been right.
		on(at.Then, at.Why)
	case at.Had == "" || j.w.Wrong[at.Had] != nil:
		on(Failed, task.Why{Code: reason.NoWayBack, About: n.To})
	case did.Times == 0 && (whole || j.silent(n, mute) != nil): // xCAT's database is here in any case.
		j.do(n, together{verb: Undo, image: at.Had, tftp: n.TFTP})
	case j.silent(n, mute) != nil:
		on(Failed, *j.silent(n, mute))
	default:
		switch now, never := j.again(did); {
		case never && now:
			on(Failed, task.Why{Code: reason.NotUndone, About: cmp.Or(assigned, n.To)})
		case whole && now:
			j.do(n, together{verb: Undo, image: at.Had, tftp: n.TFTP})
		case !whole && j.now.Sub(latest(j.began(at), did.At)) > mute:
			on(Failed, task.Why{Code: reason.NotUndone, About: n.To})
		}
	}
}

// mending makes a node ready to work again that was about to go down.
func (j *judge) mending(n *Node, at *At) {
	switch did := at.Did[Prepare]; {
	case did.Times == 0:
		j.do(n, together{verb: Prepare})
	case did.OK():
		j.goes(n, Returning, at.Then, at.Why)
	default: // It stays out: whatever was taken down has not come up again.
		j.goes(n, Failed, "", did.Why)
	}
}

// held waits until somebody switches a node on.
func (j *judge) held(n *Node, at *At) {
	live, up, read := j.live(n, j.began(at), seldom)
	switch {
	case !read:
		j.asked = true
	case up && at.new(live):
		j.from(n, Checking, live.BootID)
	case j.r.Phase == Aborting:
		j.goes(n, Undoing, Waiting, task.Why{})
	}
}

// places counts the nodes that have one among those on their way.
func (j *judge) places() int {
	c := 0
	for i := range j.p.Nodes {
		if n := &j.p.Nodes[i]; !j.p.works(n) && j.r.Nodes[n.Name].In {
			c++
		}
	}
	return c
}

// ranked are the nodes that wait, those that should go first at the front: a failure of
// one that was well says something about the image, and one without jobs costs nothing.
func (j *judge) ranked() []*Node {
	var all []*Node
	for i := range j.p.Nodes {
		if n := &j.p.Nodes[i]; j.r.Nodes[n.Name].State == Waiting && !j.busy[n.Name] {
			all = append(all, n)
		}
	}
	rank := func(n *Node) int {
		c := 0
		if !n.Well {
			c += 2
		}
		if j.used(n) {
			c++
		}
		return c
	}
	slices.SortStableFunc(all, func(a, b *Node) int { return rank(a) - rank(b) })
	return all
}

// used reports whether a node had jobs when somebody last looked.
func (j *judge) used(n *Node) bool {
	if q, ok := j.w.Nodes[n.Name].Queue.Get(); ok {
		jobs, counted := q.Jobs.Get()
		return !counted || jobs > 0
	}
	return n.Busy
}

// dark returns why nobody knows how a node is, when that has been so for some time. It is
// nil while the scheduler or xCAT say nothing about any node, since that has nothing to do
// with this one.
func (j *judge) dark(n *Node, long time.Duration) *task.Why {
	s := j.w.Nodes[n.Name]
	since := func(at time.Time) bool { return !at.IsZero() && j.now.Sub(at) >= long }
	var why error
	switch {
	case j.p.scheduled(n) && j.w.Mute.IsZero() && since(s.QueueOff):
		why = s.Queue.Why()
	case j.w.Down.IsZero() && since(s.PlacedOff) && j.silent(n, 0) == nil: // That is a reason of its own.
		why = cmp.Or(s.Placed.Assigned.Why(), s.Placed.Boots.Why(), s.Placed.Loads.Why())
	default:
		return nil
	}
	return &task.Why{Code: reason.NotRead, About: text(why)}
}

// stuck returns why nothing can be done to a node for now, when that has been so for some
// time.
func (j *judge) stuck(n *Node, long time.Duration) *task.Why {
	if why := j.unserved(n, long); why != nil {
		return why
	}
	return j.dark(n, long)
}

// behind are the service nodes that a node needs for what the task does to it.
func (j *judge) behind(n *Node) []string {
	if !j.p.Assign && !j.p.Boot && !j.p.Off {
		return nil
	}
	return n.Servers
}

// served reports whether one of its service nodes answers, and each that does has the
// osimage that a node is to get. Where one has not, it is copied there.
func (j *judge) served(n *Node) bool {
	all := j.behind(n)
	answers, whole := len(all) == 0, true
	for _, name := range all {
		s, did := j.w.Servers[name], j.r.Copied[copyKey(name, n.To)]
		old := j.now.Sub(latest(s.At, s.Came))
		ok := !s.At.IsZero() && s.At.After(did.At) && old <= seldom+recent
		if (!ok || old >= seldom) && !slices.Contains(j.reads[Serving], name) {
			j.reads[Serving] = append(j.reads[Serving], name)
		}
		switch {
		case !ok:
			whole = false
		case s.Why != nil: // Nodes are started by the others.
		default:
			answers = true
			if j.p.Assign && s.Has[n.To] != nil {
				whole = false
				j.copy(name, n.To)
			}
		}
	}
	return answers && whole
}

// copy has an osimage copied to a service node.
func (j *judge) copy(server, image string) {
	k := together{verb: Copy, on: server, image: image}
	if _, ok := j.work[k]; ok || !j.p.Copies || j.stops() || j.w.Wrong[image] != nil {
		return
	}
	if did := j.r.Copied[copyKey(server, image)]; did.Times > 0 {
		if now, never := j.again(did); never || !now {
			return
		}
	}
	side := 0
	for _, d := range j.doing {
		if d.Verb == Copy {
			if side++; d.On == server { // It has enough to do with one.
				return
			}
		}
	}
	for _, o := range j.order {
		if o.verb == Copy {
			if side++; o.on == server {
				return
			}
		}
	}
	if side < copies {
		j.order = append(j.order, k)
		j.work[k] = nil
	}
}

// silent returns that all service nodes of a node have not answered for some time, or nil.
func (j *judge) silent(n *Node, long time.Duration) *task.Why {
	all := j.behind(n)
	if len(all) == 0 || slices.ContainsFunc(all, func(name string) bool {
		s := j.w.Servers[name]
		return s.Why == nil || j.now.Sub(s.Off) < long
	}) {
		return nil
	}
	return &task.Why{Code: reason.ServerSilent, About: strings.Join(all, ", ")}
}

// back is when one of the service nodes of a node last came back.
func (j *judge) back(n *Node) (at time.Time) {
	for _, name := range j.behind(n) {
		at = latest(at, j.w.Servers[name].Back)
	}
	return at
}

// unserved returns why a node gets nothing from its service nodes: they have been silent for
// some time, or its osimage cannot be copied to one that answers.
func (j *judge) unserved(n *Node, long time.Duration) *task.Why {
	if !j.p.Assign {
		return j.silent(n, long)
	}
	for _, name := range j.behind(n) {
		s, did := j.w.Servers[name], j.r.Copied[copyKey(name, n.To)]
		if s.Why != nil || s.Has[n.To] == nil || !s.At.After(did.At) {
			continue
		}
		switch _, never := j.again(did); {
		case !j.p.Copies, never && did.OK(): // It is said to have it each time, and has not.
			return &task.Why{Code: reason.ServerLacks, About: name}
		case never:
			return &did.Why
		}
	}
	return j.silent(n, long)
}

// crowded reports whether so many nodes are on their way behind a service node of this one
// that it has to wait.
func (j *judge) crowded(n *Node) bool {
	return j.p.ServerFanout > 0 && slices.ContainsFunc(j.behind(n), func(s string) bool { return j.inside[s] >= j.p.ServerFanout })
}

// count adds a node to those that are on their way behind its service nodes.
func (j *judge) count(n *Node) {
	for _, s := range j.behind(n) {
		j.inside[s]++
	}
}

// take begins with a node that waits. It reports whether that takes a place.
func (j *judge) take(n *Node) bool {
	if why := j.stuck(n, mute); why != nil {
		j.goes(n, Skipped, "", *why)
		return false
	}
	if !j.served(n) {
		return false
	}
	if !j.p.scheduled(n) || j.p.works(n) {
		return j.enter(n)
	}
	q, ok := j.queue(n, j.r.OwnerAt)
	switch {
	case !ok:
		return false
	case q.Restarts():
		j.goes(n, Skipped, "", task.Why{Code: reason.SlurmRestarts})
		return false
	case q.Down() && !q.Drain() && q.ByHand():
		j.goes(n, Skipped, "", task.Why{Code: reason.DownByHand, About: q.Words()})
		return false
	}
	var why task.Why
	was := q.Was()
	if q.Marked() == j.p.Task { // It is what it was when this one took it.
		was = j.r.Nodes[n.Name].Was
	}
	if was != "" {
		why = task.Why{Code: reason.WasOut, About: was}
	}
	j.goes(n, Draining, "", why)
	return true
}

// pick takes the nodes that go next.
func (j *judge) pick() {
	switch {
	case j.stops():
	case j.p.StopAfter > 0 && j.r.Failures >= j.p.StopAfter:
		j.turns(Stopping, task.Why{Code: reason.TooMany, About: strconv.Itoa(j.r.Failures)})
	case j.r.Phase == Canary:
		j.canaries()
	default:
		j.window()
	}
}

// batch enters nodes that are empty, up to a number of them. They are collected for a
// moment: one nodeset for many nodes takes as long as one for one.
func (j *judge) batch(nodes []*Node, most int) {
	most = min(most, len(nodes))
	if most <= 0 || j.p.Assign && most < j.p.PerCall && j.now.Sub(j.r.given) < gather {
		return
	}
	for _, n := range nodes {
		if most == 0 {
			return
		}
		if !j.p.works(n) {
			if j.crowded(n) {
				continue
			}
			j.count(n)
		}
		j.enter(n)
		most--
	}
}

// hand reports whether only nodes are left that keep working. Then some of those go first:
// no other can say anything about the image.
func (j *judge) hand() bool {
	for i := range j.p.Nodes {
		n := &j.p.Nodes[i]
		if !j.p.works(n) && !slices.Contains([]State{Skipped, Failed, Held}, j.r.Nodes[n.Name].State) {
			return false
		}
	}
	return len(j.p.Nodes) > 0
}

// canaries has the first nodes go, and others in the place of those that cannot.
func (j *judge) canaries() {
	var ready, active, left int
	open := map[string]bool{} // The kinds of nodes of which none is on its way or ready.
	had := map[string]bool{}
	hand := j.hand()
	for i := range j.p.Nodes {
		n := &j.p.Nodes[i]
		if j.p.works(n) && !hand {
			continue
		}
		switch at := j.r.Nodes[n.Name]; {
		case at.State == Ready:
			ready++
			had[n.Profile] = true
		case at.State == Waiting:
			left++
			open[n.Profile] = true
		case !at.State.Final() && (at.State != Held || hand):
			active++
			had[n.Profile] = true
		}
	}
	named := slices.ContainsFunc(j.p.Nodes, func(n Node) bool { return n.First })
	for kind := range open {
		if had[kind] || named {
			delete(open, kind)
		}
	}
	if j.r.lost > 0 {
		j.turns(Stopping, task.Why{Code: reason.CanaryFailed, About: j.lost()})
		return
	}
	j.batch(j.empty, len(j.empty))
	want := j.p.Canary - ready - active
	if left > 0 && (want > 0 || len(open) > 0) {
		found := false
		for _, kinds := range []bool{true, false} { // One of each kind, and then whoever is left.
			for _, n := range j.ranked() {
				if j.p.works(n) && !hand || named && !n.First || kinds && !open[n.Profile] || !kinds && want <= 0 {
					continue
				}
				found = true
				// One that is only about to be read has its place, too.
				if j.take(n) || !j.busy[n.Name] && j.stuck(n, 0) == nil {
					delete(open, n.Profile)
					want--
				}
			}
		}
		switch {
		case found || active > 0:
			return
		case named: // Those that somebody wanted to go first cannot.
			j.turns(Stopping, task.Why{Code: reason.NoCanary})
			return
		}
	}
	if active == 0 && ready > 0 {
		j.pass()
	}
}

// lost names the first node that has failed.
func (j *judge) lost() string {
	for i := range j.p.Nodes {
		if n := j.p.Nodes[i].Name; j.r.Nodes[n].State == Failed && j.r.Nodes[n].Since.After(j.r.OwnerAt) {
			return n
		}
	}
	return ""
}

// done reports whether every node has come to its end.
func (j *judge) done() bool {
	for _, at := range j.r.Nodes {
		if !at.State.Final() {
			return false
		}
	}
	return true
}

// pass has the others follow, or stops where that is what was asked for.
func (j *judge) pass() {
	if j.w.Hooks[CanaryDone] {
		did := j.r.Hooks[CanaryDone]
		if did.Times == 0 {
			j.hook(CanaryDone, "")
			return
		}
		if !did.OK() {
			j.turns(Stopping, did.Why)
			return
		}
	}
	if j.done() {
		return // There are no others.
	}
	j.turns(Window, task.Why{})
	if j.p.StopThere {
		j.turns(Stopping, task.Why{Code: reason.CanaryIsReady})
	}
}

// window has the others follow, a few at first.
func (j *judge) window() {
	wide := min(first, j.p.Fanout)
	for done := j.r.Readies; done >= wide && wide < j.p.Fanout; {
		done -= wide
		wide = min(2*wide, j.p.Fanout)
	}
	if !j.p.Boot && !j.p.Off { // Nothing goes down, so nothing has to be tried out.
		wide = max(j.p.Fanout, 4*j.p.PerCall)
	}
	free := wide - j.places()
	j.batch(j.empty, free)
	free -= len(j.empty)

	draining, idle := 0, 0
	for i := range j.p.Nodes {
		if n := &j.p.Nodes[i]; j.r.Nodes[n.Name].State == Draining {
			if draining++; !j.used(n) && !slices.Contains(j.empty, n) {
				idle++ // It is about to be empty.
				j.count(n)
			}
		}
	}
	free -= idle
	var hands, others []*Node
	for _, n := range j.ranked() {
		why := j.stuck(n, mute)
		switch {
		case why != nil:
			j.goes(n, Skipped, "", *why)
		case !j.p.works(n) && !j.used(n) && j.crowded(n): // The next ones can be behind another.
		case j.p.works(n):
			hands = append(hands, n)
		case !j.p.scheduled(n):
			others = append(others, n)
		case j.used(n):
			// Its jobs take long to end, so that begins early.
			if draining < j.p.DrainAhead && j.take(n) {
				draining++
			}
		case free > 0 && draining < max(j.p.DrainAhead, wide):
			if j.take(n) {
				free--
				draining++
				j.count(n)
			}
		}
	}
	j.batch(others, free)
	j.batch(hands, 4*max(1, j.p.PerCall)) // They keep working, and take no place.
}

// phase decides about the task as a whole, when no node goes anywhere.
func (j *judge) phase() {
	// An image that must not be assigned any more, and an xCAT that does not keep up, are
	// no reason to go on.
	if !j.stops() {
		if j.p.Drain && !j.w.Mute.IsZero() && j.now.Sub(j.w.Mute) > mute {
			j.turns(Stopping, task.Why{Code: reason.QueueSilent})
			return
		}
		if !j.w.Down.IsZero() && j.now.Sub(j.w.Down) > mute {
			j.turns(Stopping, task.Why{Code: reason.XCATSilent})
			return
		}
		for i := range j.p.Nodes {
			n := &j.p.Nodes[i]
			at := j.r.Nodes[n.Name]
			if why := j.w.Wrong[n.To]; why != nil && j.p.Assign && !at.State.Final() && at.State != Held {
				j.turns(Stopping, task.Why{Code: reason.Changed, About: n.To})
				return
			}
			if did := at.Did[Give]; did.Why.Code == reason.TooSlow {
				j.turns(Stopping, did.Why)
				return
			}
		}
	}
	var waiting, held, going, bad int
	for i := range j.p.Nodes {
		n := j.p.Nodes[i].Name
		switch at := j.r.Nodes[n]; at.State {
		case Waiting:
			waiting++
		case Held:
			held++
		case Ready:
		case Failed:
			bad++
			if j.w.Hooks[NodeFailed] && j.r.Hooks[hookKey(NodeFailed, []string{n})].Times == 0 && j.hooking() < hooks {
				j.hook(NodeFailed, n)
			}
		case Skipped:
			bad++
		default:
			going++
		}
	}
	if going > 0 || j.asked || len(j.doing) > 0 || len(j.order) > 0 {
		return
	}
	switch {
	case waiting+held == 0 || j.r.Phase == Aborting:
		e := task.Event{What: task.Ended, Result: task.OK}
		switch {
		case j.r.Phase == Aborting:
			e.Result, e.Code, e.About = task.Stopped, j.r.Why.Code, j.r.Why.About
		case bad > 0:
			e.Result = task.Broke
		}
		j.end(Done, e)
	case j.r.Phase == Stopping:
		j.end(Stopped, task.Event{What: task.Turns, To: string(Paused), Code: j.r.Why.Code, About: j.r.Why.About})
	case held > 0 && (waiting == 0 || j.r.Phase == Canary && j.hand()):
		j.end(Stopped, task.Event{What: task.Turns, To: string(Resting)})
	}
}

// hooking counts the hooks for single nodes that run or are about to.
func (j *judge) hooking() int {
	c := 0
	for _, d := range j.doing {
		if d.On == NodeFailed {
			c++
		}
	}
	for _, k := range j.order {
		if k.on == NodeFailed {
			c++
		}
	}
	return c
}

// end has this process stop, after the hooks for that.
func (j *judge) end(on string, e task.Event) {
	if j.w.Hooks[on] && j.r.Hooks[on].Times == 0 {
		j.hook(on, "")
		return
	}
	j.events = append(j.events, e)
	j.over = true
}

// String is for tests and logs.
func (w Work) String() string { return fmt.Sprintf("%s %s %v", w.Verb, w.Image, w.Nodes) }
