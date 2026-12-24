package report

import (
	"cmp"
	"fmt"
	"io"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/charmbracelet/x/ansi"

	"github.com/kanggu12/xcat-tower/internal/core/nodes"
	"github.com/kanggu12/xcat-tower/internal/core/state"
	"github.com/kanggu12/xcat-tower/internal/engine/look"
	"github.com/kanggu12/xcat-tower/internal/front/i18n"
	"github.com/kanggu12/xcat-tower/internal/front/mark"
)

// Text writes for people.
type Text struct {
	W     io.Writer
	Host  string
	ASCII bool // For a terminal that cannot draw the signs.
}

// group is nodes that are in one state for one reason.
type group struct {
	state state.State
	why   string
	names []string
}

// groups gathers the nodes that somebody should look at, the worst state first.
func groups(v *look.View) []group {
	type key struct {
		state state.State
		why   string
	}
	found := map[key][]string{}
	for _, n := range v.Nodes {
		if n.State.NeedsLook() {
			k := key{n.State, i18n.Why(n.Why)}
			found[k] = append(found[k], n.Name)
		}
	}
	all := make([]group, 0, len(found))
	for k, names := range found {
		slices.SortFunc(names, nodes.Compare)
		all = append(all, group{k.state, k.why, names})
	}
	slices.SortFunc(all, func(a, b group) int {
		return cmp.Or(cmp.Compare(a.state, b.state), cmp.Compare(a.why, b.why))
	})
	return all
}

// lines puts names into lines of about the given width, as ranges.
func lines(names []string, width int) []string {
	var all []string
	cur := ""
	for _, item := range nodes.Fold(names) {
		if cur != "" && ansi.StringWidth(cur)+1+ansi.StringWidth(item) > width {
			all, cur = append(all, cur+","), ""
		}
		if cur != "" {
			cur += ","
		}
		cur += item
	}
	return append(all, cur)
}

// Status writes what needs a look and what the nodes are assigned.
func (t Text) Status(v *look.View) {
	head := []string{t.Host}
	if v.Version != "" {
		head = append(head, "xCAT "+v.Version)
	}
	fmt.Fprintln(t.W, strings.Join(append(head, i18n.N("head.nodes", len(v.Nodes))), "  "))
	if len(v.Nodes) == 0 {
		fmt.Fprintln(t.W, "\n"+i18n.T("nodes.none"))
		return
	}
	fmt.Fprintln(t.W)
	if look := groups(v); len(look) == 0 {
		fmt.Fprintln(t.W, i18n.T("look.none"))
	} else {
		fmt.Fprintln(t.W, i18n.T("look.title"))
		t.groups(look)
	}
	fmt.Fprintln(t.W)
	t.assigned(v)
	if line := Scheduler(v); line != "" {
		fmt.Fprintln(t.W, "\n"+line)
	}
}

// Scheduler is one line about the scheduler, or "" where there is none.
func Scheduler(v *look.View) string {
	if v.QueueErr != nil {
		return i18n.T("scheduler.unknown", i18n.Why(v.QueueErr))
	}
	if v.Scheduler == "" {
		return ""
	}
	busy, out := 0, 0
	for _, n := range v.Nodes {
		q, _ := n.Queue.Get()
		if q.Jobs > 0 {
			busy++
		}
		if q.Out() {
			out++
		}
	}
	return i18n.T("scheduler.line", SchedulerName(v.Scheduler), i18n.Count(busy), i18n.Count(out))
}

// SchedulerName is a scheduler as it writes itself.
func SchedulerName(kind string) string {
	if kind == "slurm" {
		return "Slurm"
	}
	return kind
}

// Jobs is a node's cell for its jobs.
func Jobs(n look.Node) string {
	q, ok := n.Queue.Get()
	switch {
	case ok:
		return i18n.Count(q.Jobs)
	case n.Queue.IsNone():
		return "-"
	}
	return "?"
}

