// Package queue is what a scheduler says about a node.
package queue

import (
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

// Out reports whether the node gets no new jobs.
func (n Node) Out() bool {
	for _, flag := range strings.Split(n.State, "+") {
		if strings.HasSuffix(flag, "*") {
			return true // It does not answer. Newer versions write NOT_RESPONDING.
		}
		switch strings.TrimRight(flag, "*~#!%$@^-") {
		case "DOWN", "DRAIN", "DRAINED", "DRAINING", "FAIL", "FAILING", "NOT_RESPONDING":
			return true
		}
	}
	return false
}

// Busy reports whether the scheduler says that jobs have the node.
func (n Node) Busy() bool {
	for _, flag := range strings.Split(n.State, "+") {
		switch strings.TrimRight(flag, "*~#!%$@^-") {
		case "ALLOCATED", "MIXED", "COMPLETING":
			return true
		}
	}
	return false
}
