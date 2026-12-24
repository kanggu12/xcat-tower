// Package boot follows how far nodes come when they start, by the lines that the servers
// which start them leave in their logs.
package boot

import (
	"cmp"
	"slices"
	"strings"
	"time"

	"github.com/kanggu12/xcat-tower/internal/core/reason"
)

// Step is how far a node has come. Each follows from the one before.
type Step int

// The steps of a node that starts from the network.
const (
	Nowhere  Step = iota
	On            // It was switched on or restarted.
	Asks          // It asks for an address.
	Address       // It has one.
	Loader        // It has its boot loader.
	File          // It has its boot file, which names the kernel.
	Kernel        // It has the kernel,
	Initrd        // and the initrd.
	System        // The initrd runs.
	Root          // It has its root image.
	Leaves        // The initrd is done, and the root image takes over.
	Services      // The root image runs postscripts.
	Done          // They are done.
)

// String is the name of a step in --json.
func (s Step) String() string {
	return [...]string{"nowhere", "on", "asks", "address", "loader", "boot-file", "kernel", "initrd", "system", "root", "leaves", "services", "done"}[s]
}

// Event is something that a log has about a node.
type Event struct {
	At   time.Time
	Step Step
	What string // An address, a file, a postscript, or what went wrong.
	Bad  string // What went wrong, a code of a Reason, or "".
	Sent int64  // How much of a file it was sent, or 0.

	// Quiet: nothing has gone wrong that a log has. It is what the start has come to last.
	Quiet bool

	offer bool // It was only offered.
	ends  bool // A postscript has ended.
}

// silent is what it is called when a start ends at a step and nothing has gone wrong there.
var silent = map[Step]string{On: reason.NoRequest, Asks: reason.NoOffer, Address: reason.LoadsNothing, Loader: reason.NoBootFile, File: reason.NoKernelYet, Kernel: reason.NoInitrd,
	Initrd: reason.KernelSilent, System: reason.NoRoot, Root: reason.RootStuck, Leaves: reason.SystemSilent, Services: reason.InScript}

// Start is the last start of a node.
type Start struct {
	Events []Event // In the order in which they happened.
	Tries  int     // How often it has loaded its boot loader without coming any further.
}

// Last finds the last start in what the logs have about a node.
func Last(all []Event) Start {
	all = slices.Clone(all)
	slices.SortStableFunc(all, func(a, b Event) int { // Several logs, which know only seconds.
		return cmp.Or(a.At.Compare(b.At), cmp.Compare(a.Step, b.Step))
	})
	s := Start{}
	furthest := Nowhere
	for _, e := range all {
		switch {
		case e.Step == On:
			// "Off" and "on" of one restart, and a start that nobody has seen the beginning of,
			// have nothing in between.
			s, furthest = Start{}, Nowhere
		case e.Step == Loader && furthest >= Kernel:
			// It starts by itself, or somebody has pressed its button. The addresses that it asked
			// for since the last thing that only a start can do belong to this one.
			i := len(s.Events)
			for i > 0 && s.Events[i-1].Step <= Address && e.At.Sub(s.Events[i-1].At) < time.Minute {
				i--
			}
			s, furthest = Start{Events: slices.Clone(s.Events[i:])}, Nowhere
		}
		if e.Step == Loader {
			s.Tries++
		}
		s.Events = append(s.Events, e)
		furthest = max(furthest, e.Step)
	}
	return s
}

// Furthest is the last step that it came to.
func (s Start) Furthest() Step {
	f := Nowhere
	for _, e := range s.Events {
		f = max(f, e.Step)
	}
	return f
}

// At is when it came to a step first, or zero.
func (s Start) At(step Step) time.Time {
	for _, e := range s.Events {
		if e.Step == step && !e.offer {
			return e.At
		}
	}
	return time.Time{}
}

// Heard is when a log has had something about it last, or zero.
func (s Start) Heard() time.Time {
	if len(s.Events) == 0 {
		return time.Time{}
	}
	return s.Events[len(s.Events)-1].At
}

// Wrong is what went wrong where the start has ended, the first one first: an event with
// a code for each. A start that is done and has nothing wrong has none.
func (s Start) Wrong() []Event {
	furthest := s.Furthest()
	if furthest == Nowhere {
		return nil
	}
	var bad []Event
	known := map[string]bool{}
	for _, e := range s.Events {
		if e.Bad == "" || slices.ContainsFunc(bad, func(b Event) bool { return b.Bad == e.Bad && b.What == e.What }) {
			continue
		}
		// What went wrong before it went on is over: a file that it got when it asked again. A
		// postscript that has failed stays so.
		if e.Step == furthest || e.Step >= Services {
			bad = append(bad, e)
			known[e.Bad] = true
		}
	}
	bad = slices.DeleteFunc(bad, func(e Event) bool { // It says less about the same thing.
		return e.Bad == reason.BootFailed && (known[reason.PostFailed] || known[reason.NoPostscript]) ||
			e.Bad == reason.InitrdSays && (known[reason.FileRefused] || known[reason.FileShort])
	})
	if len(bad) > 0 || furthest == Done {
		return bad
	}
	end := Event{At: s.Heard(), Step: furthest, Bad: silent[furthest], Quiet: true}
	switch furthest {
	case Asks:
		for _, e := range s.Events {
			switch {
			case e.offer:
				end.Bad, end.What = reason.NotAccepted, e.What
			case end.Bad == reason.NoOffer && e.Step == Asks && e.What != "": // The server says no.
				end.What, end.Quiet = e.What, false
			}
		}
	case Address:
		for _, e := range s.Events {
			if e.Step == Address {
				end.What = e.What
			}
		}
	case Services:
		for _, e := range s.Events { // The last one that has begun, and not ended.
			if e.Step == Services && !e.ends {
				end.What = e.What
			} else if e.ends && e.What == end.What {
				end.What = ""
			}
		}
	}
	return []Event{end}
}

// Whole adds what the size of the files tells: one of which a node was sent only a part.
// size returns how large a file was at a time, or -1 when it is not known.
func (s *Start) Whole(size func(file string, at time.Time) int64) {
	for i, e := range s.Events {
		if e.Sent > 0 && e.Bad == "" && size(e.What, e.At) > e.Sent {
			// It may have asked for it again, and got all of it.
			if !slices.ContainsFunc(s.Events[i+1:], func(l Event) bool { return l.What == e.What && l.Sent >= size(l.What, e.At) }) {
				s.Events[i].Bad = reason.FileShort
			}
		}
	}
}

// Who is how the logs name a node.
type Who struct {
	Name string   // Without a domain.
	MACs []string // In lower case, with colons.
	IPs  []string
}

// MACs reads xCAT's mac attribute: "02:..!name|02:..!*NOIP*".
func MACs(attribute string) []string {
	var all []string
	for one := range strings.SplitSeq(attribute, "|") {
		one, _, _ = strings.Cut(strings.TrimSpace(one), "!")
		if one = strings.ToLower(strings.ReplaceAll(one, "-", ":")); one != "" {
			all = append(all, one)
		}
	}
	return all
}
