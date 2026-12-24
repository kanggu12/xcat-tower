// Package state decides what to say about a node, from what is known about it.
package state

import (
	"time"

	"github.com/kanggu12/xcat-tower/internal/core/fact"
)

// State is what a node is doing, compared with what it is told to do.
type State int

// The states, in the order they are listed: what needs somebody first.
const (
	Unread     State = iota // Nobody asked yet.
	Unknown                 // It was asked and there is no answer that settles it.
	NoAnswer                // It is on, or should be, and does not answer.
	Different               // It started after it was given the image, and runs another one.
	Misplaced               // xCAT's database and the node's boot file name different images.
	Reboot                  // Its next boot gives it the image it is assigned.
	Settings                // The right image, started with other kernel arguments.
	Booting                 // On its way up.
	Off                     // Its BMC says so.
	Same                    // It runs the image it is assigned.
	Disk                    // It runs from a disk.
	Unassigned              // It has no osimage.
)

// names are part of the --json output: they do not change with the language.
var names = [...]string{"unread", "unknown", "no-answer", "different", "misplaced", "reboot-pending",
	"settings-pending", "booting", "off", "match", "disk", "unassigned"}

func (s State) String() string { return names[s] }

// NeedsLook reports whether somebody should look at a node in this state now. A
// pending reboot is no fault until it has been pending for long.
func (s State) NeedsLook() bool {
	switch s {
	case Unknown, NoAnswer, Different, Misplaced:
		return true
	}
	return false
}

// Running is what a node itself says it runs.
type Running struct {
	Image  string // The osimage it was packed as, IMAGENAME.
	ID     string // IMAGEUUID: new at every packimage, so it tells two builds of one name apart.
	BootID string // The kernel's own number for this boot.
	Since  time.Time
	Disk   bool   // Its root is on a disk.
	Args   string // The kernel command line.
	Slurmd bool   // Slurm's daemon runs on it.
}

// Facts is everything a node is judged by. What was not asked stays unknown.
type Facts struct {
	Assigned   string             // The osimage in xCAT's database, or "".
	Installs   bool               // That osimage installs a disk.
	AssignedID fact.Of[string]    // The IMAGEUUID of that osimage as it is packed now. None: it is not packed.
	BootFile   fact.Of[string]    // The osimage the node's boot file names. None: it has no boot file.
	Placed     fact.Of[time.Time] // When what it is assigned was last changed: the boot file or the image.
	KernelArgs string             // What that osimage adds to the kernel command line.
	Running    fact.Of[Running]   // Unknown when the node did not answer.
	Power      fact.Of[bool]      // What its BMC says.
	Status     string             // What xCAT last heard: "booted", "netbooting", ...
	StatusAt   time.Time          // When.
	Now        time.Time
}

// bootWindow is how long a node that is starting may take before it counts as
// not answering. Large machines test their memory for many minutes.
const bootWindow = 30 * time.Minute

// fetchToKernel is the time between a node reading its boot file and its kernel
// counting from zero. An assignment made in between reaches it at the next boot.
const fetchToKernel = 2 * time.Minute

// starting are the words xCAT writes while a node goes from power on to booted.
var starting = map[string]bool{"powering-on": true, "netbooting": true, "booting": true, "postbooting": true, "installing": true}

// Judge returns the state of a node.
func Judge(f Facts) State {
	run, answered := f.Running.Get()
	if !answered {
		return silent(f)
	}
	// What it runs is certain. A node on a disk is never compared with an image.
	switch {
	case run.Disk:
		return Disk
	case f.Assigned == "":
		return Unassigned
	case f.Installs:
		// It runs from memory and is told to install a disk at its next boot.
		return Reboot
	case f.AssignedID.IsNone():
		return Misplaced // Nothing is packed under that name, so no boot can give it.
	}
	placed := placement(f)
	// Without both numbers only a different name says something: a build that was
	// packed again has the same one.
	same := fact.Is(f.AssignedID, run.ID)
	if (!f.AssignedID.Known() || run.ID == "") && (run.Image == "" || run.Image == f.Assigned) {
		return Unknown
	}
	if same {
		switch {
		case placed == Misplaced:
			return Misplaced // Right for now; its next boot gives it something else.
		case len(MissingArgs(run.Args, f.KernelArgs)) > 0:
			return Settings
		}
		return Same
	}
	if placed != Same {
		return placed
	}
	// It runs something else. That is expected as long as it has not started since
	// it was given the image; after that something is wrong.
	at, ok := f.Placed.Get()
	if ok && !run.Since.IsZero() && run.Since.After(at.Add(fetchToKernel)) {
		return Different
	}
	return Reboot
}

// placement compares the assignment with the boot file, which is what a node
// really gets. Same means that they agree.
func placement(f Facts) State {
	switch {
	case !f.BootFile.Known():
		return Unknown
	case fact.Is(f.BootFile, f.Assigned):
		return Same
	}
	return Misplaced
}

// silent is the state of a node that has not said what it runs.
func silent(f Facts) State {
	switch {
	case errIsNotAsked(f.Running) && !f.Power.Known():
		return Unread
	case fact.Is(f.Power, false):
		return Off
	case starting[f.Status] && !f.StatusAt.IsZero() && f.Now.Sub(f.StatusAt) < bootWindow:
		return Booting
	case errIsNotAsked(f.Running):
		return Unread
	}
	return NoAnswer
}

func errIsNotAsked(r fact.Of[Running]) bool { return r.Why() == fact.ErrNotAsked }
