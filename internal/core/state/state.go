// Package state decides what to say about a node, from what is known about it.
package state

import (
	"errors"
	"time"

	"github.com/kanggu12/xcat-tower/internal/core/fact"
	"github.com/kanggu12/xcat-tower/internal/core/reason"
)

// State is what a node is doing, compared with what it is told to do.
type State int

// The states, in the order they are listed: what needs somebody first.
const (
	Unread     State = iota // Nobody asked yet.
	Unknown                 // It was asked and there is no answer that settles it.
	NoAnswer                // It is on, or should be, and does not answer.
	Different               // It started after it was given the image, and runs another one.
	Misplaced               // A boot would not give it the image that xCAT's database names.
	Reboot                  // Its next boot gives it the image it is assigned.
	Settings                // The right image, started with other kernel arguments.
	Booting                 // On its way up.
	Off                     // Its BMC says so.
	Same                    // It runs the image it is assigned.
	Disk                    // It runs from a disk.
	Unassigned              // It has no osimage.
)

// names are part of the --json output and do not change.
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
	Root   Root   // Where its root came from, by that line.
	Slurmd bool   // Slurm's daemon runs on it.
	UEFI   bool   // It was started by UEFI, and not by a BIOS.
}

// Facts is everything a node is judged by. What was not asked stays unknown.
type Facts struct {
	Assigned   string             // The osimage in xCAT's database, or "".
	Installs   bool               // That osimage installs a disk.
	Statelite  bool               // Nodes keep some of its files elsewhere.
	Mounted    bool               // Nodes mount its folder, and nothing is packed.
	AssignedID fact.Of[string]    // The IMAGEUUID of that osimage as it is packed now. None: it is not packed.
	SameFolder fact.Of[bool]      // The node was started from that osimage's folder.
	BootFile   fact.Of[string]    // The osimage the node's boot file names. None: it has no boot file.
	BootArgs   string             // What that file has on the kernel command line, or "" when that was not read.
	Loads      fact.Of[bool]      // The kernel and the initrd that a boot loads are those of the image.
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

// ahead is how far a time can lie in the future and still be believed: clocks
// differ by a little. A time further off was written by another clock, or read in
// another time zone, and says nothing.
const ahead = 2 * time.Minute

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
	case unpacked(f):
		return Misplaced
	}
	next := placement(f)
	if f.Installs { // It runs from memory and is told to install a disk.
		if next == Same {
			return Reboot
		}
		return next
	}
	same, known := runs(f, run).Get()
	switch {
	case !known:
		return Unknown
	case same && next == Misplaced:
		return Misplaced // Right for now; its next boot gives it something else.
	case same && len(MissingArgs(run.Args, f.KernelArgs))+len(ExtraArgs(run.Args, f.BootArgs)) > 0:
		return Settings
	case same:
		return Same
	case next != Same:
		return next
	}
	// It runs something else. That is expected as long as it has not started since
	// it was given the image; after that something is wrong.
	at, ok := f.Placed.Get()
	if ok && !run.Since.IsZero() && run.Since.After(at.Add(fetchToKernel)) {
		return Different
	}
	return Reboot
}

// runs reports whether a node runs the image it is assigned, as that is now. A
// name decides nothing: two osimages can have the same files, and one name has a
// new build after every packimage.
func runs(f Facts, run Running) fact.Of[bool] {
	if run.Args != "" && run.Root.Statelite != f.Statelite {
		return fact.Some(false) // The same files can be started in both ways.
	}
	if f.Mounted {
		return f.SameFolder // The folder is what it runs, so there is one build of it.
	}
	if id, ok := f.AssignedID.Get(); ok && run.ID != "" {
		return fact.Some(id == run.ID)
	}
	// Without both numbers another folder still is another image. The same folder
	// can hold another build by now.
	if fact.Is(f.SameFolder, false) {
		return fact.Some(false)
	}
	return fact.Unknown[bool](nil)
}

// unpacked reports whether nothing is packed under the name that a node is assigned,
// so that no boot can give it.
func unpacked(f Facts) bool { return !f.Installs && !f.Mounted && f.AssignedID.IsNone() }

// Starts reports whether the next boot of a node gives it what it is assigned. It
// does not depend on an answer of the node: this is what somebody wants to know before
// switching it on.
func Starts(f Facts) fact.Of[bool] {
	run, answered := f.Running.Get()
	switch {
	case f.Assigned == "", run.Disk:
		return fact.Some(true) // Nothing to compare.
	case unpacked(f):
		return fact.Some(false)
	case f.Installs && f.BootFile.IsNone() && !answered:
		return fact.Some(true) // Installed, and starts from its disk.
	}
	switch placement(f) {
	case Same:
		return fact.Some(true)
	case Misplaced:
		return fact.Some(false)
	}
	return fact.Unknown[bool](f.BootFile.Why())
}

// placement compares the assignment with what a boot gives the node: its boot file,
// and the kernel that this makes it load. Same means that they agree.
func placement(f Facts) State {
	switch {
	case !f.BootFile.Known():
		return Unknown
	case !fact.Is(f.BootFile, f.Assigned), fact.Is(f.Loads, false):
		return Misplaced
	}
	return Same
}

// silent is the state of a node that has not said what it runs.
func silent(f Facts) State {
	since := f.Now.Sub(f.StatusAt)
	switch {
	case fact.Is(f.Power, false):
		return Off
	case unheard(f.Running.Why()):
		return Unknown // Also of one that is assigned nothing: that it could not be asked must show.
	case f.Assigned == "":
		return Unassigned // There is nothing that it should be running.
	case errIsNotAsked(f.Running) && !f.Power.Known():
		return Unread
	case starting[f.Status] && !f.StatusAt.IsZero() && since > -ahead && since < bootWindow:
		return Booting
	case errIsNotAsked(f.Running):
		return Unread
	}
	return NoAnswer
}

// unheard reports whether the node may have been fine: the question never reached
// it, or the answer that came was not understood.
func unheard(why error) bool {
	var r *reason.Reason
	return errors.As(why, &r) && (r.Code == reason.AskFailed || r.Code == reason.Unreadable)
}

func errIsNotAsked(r fact.Of[Running]) bool { return r.Why() == fact.ErrNotAsked }
