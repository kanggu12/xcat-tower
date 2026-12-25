// Package queue is what a scheduler says about a node.
package queue

import (
	"cmp"
	"slices"
	"strings"

	"github.com/kanggu12/xcat-tower/internal/core/fact"
)

// Node is a node in the scheduler.
type Node struct {
	State  string // In the scheduler's own words: "IDLE+DRAIN".
	Reason string // Why it was taken out, and by whom: "broken disk [root@...]".
	// Jobs is how many jobs have the node now. It is unknown when the scheduler says
	// that the node is in use and shows none.
	Jobs fact.Of[int]
}

// marks are what older versions write behind a state in place of a flag of its own.
const marks = "*~#!%$@^-"

// has reports whether the state of the node has one of some flags.
func (n Node) has(flags ...string) bool {
	return slices.ContainsFunc(strings.Split(n.State, "+"), func(f string) bool {
		return slices.Contains(flags, strings.TrimRight(f, marks))
	})
}

// marked reports whether the state has one of some characters behind it.
func (n Node) marked(chars string) bool {
	return slices.ContainsFunc(strings.Split(n.State, "+"), func(f string) bool {
		return strings.ContainsAny(f[len(strings.TrimRight(f, marks)):], chars)
	})
}

// Out reports whether the node gets no new jobs. This is for people to look at: a node
// that is down can be back at any moment. Before a restart it is Drain that counts.
func (n Node) Out() bool {
	return n.Drain() || n.Silent() || n.has("DOWN", "FAIL", "FAILING")
}

// Busy reports whether the scheduler says that jobs have the node.
func (n Node) Busy() bool { return n.has("ALLOCATED", "MIXED", "COMPLETING") }

// Drain reports whether the node gets no new jobs until somebody gives it back. Nothing
// else keeps jobs away: Slurm takes a node that is only down back by itself, as soon as
// its daemon is there again.
func (n Node) Drain() bool { return n.has("DRAIN", "DRAINED", "DRAINING") }

// Down reports whether the scheduler has given the node up.
func (n Node) Down() bool { return n.has("DOWN") }

// Silent reports whether the node's daemon does not answer.
func (n Node) Silent() bool { return n.has("NOT_RESPONDING") || n.marked("*") }

// Unfit reports whether the node has less memory or fewer cores or cards than Slurm was
// told. Slurm refuses to have such a node back.
func (n Node) Unfit() bool { return n.has("INVALID_REG") }

// Restarts reports whether Slurm itself is about to restart the node, or does so now.
func (n Node) Restarts() bool {
	return n.has("REBOOT", "REBOOT_REQUESTED", "REBOOT_ISSUED") || n.marked("@^")
}

// Was is why a node gets no jobs that a task may take all the same: another one has left it
// out, or Slurm has it down. It is "" for one that is in service.
func (n Node) Was() string {
	switch {
	case n.Marked() != "":
		return n.Words()
	case n.Down():
		return cmp.Or(n.said(), own[0])
	}
	return ""
}

// Takes reports whether the scheduler can give the node jobs.
func (n Node) Takes() bool { return !n.Drain() && !n.Down() && !n.Silent() && !n.Unfit() && !n.Out() }

// Words is the reason without who gave it and when.
func (n Node) Words() string {
	text := strings.TrimSpace(n.Reason)
	if i := strings.LastIndex(text, " ["); i >= 0 && strings.HasSuffix(text, "]") && strings.Contains(text[i:], "@") {
		text = text[:i]
	}
	return strings.TrimSpace(text)
}

// program is what the reasons start with that this program gives.
const program = "xcat-tower "

// Mark is the reason that a task gives for the nodes that it takes out. It is how they
// are known again: only what this program took out is given back by it.
func Mark(task, why string) string { return program + task + ": " + why }

// Ours reports whether a reason is one that a task of this program gives.
func Ours(reason string) bool { return strings.HasPrefix(reason, program) }

// Marked is the task that took the node out, or "" when it was somebody else.
func (n Node) Marked() string {
	if !n.Drain() {
		return ""
	}
	// Newer versions of Slurm put words of their own behind a reason that is there.
	rest, ok := strings.CutPrefix(n.Words(), program)
	task, _, colon := strings.Cut(rest, ":")
	if !ok || !colon || strings.ContainsAny(task, " \t") {
		return ""
	}
	return task
}

// own are the words that Slurm itself gives when a node is down, and those that such
// words begin with.
var (
	own = []string{"Not responding", "Node unexpectedly rebooted", "First Registration", "reboot timed out",
		"ResumeTimeout reached"}
	ownStart = []string{"Low RealMemory", "Low TmpDisk", "Low socket*core*thread count", "Low CPUs", "gres/",
		"Reported active features ", "RestrictedCoresPerGPU"}
)

// said is the reason, or "" when there is none.
func (n Node) said() string {
	if words := n.Words(); words != "(null)" && words != "none" {
		return words
	}
	return ""
}

// Alone is why the scheduler gives the node no jobs although nobody has told it that, or "".
func (n Node) Alone() string {
	if n.Takes() || n.Restarts() || n.ByHand() || n.Marked() != "" || n.Drain() && n.said() == "" {
		return ""
	}
	return cmp.Or(n.said(), n.State)
}

// ByHand reports whether somebody has said why the node is out. Every part of the reason
// has to be Slurm's to be no word of a person's.
func (n Node) ByHand() bool {
	words := n.said()
	if words == "" {
		return false
	}
	return slices.ContainsFunc(strings.Split(words, " : "), func(part string) bool {
		part = strings.TrimSpace(part)
		return !slices.Contains(own, part) && !slices.ContainsFunc(ownStart, func(s string) bool { return strings.HasPrefix(part, s) })
	})
}
