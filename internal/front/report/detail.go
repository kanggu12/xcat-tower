package report

import (
	"cmp"
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/charmbracelet/x/ansi"

	"github.com/kanggu12/xcat-tower/internal/core/fact"
	"github.com/kanggu12/xcat-tower/internal/core/nodes"
	"github.com/kanggu12/xcat-tower/internal/core/reason"
	"github.com/kanggu12/xcat-tower/internal/core/state"
	"github.com/kanggu12/xcat-tower/internal/engine/doctor"
	"github.com/kanggu12/xcat-tower/internal/engine/look"
	"github.com/kanggu12/xcat-tower/internal/front/mark"
	"github.com/kanggu12/xcat-tower/internal/front/words"
)

// Row is a name and what is known under it.
type Row struct{ Name, Value, Note string }

// Rows writes them below each other. One without a value is left out. The notes stand below
// each other as well, but for that of a long name: the others would be far from what they are
// about.
func (t Text) Rows(rows []Row) {
	const long = 24
	name, value := 0, 0
	for _, r := range rows {
		name = max(name, ansi.StringWidth(r.Name))
		if n := ansi.StringWidth(r.Value); n <= long && r.Note != "" {
			value = max(value, n)
		}
	}
	for _, r := range rows {
		if r.Value+r.Note == "" {
			continue
		}
		fmt.Fprintln(t.W, strings.TrimRight("  "+pad(r.Name, name)+"  "+pad(r.Value, value)+"  "+r.Note, " "))
	}
}

// Node writes everything about one node.
func (t Text) Node(v *look.View) {
	for i, n := range v.Nodes {
		if i > 0 {
			fmt.Fprintln(t.W)
		}
		fmt.Fprintln(t.W, strings.TrimSpace(mark.Of(n.State, t.ASCII)+" "+n.Name+"  "+words.State(n.State)))
		t.Rows(NodeRows(v, n))
	}
}

// NodeRows is what there is to say about a node. The screen shows the same.
func NodeRows(v *look.View, n look.Node) []Row {
	rows := []Row{{words.T("node.why"), words.Why(n.Why), ""}}
	why := func(err error) string { // Once is enough.
		if text := words.Why(err); text != rows[0].Value {
			return text
		}
		return ""
	}
	if r, ok := n.Running.Get(); ok {
		image := cmp.Or(n.Runs, words.State(state.Unknown))
		if r.Disk {
			image = words.State(state.Disk)
		}
		rows = append(rows, Row{words.T("node.running"), image, words.T("node.up", Age(v.At.Sub(r.Since)))})
	} else {
		rows = append(rows, Row{words.T("node.running"), words.State(state.Unknown), why(n.Running.Why())})
	}
	assigned, boots := n.Assigned, ""
	if assigned == "" {
		assigned = words.State(state.Unassigned)
	}
	switch name, ok := n.Boot.Image.Get(); {
	case ok && name == n.Assigned && n.Loads != nil:
		boots = why(n.Loads)
	case ok && name == n.Assigned:
		boots = words.T("node.boot.same")
	case ok:
		if boots = words.T("node.boot.other", name); Code(n.Why) == reason.BootsOther {
			boots = "" // That is why.
		}
	case n.Assigned == "":
	case n.Boot.Image.IsNone():
		boots = why(reason.New(reason.BootsNothing, ""))
	default: // It can be right for now, and what it starts next is not known.
		boots = why(n.Boot.Image.Why())
	}
	rows = append(rows, Row{words.T("node.assigned"), assigned, boots})
	switch on, ok := n.Power.Get(); {
	case ok && on:
		rows = append(rows, Row{words.T("node.power"), words.T("node.on"), ""})
	case ok:
		rows = append(rows, Row{words.T("node.power"), words.State(state.Off), ""})
	case n.Power.Why() != fact.ErrNotAsked:
		rows = append(rows, Row{words.T("node.power"), words.State(state.Unknown), words.Why(n.Power.Why())})
	}
	status := ""
	if !n.StatusAt.IsZero() {
		status = Ago(v.At.Sub(n.StatusAt))
	}
	rows = append(rows, Row{words.T("node.status"), n.Status, status})
	switch q, ok := n.Queue.Get(); {
	case ok:
		note := words.Why(q.Jobs.Why())
		if jobs, ok := q.Jobs.Get(); ok {
			note = words.N("jobs", jobs)
		}
		rows = append(rows, Row{words.T("node.scheduler"), q.State, strings.TrimSpace(note + "  " + q.Reason)})
	case n.Queue.IsNone():
		rows = append(rows, Row{words.T("node.scheduler"), words.T("node.outside"), ""})
	case n.Queue.Why() != fact.ErrNotAsked:
		rows = append(rows, Row{words.T("node.scheduler"), words.State(state.Unknown), words.Why(n.Queue.Why())})
	}
	if len(n.Servers) > 0 { // Most clusters have none, and then there is nothing to say.
		var silent []string
		for _, s := range n.Servers {
			if v.Servers[s] != nil {
				silent = append(silent, s)
			}
		}
		note := ""
		if len(silent) > 0 { // The node cannot start while its only one is away.
			note = words.T("doctor.service-nodes.bad", strings.Join(silent, ", "))
		}
		rows = append(rows, Row{words.T("node.servers"), strings.Join(n.Servers, ", "), note})
	}
	return append(rows, Row{words.T("node.groups"), strings.Join(n.Groups, ", "), ""})
}

