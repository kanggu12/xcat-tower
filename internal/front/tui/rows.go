package tui

import (
	"cmp"
	"regexp"
	"slices"
	"strings"

	"github.com/charmbracelet/x/ansi"

	"github.com/kanggu12/xcat-tower/internal/core/nodes"
	"github.com/kanggu12/xcat-tower/internal/core/rollout"
	"github.com/kanggu12/xcat-tower/internal/core/state"
	"github.com/kanggu12/xcat-tower/internal/engine/look"
	"github.com/kanggu12/xcat-tower/internal/front/report"
	"github.com/kanggu12/xcat-tower/internal/front/words"
)

// row is a line of the left side. One without an id is a title or empty, and the
// cursor passes over it.
type row struct {
	id   string
	text string
	pick pick   // The nodes that it opens.
	node string // Or the one node.
	task string // Or the task.
	why  string // For the line at the bottom.
}

// pick says which nodes a list has.
type pick struct {
	kind string // "", "look", "image", "group", "some".
	name string // The image or the group, or what the nodes have in common.
	some []string
}

func (p pick) has(n look.Node) bool {
	switch p.kind {
	case "look":
		return n.NeedsLook()
	case "image":
		return n.Assigned == p.name
	case "group":
		return slices.Contains(n.Groups, p.name)
	case "some":
		return slices.Contains(p.some, n.Name)
	}
	return true
}

// wide is the least width with room for a second pane.
const wide = 110

// left is the width of the left pane, or of the only one.
func (m model) left() int {
	switch {
	case m.w < wide:
		return m.w
	case m.page == home, m.page == list, m.page == builds:
	case m.page == progress && m.one != nil && m.one.run != nil: // One without nodes has only its steps.
	default:
		return m.w
	}
	if m.page == list || m.page == builds {
		return m.w - max(50, m.w*2/5)
	}
	return max(62, m.w/2)
}

// rows are the lines of the page that is open, as they are on the screen.
func (m model) rows() []row {
	if m.view == nil {
		return nil
	}
	switch m.page {
	case home:
		return m.homeRows()
	case list:
		return m.listRows()
	case tasks:
		return m.taskRows()
	case progress:
		return m.progressRows()
	case builds:
		return m.buildRows()
	}
	return nil
}

// ids are the rows the cursor can be on. For a list these are more than are on the
// screen.
func (m model) ids() []string {
	var all []string
	if m.view == nil {
		return nil
	}
	if m.page == list {
		for _, n := range m.picked() {
			all = append(all, n.Name)
		}
		return all
	}
	switch m.page {
	case tasks:
		for _, j := range m.everyJob() {
			all = append(all, "task:"+j.ID)
		}
		return all
	case builds:
		for _, name := range m.built() {
			all = append(all, "image:"+name)
		}
		return all
	case progress:
		for _, r := range m.stateRows() {
			if r.id != "" {
				all = append(all, r.id)
			}
		}
		return all
	case home:
	default:
		return nil
	}
	for _, r := range m.homeAll() {
		if r.id != "" {
			all = append(all, r.id)
		}
	}
	return all
}

// selected is the id of the row the cursor is on. When the one it was on is gone,
// it stays at the same place.
func (m model) selected() string {
	ids := m.ids()
	if len(ids) == 0 {
		return ""
	}
	if slices.Contains(ids, m.sel[m.page]) {
		return m.sel[m.page]
	}
	if at := "at:" + string(rollout.Failed); m.page == progress && m.sel[progress] == "" && slices.Contains(ids, at) {
		return at // Why some have failed is what somebody opens a task for.
	}
	return ids[min(m.at[m.page], len(ids)-1)]
}

// move moves the cursor by n rows.
func (m model) move(n int) model {
	switch m.page {
	case help, checks:
		m.scroll = max(0, min(m.scroll+n, m.text()-m.body()))
		return m
	case home, list, tasks, progress, builds:
	default:
		return m
	}
	if ids := m.ids(); len(ids) > 0 {
		i := max(0, min(slices.Index(ids, m.selected())+n, len(ids)-1))
		m.sel[m.page], m.at[m.page] = ids[i], i
	}
	return m
}

