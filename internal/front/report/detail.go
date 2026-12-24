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
	"github.com/kanggu12/xcat-tower/internal/front/i18n"
	"github.com/kanggu12/xcat-tower/internal/front/mark"
)

// Row is a name and what is known under it.
type Row struct{ Name, Value, Note string }

// Rows writes them below each other. One without a value is left out.
func (t Text) Rows(rows []Row) {
	name, value := 0, 0
	for _, r := range rows {
		name, value = max(name, ansi.StringWidth(r.Name)), max(value, ansi.StringWidth(r.Value))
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
		fmt.Fprintln(t.W, strings.TrimSpace(mark.Of(n.State, t.ASCII)+" "+n.Name+"  "+i18n.State(n.State)))
		t.Rows(NodeRows(v, n))
	}
}

// NodeRows is what there is to say about a node. The screen shows the same.
func NodeRows(v *look.View, n look.Node) []Row {
	rows := []Row{{i18n.T("node.why"), i18n.Why(n.Why), ""}}
	why := func(err error) string { // Once is enough.
		if text := i18n.Why(err); text != rows[0].Value {
			return text
		}
		return ""
	}
	if r, ok := n.Running.Get(); ok {
		image := cmp.Or(n.Runs, i18n.State(state.Unknown))
		if r.Disk {
			image = i18n.State(state.Disk)
		}
		rows = append(rows, Row{i18n.T("node.running"), image, i18n.T("node.up", Age(v.At.Sub(r.Since)))})
	} else {
		rows = append(rows, Row{i18n.T("node.running"), i18n.State(state.Unknown), why(n.Running.Why())})
	}
	assigned, boots := n.Assigned, ""
	if assigned == "" {
		assigned = i18n.State(state.Unassigned)
	}
	switch name, ok := n.Boot.Image.Get(); {
	case ok && name == n.Assigned && n.Loads != nil:
		boots = why(n.Loads)
	case ok && name == n.Assigned:
		boots = i18n.T("node.boot.same")
	case ok:
		boots = i18n.T("node.boot.other", name)
	case n.Assigned == "":
	case n.Boot.Image.IsNone():
		boots = why(reason.New(reason.BootsNothing, ""))
	default: // It can be right for now, and what it starts next is not known.
		boots = why(n.Boot.Image.Why())
	}
	rows = append(rows, Row{i18n.T("node.assigned"), assigned, boots})
	switch on, ok := n.Power.Get(); {
	case ok && on:
		rows = append(rows, Row{i18n.T("node.power"), i18n.T("node.on"), ""})
	case ok:
		rows = append(rows, Row{i18n.T("node.power"), i18n.State(state.Off), ""})
	case n.Power.Why() != fact.ErrNotAsked:
		rows = append(rows, Row{i18n.T("node.power"), i18n.State(state.Unknown), i18n.Why(n.Power.Why())})
	}
	status := ""
	if !n.StatusAt.IsZero() {
		status = Ago(v.At.Sub(n.StatusAt))
	}
	rows = append(rows, Row{i18n.T("node.status"), n.Status, status})
	switch q, ok := n.Queue.Get(); {
	case ok:
		note := i18n.Why(q.Jobs.Why())
		if jobs, ok := q.Jobs.Get(); ok {
			note = i18n.N("jobs", jobs)
		}
		rows = append(rows, Row{i18n.T("node.scheduler"), q.State, strings.TrimSpace(note + "  " + q.Reason)})
	case n.Queue.IsNone():
		rows = append(rows, Row{i18n.T("node.scheduler"), i18n.T("node.outside"), ""})
	case n.Queue.Why() != fact.ErrNotAsked:
		rows = append(rows, Row{i18n.T("node.scheduler"), i18n.State(state.Unknown), i18n.Why(n.Queue.Why())})
	}
	return append(rows, Row{i18n.T("node.groups"), strings.Join(n.Groups, ", "), ""})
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
		fmt.Fprintln(t.W, i18n.T("images.undefined"))
		return
	}
	used := Used(v)
	var rows [][]string
	for _, i := range Sorted(v) {
		packed, size, note := "", "", ""
		if i.Packs() {
			switch {
			case i.Packed.ID.IsNone():
				note = i18n.T("images.unpacked")
			case !i.Packed.ID.Known():
				note = i18n.Why(i.Packed.ID.Why())
			}
			if !i.Packed.At.IsZero() {
				packed, size = Ago(v.At.Sub(i.Packed.At)), Size(i.Packed.Size)
			}
		}
		u := used[i.Name]
		rows = append(rows, []string{i.Name, i.Provmethod, i18n.Count(len(u.Assigned)), i18n.Count(len(u.Running)), packed, size, note})
	}
	table(t.W, "", []column{{i18n.T("col.image"), false}, {i18n.T("col.kind"), false}, {i18n.T("col.assigned.count"), true},
		{i18n.T("col.running.count"), true}, {i18n.T("col.packed"), true}, {i18n.T("col.size"), true}, {"", false}}, rows)
}