// Uses is the nodes of an osimage.
type Uses struct{ Assigned, Running []string }

// Used finds the nodes that are assigned each osimage and those that run it.
func Used(v *look.View) map[string]*Uses {
	all := map[string]*Uses{}
	for name := range v.Images {
		all[name] = &Uses{}
	}
	for _, n := range v.Nodes {
		if u := all[n.Assigned]; u != nil {
			u.Assigned = append(u.Assigned, n.Name)
		}
		// By its name: the build under that name can be another by now.
		if u := all[n.Runs]; u != nil {
			u.Running = append(u.Running, n.Name)
		}
	}
	for _, u := range all {
		slices.SortFunc(u.Assigned, nodes.Compare)
		slices.SortFunc(u.Running, nodes.Compare)
	}
	return all
}

// Sorted returns the images by name.
func Sorted(v *look.View) []look.Image {
	all := make([]look.Image, 0, len(v.Images))
	for _, i := range v.Images {
		all = append(all, i)
	}
	slices.SortFunc(all, func(a, b look.Image) int { return nodes.Compare(a.Name, b.Name) })
	return all
}

// Images writes a line for each osimage.
func (t Text) Images(v *look.View) {
	if len(v.Images) == 0 {
		fmt.Fprintln(t.W, words.T("images.undefined"))
		return
	}
	used := Used(v)
	var rows [][]string
	for _, i := range Sorted(v) {
		packed, size, note := "", "", ""
		if i.Packs() {
			switch {
			case i.Packed.ID.IsNone():
				note = words.T("images.unpacked")
			case !i.Packed.ID.Known():
				note = words.Why(i.Packed.ID.Why())
			}
			if !i.Packed.At.IsZero() {
				packed, size = Ago(v.At.Sub(i.Packed.At)), Size(i.Packed.Size)
			}
		}
		u := used[i.Name]
		rows = append(rows, []string{i.Name, i.Provmethod, words.Count(len(u.Assigned)), words.Count(len(u.Running)), packed, size, note})
	}
	table(t.W, "", []column{{words.T("col.image"), false}, {words.T("col.kind"), false}, {words.T("col.assigned.count"), true},
		{words.T("col.running.count"), true}, {words.T("col.packed"), true}, {words.T("col.size"), true}, {"", false}}, rows)
}

// ImageRows is what there is to say about an osimage, without its nodes.
func ImageRows(v *look.View, i look.Image) []Row {
	rows := []Row{{words.T("image.kind"), i.Provmethod, ""}, {words.T("image.os"), strings.TrimSpace(i.OS + " " + i.Arch), ""}}
	if i.Packs() {
		id, _ := i.Packed.ID.Get()
		switch {
		case i.Packed.At.IsZero():
			rows = append(rows, Row{words.T("image.packed"), words.T("images.unpacked"), ""})
		default:
			rows = append(rows, Row{words.T("image.packed"), i.Packed.At.Local().Format("2006-01-02 15:04"), Ago(v.At.Sub(i.Packed.At))},
				Row{words.T("image.size"), Size(i.Packed.Size), ""})
		}
		if i.Packed.ID.Known() {
			rows = append(rows, Row{words.T("image.id"), id, ""})
		} else {
			rows = append(rows, Row{words.T("image.id"), "", words.Why(i.Packed.ID.Why())})
		}
	}
	return append(rows, Row{words.T("image.args"), i.KernelArgs, ""}, Row{words.T("image.folder"), i.RootImgDir, ""})
}

