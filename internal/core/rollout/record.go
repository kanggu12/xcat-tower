package rollout

import (
	"slices"
	"time"

	"github.com/kanggu12/xcat-tower/internal/core/reason"
	"github.com/kanggu12/xcat-tower/internal/core/task"
)

// What a task can be asked for.
const (
	Pause  = "pause"
	Resume = "resume"
	Skip   = "skip-canary" // Go on without the nodes that go first.
	Abort  = "abort"
)

// The times that hooks are for.
const (
	Before     = "task.before"
	CanaryDone = "canary.done"
	NodeFailed = "node.failed"
	Done       = "task.done"
	Stopped    = "task.stopped"
)

// Verb is something that is done to nodes, or for them.
type Verb string

// The verbs.
const (
	Out      Verb = "out"      // Take them out of the scheduler.
	Return   Verb = "return"   // Give them back to it.
	Give     Verb = "assign"   // Assign them their image.
	Undo     Verb = "unassign" // Assign them what they had.
	Leave    Verb = "leave"    // Make them ready to go down.
	Restart  Verb = "boot"
	Halt     Verb = "off"
	Prepare  Verb = "ready" // Make them ready to work.
	Copy     Verb = "copy"  // Copy an osimage to a service node.
	RunHooks Verb = "hook"
)

// Result is how something that was done to a node went.
type Result struct {
	At  time.Time
	Why task.Why // Without a code it went well.
	// Times is how often it was done since the node came to its state.
	Times int
}

// OK reports whether it was done and went well.
func (r Result) OK() bool { return r.Times > 0 && r.Why.Code == "" }

// At is where a node is, by what is written down.
type At struct {
	State State
	Since time.Time
	Then  State    // What comes after Returning, Undoing and Mending.
	Why   task.Why // Of the state, or of Then.
	Did   map[Verb]Result

	In     bool   // It has a place among those on their way.
	Had    string // The osimage it was assigned before it got its image.
	Boots  string // The boot that it was in when it was last written down.
	Left   bool   // It was made ready to go down, and has not been made ready to work since.
	Booted bool   // It was told to restart.
	Back   bool   // It has been restarted since the task began, by whomever.
	Right  bool   // It was seen to run what it is to run.
	Tries  int    // How often somebody gave it back to the scheduler on its way.
	Checks int    // How often it began to be made ready since it was told to restart.
	Was    string // Why the scheduler gave it no jobs before the task took it, or "". It goes back like that.
}

// Run is where a task is, by what is written down.
type Run struct {
	Phase   Phase
	Why     task.Why // Why it stops or has stopped.
	Nodes   map[string]*At
	Owner   int             // How many processes have had it.
	OwnerAt time.Time       // Since when this one has.
	Request string          // The last thing that it was asked for and knows of.
	Passed  bool            // The first nodes were ready, or go without.
	Cuts    map[string]bool // The nodes whose jobs may be ended.
	Result  string          // "" until it has ended.
	Hooks   map[string]Result
	Copied  map[string]Result // How copying an osimage to a service node went, since this process has the task.
	Copying []string          // The service nodes that get one just now.
	// Failures are the nodes that failed though they were well before, and Readies those
	// that are ready, since the task last went on.
	Failures, Readies int
	lost              int       // Nodes that failed since then, whatever they were like.
	given             time.Time // When nodes last went to Assigning.
	plan              map[string]*Node
}

// Fold adds up the events of a task.
func Fold(p *Plan, events []task.Event) *Run {
	r := &Run{Phase: Canary, Nodes: make(map[string]*At, len(p.Nodes)), Hooks: map[string]Result{}, Copied: map[string]Result{},
		Cuts: map[string]bool{}, plan: make(map[string]*Node, len(p.Nodes))}
	if p.Canary == 0 {
		r.Phase, r.Passed = Window, true
	}
	for i := range p.Nodes {
		n := &p.Nodes[i]
		r.Nodes[n.Name], r.plan[n.Name] = &At{State: Waiting}, n
		if n.Cut {
			r.Cuts[n.Name] = true
		}
	}
	for _, e := range events {
		r.Add(e)
	}
	return r
}

// Add adds one event.
func (r *Run) Add(e task.Event) {
	switch e.What {
	case task.Started:
		r.Owner, r.OwnerAt = e.Owner, e.At
		r.back(e.At)
		delete(r.Hooks, Before) // What it looks at can have changed since.
		clear(r.Copied)
		r.Copying = nil
	case task.Does:
		r.Copying = append(r.Copying, e.On)
	case task.Asked:
		r.asked(e)
	case task.Turns:
		r.Phase, r.Why = Phase(e.To), task.Why{Code: e.Code, About: e.About}
		if r.Phase == Window {
			r.Passed, r.Readies = true, 0
		}
	case task.Goes:
		for _, name := range e.Nodes {
			if at := r.Nodes[name]; at != nil {
				r.goes(r.plan[name], at, e)
			}
		}
	case task.Did:
		if Verb(e.Verb) == Copy {
			k := copyKey(e.On, e.To)
			r.Copying = slices.DeleteFunc(r.Copying, func(s string) bool { return s == e.On })
			r.Copied[k] = Result{At: e.At, Why: task.Why{Code: e.Code, About: e.About}, Times: r.Copied[k].Times + 1}
			return
		}
		for _, name := range e.Nodes {
			if at := r.Nodes[name]; at != nil {
				at.did(Verb(e.Verb), e.At, e.Failed[name])
				at.Right = at.Right || Verb(e.Verb) == Prepare && at.State == Checking // Which comes after that was looked at.
			}
		}
	case task.Hooked:
		key := hookKey(e.On, e.Nodes)
		r.Hooks[key] = Result{At: e.At, Why: task.Why{Code: e.Code, About: e.About}, Times: r.Hooks[key].Times + 1}
	case task.Ended:
		r.Result = e.Result
	}
}

