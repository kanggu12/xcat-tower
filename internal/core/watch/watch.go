// Package watch decides what to tell about a cluster that is looked at again and again:
// what is new, and what is over. Whatever stays as it is is told once.
package watch

import (
	"cmp"
	"slices"
	"strings"
	"time"
)

// Format is the version of what is remembered between two looks.
const Format = 1

// What a finding is about. The names are part of --json and of what hooks are given.
const (
	Node = "node" // A node, in one of the states that need a look.
	Out  = "out"  // A node that the scheduler gives no jobs, and nobody means it to.
	Task = "task" // A task that does not go on by itself.
	Room = "room" // The folder of the images is almost full.
	Read = "read" // Something that could not be asked.
)

// Unknown is the state of a node of which nobody can tell how it is.
const Unknown = "unknown"

// Finding is something that somebody should look at.
type Finding struct {
	What  string    `json:"what"`
	Name  string    `json:"name"`            // The node, the task, the folder, or what could not be asked.
	State string    `json:"state,omitempty"` // Of a node or a task, in the words of --json.
	Code  string    `json:"code,omitempty"`  // Why.
	About string    `json:"about,omitempty"`
	Since time.Time `json:"since"` // When it was found first.

	// As is how it was when it was told, or "". Over: it is not so any more, and nobody was
	// told that yet.
	As   string `json:"told,omitempty"`
	Over bool   `json:"over,omitempty"`

	// Wait is how long it has to be so before it is anything to look at, where that is long:
	// a node that starts is fine for a while. Until then it is Early, and nobody is told.
	Wait  time.Duration `json:"-"`
	Early bool          `json:"early,omitempty"`
}

// is how it is, for telling whether something else has to be told about it.
func (f Finding) is() string { return f.State + " " + f.Code }

// key is what it is about.
func (f Finding) key() [2]string { return [2]string{f.What, f.Name} }

// Shown are the findings that somebody should look at now.
func (m Memory) Shown() []Finding {
	return slices.DeleteFunc(slices.Clone(m.Found), func(f Finding) bool { return f.Over || f.Early })
}

// Memory is what was found when the cluster was looked at last.
type Memory struct {
	Format int       `json:"format"`
	At     time.Time `json:"at"`
	Found  []Finding `json:"found"`
}

// Change is what has to be told.
type Change struct{ New, Gone []Finding }

// Empty reports whether there is nothing to tell.
func (c Change) Empty() bool { return len(c.New)+len(c.Gone) == 0 }

// Next puts together what was found before and what is found now. unsure reports whether
// nobody can tell just now whether something from before is still so: it stays then. What
// is new is told when it has been so for as long as after. A node that misses one question
// is nothing that anybody has to get up for.
func (m Memory) Next(now []Finding, unsure func(Finding) bool, at time.Time, after time.Duration) (Memory, Change) {
	next, c := Memory{Format: Format, At: at}, Change{}
	left := map[[2]string]Finding{}
	for _, f := range now {
		left[f.key()] = f
	}
	keep := func(f Finding) {
		f.Early = !f.Over && at.Sub(f.Since) < f.Wait
		next.Found = append(next.Found, f)
		switch {
		case f.Over:
			c.Gone = append(c.Gone, f)
		case !f.Early && f.is() != f.As && at.Sub(f.Since) >= after:
			c.New = append(c.New, f)
		}
	}
	for _, b := range m.Found {
		f, ok := left[b.key()]
		delete(left, b.key())
		switch {
		// There is no news about what they were told of. Another one that nobody can tell about
		// any more is trouble of its own, or it would never be told.
		case !ok && unsure(b), ok && f.State == Unknown && b.State != Unknown && b.is() == b.As && !b.Over:
			next.Found = append(next.Found, b)
		case !ok && b.As == "": // Nobody has heard of it.
		case !ok:
			if b.Over = true; b.is() != b.As { // What is over is what they were told of.
				b.State, b.Code, _ = strings.Cut(b.As, " ")
				b.About = ""
			}
			keep(b)
		case f.is() == b.is() && !b.Over, b.As == "" && !b.Early && f.Wait == 0:
			// One that nobody has heard of is as old as its first trouble, whatever it says
			// now: a sick node can give another reason at each look.
			f.Since, f.As = b.Since, b.As
			keep(f)
		default: // It is another thing now, or the same again.
			f.Since, f.As = at, b.As
			keep(f)
		}
	}
	for _, f := range now { // In the order in which they were found.
		if _, ok := left[f.key()]; ok {
			f.Since = at
			keep(f)
		}
	}
	return next, c
}

// Told is the memory after a change was told.
func (m Memory) Told(c Change) Memory {
	told, gone := map[[2]string]bool{}, map[[2]string]bool{}
	for _, f := range c.New {
		told[f.key()] = true
	}
	for _, f := range c.Gone { // One that is over and is not in here has yet to be told.
		gone[f.key()] = true
	}
	m.Found = slices.DeleteFunc(slices.Clone(m.Found), func(f Finding) bool { return f.Over && gone[f.key()] })
	for i, f := range m.Found {
		if told[f.key()] {
			m.Found[i].As = f.is()
		}
	}
	return m
}

// Group is what is the same about several.
type Group struct {
	What  string    `json:"what"`
	Names []string  `json:"names"`
	State string    `json:"state,omitempty"`
	Code  string    `json:"code,omitempty"`
	About string    `json:"about,omitempty"`
	Since time.Time `json:"since"` // Of the one that was found first.
}

// Groups puts those together that are the same but for their names.
func Groups(all []Finding) []Group {
	type same struct{ what, state, code, about string }
	at := map[same]int{}
	groups := []Group{}
	for _, f := range all {
		k := same{f.What, f.State, f.Code, f.About}
		i, ok := at[k]
		if !ok {
			i, at[k] = len(groups), len(groups)
			groups = append(groups, Group{What: f.What, State: f.State, Code: f.Code, About: f.About, Since: f.Since})
		}
		g := &groups[i]
		if g.Names = append(g.Names, f.Name); f.Since.Before(g.Since) {
			g.Since = f.Since
		}
	}
	order := []string{Read, Room, Node, Out, Task}
	slices.SortStableFunc(groups, func(a, b Group) int {
		return cmp.Compare(slices.Index(order, a.What), slices.Index(order, b.What))
	})
	return groups
}