// enter opens the selected row.
func (m *model) enter() {
	id := m.selected()
	if id == "" || m.shown {
		return
	}
	// Coming back, the cursor is where it was left.
	m.sel[m.page], m.at[m.page] = id, slices.Index(m.ids(), id)
	if m.page == list {
		m.node = id
		m.open(single)
		return
	}
	rows := m.rows()
	if m.page == home {
		rows = m.homeAll()
	}
	for _, r := range rows {
		switch {
		case r.id != id:
		case r.task != "":
			m.follow(r.task)
		case r.node != "":
			m.node = r.node
			m.open(single)
		default:
			m.nodes(r.pick)
		}
	}
}

// homeAll are all the rows of the first page.
func (m model) homeAll() []row {
	looks, _ := m.lookRows()
	return slices.Concat(looks, m.liveRows(m.liveRoom()), m.imageRows(m.left()))
}

// liveRoom is how many tasks the first page has room for. Two are always there.
func (m model) liveRoom() int { return max(2, m.body()/6) }

// liveLines is how many lines of the first page the tasks take.
func (m model) liveLines() int {
	if len(m.live) == 0 {
		return 0
	}
	return min(len(m.live), m.liveRoom()) + 2
}

// lookRows are the rows of what needs a look, as many as there is room for, and how
// many there are.
func (m model) lookRows() ([]row, int) {
	all := report.Look(m.view)
	// The images get what they need, and at least half: a cluster on which much is
	// wrong still has to show what runs on it.
	images := len(m.imageRows(m.left()))
	room := max(3, m.body()-m.liveLines()-3-min(images, max(4, m.body()/2-2)))
	shown := all
	if len(all) > room {
		shown = all[:room-1]
	}
	names, states := 0, 0
	for _, g := range shown {
		names = max(names, ansi.StringWidth(some(g.Names, 24)))
		states = max(states, ansi.StringWidth(words.State(g.State)))
	}
	short := shortNames(m.view)
	rows := make([]row, 0, len(shown)+1)
	w := m.left() - 4
	for _, g := range shown {
		count := ""
		if len(g.Names) > 1 {
			count = words.N("count.nodes", len(g.Names))
		}
		text := fg(m.th.Of(g.State), m.mark(g.State)) + " " + fg(m.th.Ink, fit(some(g.Names, 24), names)) + "  " + fg(m.th.Of(g.State), fit(words.State(g.State), states))
		if room := w - ansi.StringWidth(text) - ansi.StringWidth(count) - 3; room > 8 && g.Why != "" {
			why, image := shorten(g.Why, short)
			if ansi.StringWidth(why) > room-2 && image != "" { // Which image it is tells more than half a sentence.
				why = image
			}
			text += "  " + fg(m.th.Muted, ansi.Truncate(why, room-2, "…"))
		}
		text = fit(text, w-ansi.StringWidth(count)-1) + " " + fg(m.th.Muted, count)
		r := row{id: "look:" + g.State.String() + ":" + g.Why, text: text, why: some(g.Names, 40) + " \x00 " + g.Why, pick: pick{"some", words.State(g.State), g.Names}}
		if len(g.Names) == 1 {
			r.node = g.Names[0]
		}
		rows = append(rows, r)
	}
	if n := len(all) - len(shown); n > 0 {
		rows = append(rows, row{id: "more", text: "  " + fg(m.th.Muted, words.N("look.more", n)), pick: pick{kind: "look", name: words.T("look.title")}})
	}
	return rows, len(all)
}

// shorten puts the short name of an osimage in a text that ends with one, and says which it
// is. The line at the bottom and the second pane have it with the whole name.
func shorten(text string, short map[string]string) (string, string) {
	for name, s := range short {
		if name != "" && strings.HasSuffix(text, name) {
			return strings.TrimSuffix(text, name) + s, s
		}
	}
	return text, ""
}

// some writes names as ranges, as many as fit, and how many are left out.
func some(names []string, w int) string {
	items := nodes.Fold(names)
	s := items[0]
	for i, item := range items[1:] {
		if ansi.StringWidth(s)+ansi.StringWidth(item)+5 > w {
			return s + ",+" + words.Count(len(items)-1-i)
		}
		s += "," + item
	}
	return s
}