// back has nothing be later than a time at which it was read. The clock was set back then,
// and what is known from now on would be older than what it has to follow.
func (r *Run) back(now time.Time) {
	now = now.Add(-1) // It was before this process.
	for _, at := range r.Nodes {
		if at.Since.After(now) {
			at.Since = now
		}
		for v, d := range at.Did {
			if d.At.After(now) {
				d.At = now
				at.Did[v] = d
			}
		}
	}
	for k, h := range r.Hooks {
		if h.At.After(now) {
			h.At = now
			r.Hooks[k] = h
		}
	}
	if r.given.After(now) {
		r.given = now
	}
}

// hookKey is what the result of a hook is kept under: its time, and the node of one that
// is for a node.
func hookKey(on string, nodes []string) string {
	if len(nodes) == 1 {
		return on + " " + nodes[0]
	}
	return on
}

// copyKey is what the result of a copy is kept under.
func copyKey(server, image string) string { return server + " " + image }

func (at *At) did(v Verb, when time.Time, why task.Why) {
	if at.Did == nil {
		at.Did = map[Verb]Result{}
	}
	at.Did[v] = Result{At: when, Why: why, Times: at.Did[v].Times + 1}
}

// Has returns the nodes that the task keeps for itself, and where they are. running is
// whether a process is at it. A task that has stopped lets go of those that it has not
// touched: whoever takes them finds them as they were.
func (r *Run) Has(running bool) map[string]State {
	has := map[string]State{}
	if r.Result != "" {
		return has
	}
	for name, at := range r.Nodes {
		if !at.State.Final() && (running || at.State != Waiting) {
			has[name] = at.State
		}
	}
	return has
}

// asked is what a request changes.
func (r *Run) asked(e task.Event) {
	r.Request = e.Request
	if r.Phase == Aborting { // There is no way back from that.
		return
	}
	switch e.About {
	case Pause:
		if r.Phase == Canary || r.Phase == Window {
			r.Phase, r.Why = Stopping, task.Why{Code: reason.Aborted, About: e.By}
		}
	case Abort:
		r.Phase, r.Why = Aborting, task.Why{Code: reason.Aborted, About: e.By}
	case Resume, Skip:
		if e.About == Skip {
			r.Passed = true
		}
		if r.Phase = Canary; r.Passed {
			r.Phase = Window
		}
		r.Why = task.Why{}
		// That was said for the jobs that there were then. Now it holds for those that
		// were counted anew.
		clear(r.Copied)
		clear(r.Cuts)
		for _, n := range e.Nodes {
			r.Cuts[n] = true
		}
		// Whoever has it go on has seen what went wrong.
		r.Failures, r.Readies, r.lost = 0, 0, 0
		delete(r.Hooks, CanaryDone)
		delete(r.Hooks, Stopped)
	}
}

// goes has a node go on to a state.
func (r *Run) goes(n *Node, at *At, e task.Event) {
	last := at.State
	// What was done in the last state says nothing about this one.
	at.State, at.Since, at.Then, at.Did = State(e.To), e.At, State(e.Then), nil
	at.Why = task.Why{Code: e.Code, About: e.About}
	if boot, ok := e.Boots[n.Name]; ok {
		at.Boots = boot
	}
	switch at.State {
	case Waiting:
		if at.In, at.Left = false, false; e.Code == reason.GivenBack {
			at.Tries++
		}
	case Draining:
		if at.Was = ""; e.Code == reason.WasOut {
			at.Was = e.About
		}
	case Assigning:
		at.In, at.Had = true, e.Had[n.Name]
		r.given = e.At
	case Leaving:
		at.In, at.Left = true, true
	case Booting:
		at.In, at.Booted, at.Checks = true, true, 0
	case Halting:
		at.In = true
	case Checking:
		at.Back = at.Boots != n.Boot
		at.Checks++
		if last != Held && last != Checking && last != Returning { // One that somebody has switched on takes no place.
			at.In = true
		}
	case Returning: // From Mending, or it never was about to go down.
		at.Left = false
	case Held:
		at.Checks = 0
		if at.In = false; !n.ByHand && n.Well { // Its BMC should have done it.
			r.Failures++
		}
	case Ready:
		at.In = false
		r.Readies++
	case Failed:
		at.In = false
		r.lost++
		if n.Well && e.Code != reason.ServerSilent { // That says nothing about the nodes of others.
			r.Failures++
		}
	case Skipped:
		at.In = false
	}
}
