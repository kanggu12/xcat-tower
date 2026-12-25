package report

import (
	"cmp"
	"errors"
	"fmt"
	"io"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/charmbracelet/x/ansi"

	"github.com/kanggu12/xcat-tower/internal/core/nodes"
	"github.com/kanggu12/xcat-tower/internal/core/reason"
	"github.com/kanggu12/xcat-tower/internal/core/state"
	"github.com/kanggu12/xcat-tower/internal/engine/look"
	"github.com/kanggu12/xcat-tower/internal/front/mark"
	"github.com/kanggu12/xcat-tower/internal/front/words"
)

// Text writes for people.
type Text struct {
	W     io.Writer
	Host  string
	ASCII bool   // For a terminal that cannot draw the signs.
	Range string // The noderange that was asked for, or "".
	Wide  int    // How long the longest name of a step is.
}

// Group is nodes that are in one state for one reason.
type Group struct {
	State state.State
	Why   string
	Names []string
}

// Look gathers the nodes that somebody should look at, the worst state first.
func Look(v *look.View) []Group {
	type key struct {
		state state.State
		why   string
	}
	found := map[key][]string{}
	for _, n := range v.Nodes {
		if n.NeedsLook() {
			why := words.Why(n.Why)
			if n.Late {
				why = strings.TrimSuffix(words.T("look.late", age(v.At.Sub(n.Placed)))+", "+why, ", ")
			}
			k := key{n.State, why}
			if n.Blind && !n.State.NeedsLook() {
				k.state = state.Unknown // It runs what it should, and what it starts next is not known.
			}
			found[k] = append(found[k], n.Name)
		}
	}
	all := make([]Group, 0, len(found))
	for k, names := range found {
		slices.SortFunc(names, nodes.Compare)
		all = append(all, Group{k.state, k.why, names})
	}
	slices.SortFunc(all, func(a, b Group) int {
		return cmp.Or(cmp.Compare(a.State, b.State), cmp.Compare(a.Why, b.Why))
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
	fmt.Fprintln(t.W, strings.Join(append(head, words.N("head.nodes", len(v.Nodes))), "  "))
	if len(v.Nodes) == 0 {
		fmt.Fprintln(t.W, "\n"+t.none())
		return
	}
	fmt.Fprintln(t.W)
	if look := Look(v); len(look) == 0 {
		fmt.Fprintln(t.W, words.T("look.none"))
	} else {
		fmt.Fprintln(t.W, words.T("look.title"))
		t.groups(look)
	}
	fmt.Fprintln(t.W)
	t.assigned(v)
	if line := Scheduler(v); line != "" {
		fmt.Fprintln(t.W, "\n"+line)
	}
	if line := BootFiles(v); line != "" {
		fmt.Fprintln(t.W, "\n"+line)
	}
}

// BootFiles is one line about the boot files on service nodes, or "". Their nodes
// can be right for now, and what they start next is not known.
func BootFiles(v *look.View) string {
	on := map[string][]string{} // By the service node.
	for _, n := range v.Unread() {
		if !n.Blind {
			var r *reason.Reason
			errors.As(n.Boot.Image.Why(), &r)
			on[r.About] = append(on[r.About], n.Name)
		}
	}
	var parts []string
	for _, server := range slices.SortedFunc(maps.Keys(on), nodes.Compare) {
		parts = append(parts, words.T("boot.on", strings.Join(nodes.Fold(on[server]), ","), server))
	}
	if len(parts) == 0 {
		return ""
	}
	return words.T("boot.unread", strings.Join(parts, "; "))
}

// Scheduler is one line about the scheduler, or "" where there is none.
func Scheduler(v *look.View) string {
	if v.QueueErr != nil {
		return words.T("scheduler.unknown", words.Why(v.QueueErr))
	}
	if v.Scheduler == "" {
		return ""
	}
	all, busy, out := 0, 0, 0
	for _, n := range v.Nodes {
		q, ok := n.Queue.Get()
		if !ok {
			continue
		}
		all++
		if jobs, ok := q.Jobs.Get(); jobs > 0 || !ok && q.Busy() {
			busy++
		}
		if q.Out() {
			out++
		}
	}
	return words.T("scheduler.line", SchedulerName(v.Scheduler), words.Count(busy), words.Count(all), words.Count(out))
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
		if jobs, ok := q.Jobs.Get(); ok {
			return words.Count(jobs)
		}
	case n.Queue.IsNone():
		return "-"
	}
	return "?"
}

func (t Text) groups(all []Group) {
	var rows [][]string
	width, stands := 0, 0
	for _, g := range all {
		stands = max(stands, ansi.StringWidth(words.State(g.State)))
		for i, l := range lines(g.Names, 40) {
			row := []string{" ", l, "", ""}
			if i == 0 {
				row = []string{mark.Of(g.State, t.ASCII), l, words.State(g.State), g.Why}
			}
			rows, width = append(rows, row), max(width, ansi.StringWidth(l))
		}
	}
	for _, r := range rows {
		fmt.Fprintln(t.W, strings.TrimRight(fmt.Sprintf("  %s %s  %s  %s", r[0], pad(r[1], width), pad(r[2], stands), r[3]), " "))
	}
}

func pad(s string, width int) string {
	return s + strings.Repeat(" ", max(0, width-ansi.StringWidth(s)))
}

// assigned writes a line for each osimage that nodes are given.
func (t Text) assigned(v *look.View) {
	counts := Counts(v)
	if len(counts) == 1 && counts[""] != nil {
		fmt.Fprintln(t.W, words.T("images.none"))
		return
	}
	var rows [][]string
	for _, name := range slices.SortedFunc(maps.Keys(counts), nodes.Compare) {
		c, all, match := counts[name], 0, ""
		var rest []string
		for s := state.Unread; s <= state.Unassigned; s++ {
			all += c[s]
			if c[s] > 0 && s != state.Same && s != state.Unassigned {
				rest = append(rest, words.T("images.count", words.Count(c[s]), words.State(s)))
			}
		}
		if name == "" {
			name = words.T("images.nobody")
		} else {
			match = words.Count(c[state.Same])
		}
		rows = append(rows, []string{name, words.Count(all), match, strings.Join(rest, ", ")})
	}
	table(t.W, "", []column{{words.T("images.title"), false}, {words.T("col.nodes"), true}, {words.T("col.match"), true}, {"", false}}, rows)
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

// none says that there is no node to show.
func (t Text) none() string {
	if t.Range != "" {
		return words.T("nodes.norange", t.Range)
	}
	return words.T("nodes.none")
}

// Nodes writes a line for each node.
func (t Text) Nodes(v *look.View) {
	if len(v.Nodes) == 0 {
		fmt.Fprintln(t.W, t.none())
		return
	}
	sorted := slices.SortedFunc(slices.Values(v.Nodes), func(a, b look.Node) int { return nodes.Compare(a.Name, b.Name) })
	jobs := v.Scheduler != "" || v.QueueErr != nil
	var rows [][]string
	for _, n := range sorted {
		running, up := "", ""
		if r, ok := n.Running.Get(); ok {
			running, up = cmp.Or(n.Runs, words.State(state.Unknown)), age(v.At.Sub(r.Since))
			if r.Disk {
				running = words.State(state.Disk)
			}
		}
		// The name twice in a line hides the lines where they differ. The name alone
		// does not make it the same: every packimage puts another build under it.
		if n.State == state.Same || n.State == state.Settings {
			running = words.T("nodes.same")
		}
		why := words.Why(n.Why)
		if n.State == state.Different && running != "" && running != n.Assigned {
			why = "" // The column with what it runs says so.
		}
		row := []string{mark.Of(n.State, t.ASCII) + " " + n.Name, words.State(n.State), n.Assigned, running, up, why}
		if jobs {
			row = slices.Insert(row, 4, Jobs(n))
		}
		rows = append(rows, row)
	}
	cols := []column{{"  " + words.T("col.node"), false}, {words.T("col.state"), false}, {words.T("col.assigned"), false},
		{words.T("col.running"), false}, {words.T("col.up"), true}, {words.T("col.why"), false}}
	if jobs {
		cols = slices.Insert(cols, 4, column{words.T("col.jobs"), true})
	}
	table(t.W, "", cols, rows)
	if line := BootFiles(v); line != "" {
		fmt.Fprintln(t.W, "\n"+line)
	}
}

// age writes a length of time in its largest unit.
func age(d time.Duration) string {
	switch {
	case d < time.Minute:
		return words.T("age.seconds", max(0, int(d.Seconds())))
	case d < time.Hour:
		return words.T("age.minutes", int(d.Minutes()))
	case d < 48*time.Hour:
		return words.T("age.hours", int(d.Hours()))
	}
	return words.T("age.days", int(d.Hours()/24)) // From two days on, so there is no form for one.
}

// Age is how long a node has been up.
func Age(d time.Duration) string { return age(d) }

// Ago is how long ago something was. A time that lies ahead was written by another
// clock, and is said to be that.
func Ago(d time.Duration) string {
	switch {
	case d < -2*time.Minute:
		return words.T("age.ahead", age(-d))
	case d < 2*time.Second:
		return words.T("age.now")
	}
	return words.T("node.ago", age(d))
}