// build finds the part of an osimage's name that is one build of it.
var build = regexp.MustCompile(`^(.+)\.(\d{8}-\d+)$`)

// imageRows are the rows of the images, or of the groups, with a title above the
// builds that belong together.
func (m model) imageRows(w int) []row {
	counts, kind := map[string]map[state.State]int{}, "image"
	if m.groups {
		kind = "group"
		for _, n := range m.view.Nodes {
			for _, g := range n.Groups {
				if counts[g] == nil {
					counts[g] = map[state.State]int{}
				}
				counts[g][n.State]++
			}
		}
	} else {
		counts = report.Counts(m.view)
	}
	names := make([]string, 0, len(counts))
	for name := range counts {
		names = append(names, name)
	}
	// The newest build of an image comes first, below the image.
	slices.SortFunc(names, func(a, b string) int {
		ra, ba := recipe(a)
		rb, bb := recipe(b)
		return cmp.Or(cmp.Compare(b2i(a == ""), b2i(b == "")), nodes.Compare(ra, rb), -nodes.Compare(ba, bb))
	})
	// The cursor, the name, the count and the bar.
	cells := bars(w)
	name := w - 4 - 8 - 2 - cells
	var rows []row
	last := ""
	for _, n := range names {
		title, part := recipe(n)
		label := n
		switch {
		case m.groups:
		case n == "":
			label = words.T("images.nobody")
		case part != "":
			if title != last && counts[title] == nil {
				rows = append(rows, row{text: fg(m.th.Ink, title)})
			}
			label = "  " + part
		}
		last = title
		if ansi.StringWidth(label) > name { // Never cut: half a name is another name.
			rows = append(rows, row{text: fg(m.th.Ink, label)})
			label = ""
		}
		all := 0
		for _, c := range counts[n] {
			all += c
		}
		p := pick{kind: kind, name: n}
		rows = append(rows, row{id: kind + ":" + n, pick: p, text: fg(m.th.Ink, fit(label, name)) + fg(m.th.Muted, right(words.Count(all), 8)) + "  " + m.bar(counts[n], all, cells)})
	}
	return rows
}

func b2i(b bool) int {
	if b {
		return 1
	}
	return 0
}

// recipe cuts an osimage's name into the image and the build.
func recipe(name string) (title, part string) {
	if m := build.FindStringSubmatch(name); m != nil {
		return m[1], m[2]
	}
	return name, ""
}

// homeRows lays out the first page.
func (m model) homeRows() []row {
	h, w := m.body(), m.left()
	looks, total := m.lookRows()
	title := func(text, note string) row { return row{text: m.heading(text, note, w-4)} }
	var out []row
	switch {
	case total > 0:
		out = append(append(out, title(words.T("look.title"), words.N("count.looks", total))), looks...)
	case m.whole:
		out = append(out, row{text: fg(m.th.Fine, m.mark(state.Same)) + " " + fg(m.th.Ink, words.T("look.none"))})
	default:
		out = append(out, row{text: fg(m.th.Muted, words.T("look.reading"))})
	}
	out = append(out, row{})
	if live := m.liveRows(m.liveRoom()); len(live) > 0 {
		note := ""
		if n := len(m.live) - len(live); n > 0 {
			note = words.N("look.more", n)
		}
		out = append(append(append(out, title(words.T("tasks.title"), note)), live...), row{})
	}

	images := m.imageRows(w)
	room := h - len(out) - 1
	from := window(images, m.selected(), room)
	shown := images[from:min(len(images), from+room)]
	what := words.T("images.title")
	if m.groups {
		what = words.T("groups.title")
	}
	note := ""
	if len(shown) < len(images) {
		note = words.T("count.of", place(images, from), place(images, from+len(shown)-1), len(m.only(images)))
	}
	// The titles of the columns stand over them.
	cells := bars(w)
	head := m.heading(what, note, w-4-8-2-cells+2) + fg(m.th.Muted, right(words.T("col.nodes.short"), 6)) + "  " + fg(m.th.Muted, fit(words.T("col.state"), cells))
	return append(append(out, row{text: head}), shown...)
}

func (m model) only(rows []row) []row {
	return slices.DeleteFunc(slices.Clone(rows), func(r row) bool { return r.id == "" })
}