func (t Text) groups(all []group) {
	var rows [][]string
	width := 0
	for _, g := range all {
		for i, l := range lines(g.names, 40) {
			row := []string{" ", l, "", ""}
			if i == 0 {
				row = []string{mark.Of(g.state, t.ASCII), l, i18n.State(g.state), g.why}
			}
			rows, width = append(rows, row), max(width, ansi.StringWidth(l))
		}
	}
	for _, r := range rows {
		fmt.Fprintln(t.W, strings.TrimRight(fmt.Sprintf("  %s %s  %s  %s", r[0], pad(r[1], width), r[2], r[3]), " "))
	}
}

func pad(s string, width int) string {
	return s + strings.Repeat(" ", max(0, width-ansi.StringWidth(s)))
}

// assigned writes a line for each osimage that nodes are given.
func (t Text) assigned(v *look.View) {
	counts := Counts(v)
	if len(counts) == 1 && counts[""] != nil {
		fmt.Fprintln(t.W, i18n.T("images.none"))
		return
	}
	var rows [][]string
	for _, name := range slices.SortedFunc(maps.Keys(counts), nodes.Compare) {
		c, all, match := counts[name], 0, ""
		var rest []string
		for s := state.Unread; s <= state.Unassigned; s++ {
			all += c[s]
			if c[s] > 0 && s != state.Same && s != state.Unassigned {
				rest = append(rest, i18n.T("images.count", i18n.Count(c[s]), i18n.State(s)))
			}
		}
		if name == "" {
			name = i18n.T("images.nobody")
		} else {
			match = i18n.Count(c[state.Same])
		}
		rows = append(rows, []string{name, i18n.Count(all), match, strings.Join(rest, ", ")})
	}
	table(t.W, "", []column{{i18n.T("images.title"), false}, {i18n.T("col.nodes"), true}, {i18n.T("col.match"), true}, {"", false}}, rows)
}

// Counts is how many nodes are in each state, by the osimage they are assigned.
func Counts(v *look.View) map[string]map[state.State]int {
	counts := map[string]map[state.State]int{}
	for _, n := range v.Nodes {
		if counts[n.Assigned] == nil {
			counts[n.Assigned] = map[state.State]int{}
		}
		counts[n.Assigned][n.State]++
	}
	return counts
}

// Nodes writes a line for each node.
func (t Text) Nodes(v *look.View) {
	if len(v.Nodes) == 0 {
		fmt.Fprintln(t.W, i18n.T("nodes.none"))
		return
	}
	sorted := slices.SortedFunc(slices.Values(v.Nodes), func(a, b look.Node) int { return nodes.Compare(a.Name, b.Name) })
	jobs := v.Scheduler != "" || v.QueueErr != nil
	var rows [][]string
	for _, n := range sorted {
		running, up := "", ""
		if r, ok := n.Running.Get(); ok {
			running, up = r.Image, Age(v.At.Sub(r.Since))
			if r.Disk {
				running = i18n.State(state.Disk)
			}
		}
		// The name twice in a line hides the lines where they differ. After a new
		// packimage the name is the same and what it runs is not.
		if running == n.Assigned && running != "" && n.State != state.Reboot && n.State != state.Different {
			running = i18n.T("nodes.same")
		}
		why := i18n.Why(n.Why)
		if n.State == state.Different && running != "" && running != n.Assigned {
			why = "" // The column with what it runs says so.
		}
		row := []string{mark.Of(n.State, t.ASCII) + " " + n.Name, i18n.State(n.State), n.Assigned, running, up, why}
		if jobs {
			row = slices.Insert(row, 4, Jobs(n))
		}
		rows = append(rows, row)
	}
	cols := []column{{"  " + i18n.T("col.node"), false}, {i18n.T("col.state"), false}, {i18n.T("col.assigned"), false},
		{i18n.T("col.running"), false}, {i18n.T("col.up"), true}, {i18n.T("col.why"), false}}
	if jobs {
		cols = slices.Insert(cols, 4, column{i18n.T("col.jobs"), true})
	}
	table(t.W, "", cols, rows)
}

// Age writes a length of time in its largest unit.
func Age(d time.Duration) string {
	switch {
	case d < time.Minute:
		return i18n.T("age.now")
	case d < time.Hour:
		return i18n.T("age.minutes", int(d.Minutes()))
	case d < 48*time.Hour:
		return i18n.T("age.hours", int(d.Hours()))
	}
	return i18n.T("age.days", int(d.Hours()/24)) // From two days on, so there is no form for one.
}
