//go:build linux

package tui

import (
	"context"
	"slices"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"

	"github.com/kanggu12/xcat-tower/internal/core/image"
	"github.com/kanggu12/xcat-tower/internal/core/rollout"
	"github.com/kanggu12/xcat-tower/internal/core/task"
	"github.com/kanggu12/xcat-tower/internal/engine/work"
	"github.com/kanggu12/xcat-tower/internal/front/mark"
	"github.com/kanggu12/xcat-tower/internal/front/report"
	"github.com/kanggu12/xcat-tower/internal/machine/store"
)

// Records are what the screen reads of tasks and images. The store has all of it.
type Records interface {
	Unended() ([]*store.Task, error)
	Tasks() ([]*store.Task, error)
	Task(id string) (*store.Task, error)
	Nodes(id string) (*rollout.Plan, error)
	Events(id string) ([]task.Event, error)
	File(id, name string) ([]byte, error)
	Images() (map[string]*image.Record, error)
	Deletions() (map[string]*image.Deletion, error)
}

// Desk is what the screen works with, next to the cluster that it shows.
type Desk struct {
	Records Records
	// Do runs a command line of this program and returns what it says. The screen changes
	// nothing in any other way: whatever it does, somebody could have typed, and has gone
	// through the same checks.
	Do func(ctx context.Context, args ...string) (exit int, says string)
	// Why there is none of this, or nil.
	Why error
	// Demo: there is no cluster, and nothing begins.
	Demo bool
	// How many go first and how many at once when nobody says it, and what comes after those
	// that go first. Zero: not known.
	Canary, Fanout int
	After          string
}

// job is a task, and for one whose nodes are on their way how they stand.
type job struct {
	*store.Task
	plan *rollout.Plan // nil for a task that does nothing to nodes.
	run  *rollout.Run
	says []string // The last lines that its programs wrote.
}

// went is how far it has come.
func (j job) went() mark.Went { return report.Went(j.Task) }

// count is how many of its nodes are in a state.
func (j job) count(s rollout.State) int {
	n := 0
	for _, at := range j.run.Nodes {
		if at.State == s {
			n++
		}
	}
	return n
}

// deskMsg is what the records say.
type deskMsg struct {
	live    []job // Those that have not ended, the last one first.
	past    []job // Every one. nil: that was not asked for.
	one     *job  // The task whose page is open.
	records map[string]*image.Record
	gone    map[string]*image.Deletion
	err     error
}

const (
	// seldom is how many seconds lie between two looks at every task there was. At those that
	// go on the screen looks each second.
	seldom = 5
	// stale is how old the state of the nodes may get while a task changes them.
	stale = 60 * time.Second
	// tail is how many lines of what programs wrote are kept for the page of a task.
	tail = 200
)

// records reads them in the background.
func (m *model) records() tea.Cmd {
	if m.o.Desk == nil || m.o.Desk.Why != nil || m.looking {
		return nil
	}
	m.looking = true
	from, page, id := m.o.Desk.Records, m.page, m.task
	every := page == tasks && (m.past == nil || m.ticks%seldom == 0)
	return func() tea.Msg {
		msg, err := read(from, every, page, id)
		msg.err = err
		return msg
	}
}

func read(from Records, every bool, at page, id string) (msg deskMsg, err error) {
	found, err := from.Unended()
	if err != nil {
		return msg, err
	}
	slices.Reverse(found)
	for _, k := range found {
		j, err := rolling(from, k)
		if err != nil {
			return msg, err
		}
		msg.live = append(msg.live, j)
	}
	if every {
		all, err := from.Tasks()
		if err != nil {
			return msg, err
		}
		msg.past = []job{}
		for _, k := range all { // Where the nodes of those are matters only once one is opened.
			msg.past = append(msg.past, job{Task: k})
		}
	}
	if at == progress {
		k, err := from.Task(id)
		if err != nil {
			return msg, err
		}
		j, err := rolling(from, k)
		if err != nil {
			return msg, err
		}
		if text, err := from.File(id, work.Output); err == nil {
			lines := strings.Split(strings.TrimRight(string(text), "\n"), "\n")
			j.says = lines[max(0, len(lines)-tail):]
		}
		msg.one = &j
	}
	if at == builds {
		if msg.records, err = from.Images(); err != nil {
			return msg, err
		}
		msg.gone, err = from.Deletions()
	}
	return msg, err
}

// rolling adds up where the nodes of a task are.
func rolling(from Records, k *store.Task) (job, error) {
	j := job{Task: k}
	if k.Nodes == 0 {
		return j, nil
	}
	var err error
	if j.plan, err = from.Nodes(k.ID); err != nil || j.plan == nil {
		return j, err
	}
	events, err := from.Events(k.ID)
	if err != nil {
		return j, err
	}
	j.run = rollout.Fold(j.plan, events)
	return j, nil
}

// heardDesk takes what the records say.
func (m model) heardDesk(msg deskMsg) (tea.Model, tea.Cmd) {
	m.looking, m.deskErr = false, msg.err
	if msg.err != nil {
		return m, nil
	}
	// A task that has ended has changed nodes, and what is on the screen is from before.
	over := slices.ContainsFunc(m.live, func(j job) bool {
		return !slices.ContainsFunc(msg.live, func(k job) bool { return k.ID == j.ID })
	})
	m.live = msg.live
	if msg.past != nil {
		m.past = msg.past
	}
	if msg.one != nil && msg.one.ID == m.task {
		m.one = msg.one
	}
	if msg.records != nil {
		m.made, m.gone = msg.records, msg.gone
	}
	works := slices.ContainsFunc(m.live, func(j job) bool { return j.Running && j.plan != nil })
	if !m.reading && m.whole && (over || works && m.now().Sub(m.view.At) > stale) {
		return m, m.read()
	}
	return m, nil
}