// place counts the rows with an id up to one.
func place(rows []row, i int) int {
	n := 0
	for _, r := range rows[:min(i+1, len(rows))] {
		if r.id != "" {
			n++
		}
	}
	return max(n, 1)
}

// window is the first row to show so that the selected one is among them.
func window(rows []row, id string, h int) int {
	i := slices.IndexFunc(rows, func(r row) bool { return r.id != "" && r.id == id })
	if i < 0 || len(rows) <= h || h <= 0 {
		return 0
	}
	// A third of the screen stays below the cursor, so that what comes can be seen.
	return max(0, min(i-h*2/3, len(rows)-h))
}

// picks keeps the nodes of the list. Every key asks for them several times, and to
// sort some thousands each time could be felt.
type picks struct {
	view  *look.View
	kind  string
	name  string
	find  string
	order sortBy
	list  []look.Node
}

// picked are the nodes of the list, in its order.
func (m model) picked() []look.Node {
	// The names that a pick has follow from its kind and name, and a new pick starts
	// with nothing kept.
	want := picks{view: m.view, kind: m.pick.kind, name: m.pick.name, find: m.find, order: m.order}
	if c := *m.kept; c.list != nil && c.view == want.view && c.kind == want.kind && c.name == want.name && c.find == want.find && c.order == want.order {
		return c.list
	}
	var all []look.Node
	for _, n := range m.view.Nodes {
		if m.pick.has(n) && strings.Contains(strings.ToLower(n.Name), strings.ToLower(m.find)) {
			all = append(all, n)
		}
	}
	jobs := func(n look.Node) int {
		q, ok := n.Queue.Get()
		if count, known := q.Jobs.Get(); known {
			return count
		}
		if ok {
			return 1 << 30 // In use, by nobody knows how many.
		}
		return -1
	}
	up := func(n look.Node) int64 { r, _ := n.Running.Get(); return r.Since.Unix() }
	slices.SortStableFunc(all, func(a, b look.Node) int {
		first := 0
		switch m.order {
		case byLook:
			first = cmp.Compare(worst(a), worst(b))
		case byUp:
			first = -cmp.Compare(up(a), up(b))
		case byJobs:
			first = -cmp.Compare(jobs(a), jobs(b))
		}
		return cmp.Or(first, nodes.Compare(a.Name, b.Name))
	})
	want.list = all
	*m.kept = want
	return all
}

// worst orders the states for the list: what needs a look, what waits, the rest.
func worst(n look.Node) int {
	s := n.State
	switch {
	case s.NeedsLook():
		return int(s)
	case n.NeedsLook(): // It works for now.
		return 50
	case s == state.Reboot || s == state.Settings || s == state.Booting:
		return 100 + int(s)
	case s == state.Off:
		return 200
	}
	return 300
}

