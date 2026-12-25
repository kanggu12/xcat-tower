// Package rollout decides what happens next to nodes that get an image, are restarted or
// are given back to the scheduler. It neither reads nor does anything: it is given what
// is written down, what was seen and what time it is, and says what to write, to do and
// to read. So days with thousands of nodes can be gone through in a test.
package rollout

import (
	"time"
)

// State is where a node is on its way.
type State string

// The states. Those up to Mending are on the way; the rest is where it can end.
const (
	Waiting   State = "waiting"   // Nothing was changed.
	Draining  State = "draining"  // It is taken out of the scheduler, and its jobs come to their end.
	Assigning State = "assigning" // It is given its image.
	Leaving   State = "leaving"   // It is made ready to go down: its filesystems, for one.
	Booting   State = "booting"   // It is told to restart, and has not come back yet.
	Checking  State = "checking"  // It is back, and is made ready to work.
	Returning State = "returning" // It is given back to the scheduler. Then has what comes next.
	Undoing   State = "undoing"   // It is assigned what it had before. Then has what comes in the end.
	Halting   State = "halting"   // It is told to switch itself off, and is not off yet.
	Mending   State = "mending"   // It was made ready to go down and stays up, so it is made ready to work again.

	Held    State = "held"    // It has its image, and somebody has to switch it on.
	Ready   State = "ready"   // It runs what it should and can work, or is off when that was asked for.
	Failed  State = "failed"  // It does not. When it was told to restart, it is still out of the scheduler.
	Skipped State = "skipped" // Nothing was changed, and nothing will be.
)

// Final reports whether nothing more happens to a node in this state.
func (s State) Final() bool { return s == Ready || s == Failed || s == Skipped }

// Phase is what the task as a whole is doing.
type Phase string

// The phases. In the first four a process is at work.
const (
	Canary   Phase = "canary"   // The first nodes are on their way, and no others.
	Window   Phase = "window"   // The others follow.
	Stopping Phase = "stopping" // No more nodes are taken. Those on their way go to the end of it.
	Aborting Phase = "aborting" // The same, and those that have not been restarted go back.
	Paused   Phase = "paused"   // It has stopped, and can go on.
	Resting  Phase = "held"     // All that is left are nodes that somebody has to switch on.
)

// Plan is what a task does to its nodes. It is written once, and holds to the end.
type Plan struct {
	Task  string `json:"task"` // Its ID, which is on every node that it takes out.
	Nodes []Node `json:"nodes"`

	// What is done to a node, in this order. Without any of it, nodes that are up are
	// made ready to work.
	Drain  bool `json:"drain"`  // Take it out of the scheduler, and wait for its jobs.
	Assign bool `json:"assign"` // Give it an image.
	Boot   bool `json:"boot"`   // Restart it.
	Off    bool `json:"off"`    // Switch it off in place of all that. It stays out of the scheduler.

	Back       bool `json:"back"`        // Give it back to the scheduler when it is ready.
	Canary     int  `json:"canary"`      // How many nodes go first. 0: none, all go at once.
	StopThere  bool `json:"stop_there"`  // Stop when those are ready.
	Fanout     int  `json:"fanout"`      // How many are on their way at the same time.
	DrainAhead int  `json:"drain_ahead"` // How many are out of the scheduler and still have jobs.
	StopAfter  int  `json:"stop_after"`  // How many failures are too many.
	PerCall    int  `json:"per_call"`    // How many nodes one nodeset is given.
	// ServerFanout is how many may be on their way behind one service node. 0: as many as at all.
	ServerFanout int `json:"server_fanout,omitempty"`
	// Copies: service nodes have files of their own, and images are copied to them.
	Copies bool `json:"copies,omitempty"`

	DrainWait   time.Duration `json:"drain_wait"`
	BootTimeout time.Duration `json:"boot_timeout"`
	PostTimeout time.Duration `json:"post_timeout"`
	NoStatus    bool          `json:"no_status"` // xCAT does not write down how far nodes are.
	// AnyPosts: a node goes on although postscripts of xCAT's have failed on it. Its steps decide.
	AnyPosts bool `json:"any_postscripts,omitempty"`
	// Roots are the folders of the osimages that nodes get. It is how one is known that has no build.
	Roots map[string]string `json:"roots,omitempty"`
}

// Node is a node as it was when the task was asked for.
type Node struct {
	Name string `json:"name"`
	To   string `json:"to"`    // The osimage that it is to run.
	ToID string `json:"to_id"` // Its build. "" is one that is not known, and then it is not compared.
	TFTP string `json:"tftp"`  // Where its boot files are.
	// Servers are the service nodes that it is started and reached by.
	Servers []string `json:"servers,omitempty"`
	Profile string   `json:"profile,omitempty"`

	// How it can be handled.
	Mgt       string `json:"mgt,omitempty"`        // What xCAT turns it on and off with.
	UEFI      bool   `json:"uefi,omitempty"`       // It was started by UEFI, and has to be again.
	ByHand    bool   `json:"by_hand,omitempty"`    // Somebody switches it on.
	Stay      bool   `json:"stay,omitempty"`       // It runs its image already. It is only assigned that.
	Disk      bool   `json:"disk,omitempty"`       // It starts from its disk, and has to again.
	Outside   bool   `json:"outside,omitempty"`    // The scheduler does not have it.
	Apart     string `json:"apart,omitempty"`      // Why somebody else has it out of the scheduler. It stays out.
	Leave     bool   `json:"leave,omitempty"`      // There is something to do before it goes down.
	LeaveMust bool   `json:"leave_must,omitempty"` // It stays up when that fails.
	InNode    bool   `json:"in_node,omitempty"`    // It can be restarted from within when its BMC is silent.

	// What it was like.
	Well     bool   `json:"well"`                // It answered. Failures of others say nothing about the image.
	Busy     bool   `json:"busy,omitempty"`      // It had jobs.
	Cut      bool   `json:"cut,omitempty"`       // Somebody has counted it among those whose jobs may be ended.
	First    bool   `json:"first,omitempty"`     // Somebody has named it to go first.
	Again    bool   `json:"again,omitempty"`     // It is restarted even if it runs the image already.
	Had      string `json:"had,omitempty"`       // The osimage it was assigned.
	Ran      string `json:"ran,omitempty"`       // The osimage it ran,
	RanID    string `json:"ran_id,omitempty"`    // and its build.
	Boot     string `json:"boot,omitempty"`      // The boot it was in.
	StatusAt string `json:"status_at,omitempty"` // When xCAT had last heard about it, in its own words.
}

// scheduled reports whether the scheduler has a say about a node.
func (p *Plan) scheduled(n *Node) bool { return p.Drain && !n.Outside && !n.Stay }

// works reports whether a node keeps working while the task does what it can with it: it is
// only assigned something, and nothing goes down.
func (p *Plan) works(n *Node) bool { return n.Stay || n.ByHand && !p.Off }