// Image writes everything about one osimage.
func (t Text) Image(v *look.View, i look.Image) {
	u := Used(v)[i.Name]
	fmt.Fprintln(t.W, i.Name)
	rows := ImageRows(v, i)
	for _, g := range []struct {
		title string
		names []string
	}{{words.T("image.assigned"), u.Assigned}, {words.T("image.running"), u.Running}} {
		for n, l := range lines(g.names, 60) {
			switch {
			case len(g.names) == 0:
				rows = append(rows, Row{g.title, words.T("image.nobody"), ""})
			case n == 0:
				rows = append(rows, Row{g.title, words.Count(len(g.names)) + "  " + l, ""})
			default:
				rows = append(rows, Row{"", strings.Repeat(" ", len(words.Count(len(g.names)))+2) + l, ""})
			}
		}
	}
	t.Rows(rows)
}

// Size writes a number of bytes as ls -h does.
func Size(n int64) string { return words.Size(n) }

// Doctor writes a line for each check.
func (t Text) Doctor(all []doctor.Check) {
	width := 0
	for _, c := range all {
		width = max(width, ansi.StringWidth(words.T("doctor."+c.Name)))
	}
	for _, c := range all {
		sign, text := mark.Of(CheckState(c), t.ASCII), Checked(c)
		fmt.Fprintln(t.W, strings.TrimRight(sign+" "+pad(words.T("doctor."+c.Name), width)+"  "+text, " "))
	}
}

// CheckState is the state whose sign a check is shown with.
func CheckState(c doctor.Check) state.State {
	switch ok, known := c.OK.Get(); {
	case !known:
		return state.Unknown
	case !ok:
		return state.NoAnswer
	}
	return state.Same
}

// Checked says what a check found.
func Checked(c doctor.Check) string {
	if c.Err != nil {
		return words.Why(c.Err)
	}
	ok := fact.Is(c.OK, true)
	switch c.Name {
	case doctor.Settings:
		if c.About == "" {
			return words.T("doctor.settings.none")
		}
	case doctor.Commands:
		if !ok {
			return words.T("doctor.commands.missing", c.About)
		}
		return words.T("doctor.commands.all")
	case doctor.Space:
		dir, free, _ := strings.Cut(c.About, " ")
		n, _ := strconv.ParseInt(free, 10, 64)
		return words.T("doctor.space.free", dir, Size(n))
	case doctor.Servers:
		if fact.Is(c.OK, false) {
			return words.T("doctor.service-nodes.bad", strings.Join(nodes.Fold(strings.Split(c.About, ",")), ","))
		}
		return words.T("doctor.service-nodes.all", c.About)
	case doctor.Nodes:
		n := append(strings.Split(c.About, "/"), "", "")
		if !c.OK.Known() {
			return words.T("doctor.nodes.off", n[2])
		}
		if n[2] == "0" {
			return words.T("nodes.none")
		}
		return words.T("doctor.nodes.answer", n[0], n[1])
	case doctor.Images:
		if !ok {
			return words.T("doctor.images.bad", c.About)
		}
		return words.T("doctor.images.all")
	case doctor.Boot:
		if !ok {
			return words.T("doctor.boot.bad", strings.Join(nodes.Fold(strings.Split(c.About, ", ")), ","))
		}
		return words.T("doctor.boot.all")
	case doctor.Site:
		if !ok {
			return words.T("doctor.site.unset")
		}
	case doctor.Profiles:
		return words.T("doctor.profiles.all")
	case doctor.Scheduler:
		if c.About == "" {
			return words.T("doctor.scheduler.none")
		}
		return SchedulerName(c.About)
	}
	return c.About
}