// listRows lays out the list of nodes.
func (m model) listRows() []row {
	all, w := m.picked(), m.left()-4
	if len(all) == 0 {
		return []row{{text: fg(m.th.Muted, words.T("nodes.nomatch"))}}
	}
	short := shortNames(m.view)
	jobs := m.view.Scheduler != "" || m.view.QueueErr != nil
	type cells struct{ name, state, assigned, running, jobs, up string }
	head := cells{"  " + words.T("col.node"), words.T("col.state"), words.T("col.assigned"), words.T("col.running"), words.T("col.jobs"), words.T("col.up")}
	table := make([]cells, len(all))
	for i, n := range all {
		c := cells{name: n.Name, state: words.State(n.State), assigned: short[n.Assigned], jobs: report.Jobs(n)}
		if r, ok := n.Running.Get(); ok {
			c.running, c.up = short[n.Runs], report.Age(m.view.At.Sub(r.Since))
			switch {
			case r.Disk:
				c.running = words.State(state.Disk)
			case n.Runs == "":
				c.running = words.State(state.Unknown)
			case n.State == state.Same || n.State == state.Settings, n.State == state.Misplaced && n.Runs == n.Assigned:
				c.running = words.T("nodes.same")
			}
		}
		table[i] = c
	}
	// Every column is as wide as its widest cell in all of the list, so that nothing
	// moves while it is scrolled.
	width := func(of func(cells) string) int {
		n := ansi.StringWidth(of(head))
		for _, c := range table {
			n = max(n, ansi.StringWidth(of(c)))
		}
		return n
	}
	name, st := max(width(func(c cells) string { return "  " + c.name }), 0), width(func(c cells) string { return c.state })
	name = max(name, ansi.StringWidth(head.name))
	as, ru := width(func(c cells) string { return c.assigned }), width(func(c cells) string { return c.running })
	jo, up := width(func(c cells) string { return c.jobs }), width(func(c cells) string { return c.up })
	if !jobs {
		jo = 0
	}
	// What can be done without goes first when it is narrow.
	total := func() int {
		n := name + 2 + st + 2 + as
		for _, c := range []int{ru, jo, up} {
			if c > 0 {
				n += 2 + c
			}
		}
		return n
	}
	shown := []*int{&ru, &jo, &up}
	widths := []int{ru, jo, up}
	ru, jo, up = 0, 0, 0
	for i, c := range shown {
		if *c = widths[i]; total() > w {
			*c = 0
		}
	}
	if len(m.chosen) > 0 { // Room for the sign of those that were picked.
		name += 2
	}
	line := func(c cells, sign string, ink, soft func(string) string) string {
		s := sign + ink(fit(c.name, name-ansi.StringWidth(sign))) + "  " + fit(c.state, st) + "  " + soft(fit(c.assigned, as))
		if ru > 0 {
			s += "  " + soft(fit(c.running, ru))
		}
		if jo > 0 {
			s += "  " + soft(right(c.jobs, jo))
		}
		if up > 0 {
			s += "  " + soft(right(c.up, up))
		}
		return s
	}
	muted := func(s string) string { return fg(m.th.Muted, s) }
	ink := func(s string) string { return fg(m.th.Ink, s) }
	faint := func(s string) string { return fg(m.th.Faint, s) }
	head.state = faint(head.state)
	rows := make([]row, len(all))
	from := 0
	for i, n := range all {
		rows[i].id = n.Name
	}
	room := m.body() - 1
	from = window(rows, m.selected(), room)
	rows = rows[from:min(len(rows), from+room)]
	for i := range rows {
		n, c := all[from+i], table[from+i]
		c.state = fg(m.th.Says(n.State), c.state)
		sign := fg(m.th.Of(n.State), m.mark(n.State)) + " "
		if slices.Contains(m.chosen, n.Name) {
			sign += fg(m.th.Mark, m.sign("●", "*")) + " "
		} else if len(m.chosen) > 0 {
			sign += "  "
		}
		rows[i].text = line(c, sign, ink, muted)
		rows[i].why = n.Name + " \x00 " + words.Why(n.Why)
	}
	return append([]row{{text: line(head, "", faint, faint)}}, rows...)
}

// short is an osimage's name for a list, or that of anything else as it is.
func (m model) short(name string) string {
	if m.view == nil {
		return name
	}
	if s := shortNames(m.view)[name]; s != "" && name != "" {
		return s
	}
	if i, ok := m.view.Images[name]; ok && i.Profile != "" { // One that no node has.
		_, part := recipe(name)
		return strings.TrimSpace(i.Profile + " " + part)
	}
	if title, part := recipe(name); part != "" && m.view.Images[title].Profile != "" { // It was not made.
		return m.view.Images[title].Profile + " " + part
	}
	return name
}

// shortNames gives each osimage that nodes have a name for lists: its profile and
// the build, where no other has the same.
func shortNames(v *look.View) map[string]string {
	short := map[string]string{"": words.State(state.Unassigned)}
	by := map[string]string{}
	twice := map[string]bool{}
	add := func(name string) {
		if name == "" || short[name] != "" {
			return
		}
		short[name] = name
		i, ok := v.Images[name]
		if !ok || i.Profile == "" {
			return
		}
		_, part := recipe(name)
		s := strings.TrimSpace(i.Profile + " " + part)
		if other, ok := by[s]; ok {
			short[other], twice[s] = other, true
		}
		if !twice[s] {
			by[s], short[name] = name, s
		}
	}
	for _, n := range v.Nodes {
		add(n.Assigned)
		add(n.Runs)
	}
	return short
}
