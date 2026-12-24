// Package task is what the program writes down about its own work, and what can be
// told from that. It neither reads nor writes: machine/store does.
//
// A task is work of this program, such as making an image. What users run on the
// nodes are jobs.
package task

import (
	"strconv"
	"strings"
	"time"

	"github.com/kanggu12/xcat-tower/internal/core/reason"
)

// Format is the version of the records. A program that finds a higher one leaves
// them alone.
const Format = 1

// The kinds of tasks.
const (
	Build  = "build"  // Make an image from an osimage definition.
	Commit = "commit" // Make one from another image, with changes.
	Prune  = "prune"  // Delete images.

	Assign   = "assign"       // Give nodes an osimage, and leave them as they run.
	Deploy   = "deploy"       // Give nodes an osimage, and restart them into it.
	Rollback = "rollback"     // Give nodes back what they had before another task.
	PowerOn  = "power on"     // Start nodes that are off.
	PowerOff = "power off"    // Switch nodes off.
	Reboot   = "power reboot" // Restart nodes.
	Ready    = "ready"        // Make sure that nodes can work.
	Recover  = "recover"      // Give nodes back to the scheduler that have come up by themselves.
)

// Plan is what a task is to do. It is written once, before anything is done.
type Plan struct {
	Format  int       `json:"format"`
	ID      string    `json:"id"` // "t47".
	Kind    string    `json:"kind"`
	At      time.Time `json:"at"`
	By      string    `json:"by"`      // Who asked for it, by the name from before sudo.
	Host    string    `json:"host"`    // The management node.
	Command []string  `json:"command"` // As it was typed.
	Program string    `json:"program"` // The version of xcat-tower.
	Images  []string  `json:"images"`  // The osimages that it makes or deletes.
	From    string    `json:"from,omitempty"`
	Nodes   int       `json:"nodes,omitempty"` // How many nodes it does something to.
	Of      string    `json:"of,omitempty"`    // The task that it does again or takes back.
	Note    string    `json:"note,omitempty"`
}

// The things that events say.
const (
	Started = "started" // A process has taken the task. Owner is its number.
	Begins  = "begins"  // A step is about to be done.
	Done    = "done"    // It was done.
	Failed  = "failed"  // It was not.
	Says    = "says"    // Something about the step that is worth to keep.
	Asked   = "asked"   // Somebody asked the task for something, and it knows.
	Ended   = "ended"   // Nothing more will happen. Result says how it went.
)

// The things that the events of a task say in which many nodes are on their way at the
// same time.
const (
	Goes   = "goes"   // Nodes go on to a state. It is there before anything of that state is done.
	Does   = "does"   // Something is about to be done that is for no single node, and takes long.
	Did    = "did"    // Something was done to nodes, and Failed has those that it did not work for.
	Turns  = "turns"  // The task as a whole goes on to another state.
	Hooked = "hooked" // A command of the site was run.
)

// The results.
const (
	OK      = "done"
	Broke   = "failed"
	Stopped = "stopped" // Somebody asked for it.
)

// Event is one line of a task's record. It is on the disk before what it announces
// is done.
type Event struct {
	Seq    int       `json:"seq"`
	At     time.Time `json:"at"`
	What   string    `json:"event"`
	Step   string    `json:"step,omitempty"`
	Owner  int       `json:"owner,omitempty"`
	By     string    `json:"by,omitempty"`
	Code   string    `json:"code,omitempty"` // Why, as a reason.Reason has it.
	About  string    `json:"about,omitempty"`
	Result string    `json:"result,omitempty"`

	// Of the events in which nodes are on their way.
	Nodes  []string          `json:"nodes,omitempty"`  // Of a request: those whose jobs may be ended.
	To     string            `json:"to,omitempty"`     // The state they go on to, or the task.
	Then   string            `json:"then,omitempty"`   // The state after that one, when that is settled already.
	Boots  map[string]string `json:"boots,omitempty"`  // The boot that each node was in just then.
	Had    map[string]string `json:"had,omitempty"`    // The osimage that each was assigned just then.
	Verb   string            `json:"verb,omitempty"`   // What was done.
	Failed map[string]Why    `json:"failed,omitempty"` // For which nodes it did not work.
	On     string            `json:"on,omitempty"`     // The time that a hook is for, or the service node that something is copied to.
	// Request is the file with what was asked for. A process that takes over reads only
	// those after it.
	Request string `json:"request,omitempty"`
}

// Why is a reason as the records have it.
type Why struct {
	Code  string `json:"code"`
	About string `json:"about,omitempty"`
}

// Why is the reason that an event gives, or nil.
func (e Event) Why() error {
	if e.Code == "" {
		return nil
	}
	return reason.New(e.Code, e.About)
}

// Step is one part of the work.
type Step struct {
	Name  string
	Began time.Time
	Ended time.Time // Zero while it is being done, and when nobody knows how it ended.
	Err   error
	Says  string // The last thing worth to keep about it.
}

// State is what the events of a task add up to.
type State struct {
	Owner  int // How many processes have had it.
	Steps  []Step
	Began  time.Time
	Ended  time.Time
	Result string // "" until it has ended.
	Err    error  // Why it did not go well.
	Asked  string // What it was asked for last.
	// Phase is what a task that is about nodes was last said to be doing: "paused", for one,
	// and then Err says why.
	Phase string
}

// Fold adds the events up.
func Fold(events []Event) State {
	var s State
	for _, e := range events {
		last := len(s.Steps) - 1
		switch e.What {
		case Started:
			if s.Owner = e.Owner; s.Began.IsZero() {
				s.Began = e.At
			}
		case Begins:
			s.Steps = append(s.Steps, Step{Name: e.Step, Began: e.At})
		case Says:
			if last >= 0 {
				s.Steps[last].Says = e.About
			}
		case Done, Failed:
			if last >= 0 && s.Steps[last].Name == e.Step {
				s.Steps[last].Ended, s.Steps[last].Err = e.At, e.Why()
			}
		case Turns:
			s.Phase, s.Err = e.To, e.Why()
		case Asked:
			s.Asked = e.About
			if e.About != "pause" { // Whatever else it is asked for has it go on.
				s.Phase, s.Err = "", nil
			}
		case Ended:
			s.Ended, s.Result, s.Err = e.At, e.Result, e.Why()
		}
	}
	return s
}

// Number is the number in an ID, or 0 when it is none.
func Number(id string) int {
	digits, ok := strings.CutPrefix(id, "t")
	n, err := strconv.Atoi(digits)
	if !ok || err != nil || n < 1 || ID(n) != id { // "t007" is no other way to say t7.
		return 0
	}
	return n
}

// ID is the name of the task with a number.
func ID(n int) string { return "t" + strconv.Itoa(n) }