// ImageRows is what there is to say about an osimage, without its nodes.
func ImageRows(v *look.View, i look.Image) []Row {
	rows := []Row{{i18n.T("image.kind"), i.Provmethod, ""}, {i18n.T("image.os"), strings.TrimSpace(i.OS + " " + i.Arch), ""}}
	if i.Packs() {
		id, _ := i.Packed.ID.Get()
		switch {
		case i.Packed.At.IsZero():
			rows = append(rows, Row{i18n.T("image.packed"), i18n.T("images.unpacked"), ""})
		default:
			rows = append(rows, Row{i18n.T("image.packed"), i.Packed.At.Local().Format("2006-01-02 15:04"), Ago(v.At.Sub(i.Packed.At))},
				Row{i18n.T("image.size"), Size(i.Packed.Size), ""})
		}
		if i.Packed.ID.Known() {
			rows = append(rows, Row{i18n.T("image.id"), id, ""})
		} else {
			rows = append(rows, Row{i18n.T("image.id"), "", i18n.Why(i.Packed.ID.Why())})
		}
	}
	return append(rows, Row{i18n.T("image.args"), i.KernelArgs, ""}, Row{i18n.T("image.folder"), i.RootImgDir, ""})
}

// Image writes everything about one osimage.
func (t Text) Image(v *look.View, i look.Image) {
	u := Used(v)[i.Name]
	fmt.Fprintln(t.W, i.Name)
	rows := ImageRows(v, i)
	for _, g := range []struct {
		title string
		names []string
	}{{i18n.T("image.assigned"), u.Assigned}, {i18n.T("image.running"), u.Running}} {
		for n, l := range lines(g.names, 60) {
			switch {
			case len(g.names) == 0:
				rows = append(rows, Row{g.title, i18n.T("image.nobody"), ""})
			case n == 0:
				rows = append(rows, Row{g.title, i18n.Count(len(g.names)) + "  " + l, ""})
			default:
				rows = append(rows, Row{"", strings.Repeat(" ", len(i18n.Count(len(g.names)))+2) + l, ""})
			}
		}
	}
	t.Rows(rows)
}

// Size writes a number of bytes as ls -h does.
func Size(n int64) string {
	value, unit := float64(n), 0
	for value >= 1024 && unit < 4 {
		value, unit = value/1024, unit+1
	}
	if unit == 0 {
		return strconv.FormatInt(n, 10) + "B"
	}
	digits := 0
	if value < 10 {
		digits = 1
	}
	return strconv.FormatFloat(value, 'f', digits, 64) + string("BKMGT"[unit])
}

// Doctor writes a line for each check.
func (t Text) Doctor(all []doctor.Check) {
	width := 0
	for _, c := range all {
		width = max(width, ansi.StringWidth(i18n.T("doctor."+c.Name)))
	}
	for _, c := range all {
		sign, text := mark.Of(CheckState(c), t.ASCII), Checked(c)
		fmt.Fprintln(t.W, strings.TrimRight(sign+" "+pad(i18n.T("doctor."+c.Name), width)+"  "+text, " "))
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
		return i18n.Why(c.Err)
	}
	ok := fact.Is(c.OK, true)
	switch c.Name {
	case doctor.Settings:
		if c.About == "" {
			return i18n.T("doctor.settings.none")
		}
	case doctor.Commands:
		if !ok {
			return i18n.T("doctor.commands.missing", c.About)
		}
		return i18n.T("doctor.commands.all")
	case doctor.Space:
		dir, free, _ := strings.Cut(c.About, " ")
		n, _ := strconv.ParseInt(free, 10, 64)
		return i18n.T("doctor.space.free", dir, Size(n))
	case doctor.Nodes:
		n := append(strings.Split(c.About, "/"), "", "")
		if !c.OK.Known() {
			return i18n.T("doctor.nodes.off", n[2])
		}
		if n[2] == "0" {
			return i18n.T("nodes.none")
		}
		return i18n.T("doctor.nodes.answer", n[0], n[1])
	case doctor.Images:
		if !ok {
			return i18n.T("doctor.images.bad", c.About)
		}
		return i18n.T("doctor.images.all")
	case doctor.Boot:
		if !ok {
			return i18n.T("doctor.boot.bad", strings.Join(nodes.Fold(strings.Split(c.About, ", ")), ","))
		}
		return i18n.T("doctor.boot.all")
	case doctor.Site:
		if !ok {
			return i18n.T("doctor.site.unset")
		}
	case doctor.Profiles:
		return i18n.T("doctor.profiles.all")
	case doctor.Scheduler:
		if c.About == "" {
			return i18n.T("doctor.scheduler.none")
		}
		return SchedulerName(c.About)
	}
	return c.About
}
