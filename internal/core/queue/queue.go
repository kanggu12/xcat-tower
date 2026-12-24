// Package queue is what a scheduler says about a node.
package queue

import "strings"

// Node is a node in the scheduler.
type Node struct {
	State  string // In the scheduler's own words: "IDLE+DRAIN".
	Reason string // Why it was taken out, and by whom: "broken disk [root@...]".
	Jobs   int    // Jobs that have the node now.
}

// Out reports whether the node gets no new jobs.
func (n Node) Out() bool {
	for _, flag := range strings.Split(n.State, "+") {
		// "DOWN*" is one that does not answer either.
		switch strings.TrimRight(flag, "*~#!%$@^-") {
		case "DOWN", "DRAIN", "DRAINED", "DRAINING", "FAIL", "FAILING", "NOT_RESPONDING":
			return true
		}
	}
	return false
}
