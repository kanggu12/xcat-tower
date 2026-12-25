package tui

import (
	"slices"
	"strings"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/kanggu12/xcat-tower/internal/core/rollout"
	"github.com/kanggu12/xcat-tower/internal/core/state"
	"github.com/kanggu12/xcat-tower/internal/engine/look"
	"github.com/kanggu12/xcat-tower/internal/front/report"
	"github.com/kanggu12/xcat-tower/internal/front/words"
	"github.com/kanggu12/xcat-tower/internal/version"
)

// smallestW and smallestH are the least size that anything but a word about the
// size fits on.
const smallestW, smallestH = 60, 16

// View draws the screen.
func (m model) View() tea.View {
	text := m.draw()
	if m.o.ASCII { // Where something is cut off, all over the pages.
		text = strings.ReplaceAll(text, "…", "~")
	}
	v := tea.NewView(text)
	v.AltScreen, v.MouseMode, v.WindowTitle = true, tea.MouseModeCellMotion, "xcat-tower "+m.o.Host
	return v
}

// draw returns the whole screen: every line as wide as it, and as many as it has.
func (m model) draw() string {
	if m.w < smallestW || m.h < smallestH {
		return m.frame([]string{" " + words.T("small", smallestW, smallestH)})
	}
	var body []string
	switch {
	case m.shown:
		body = m.failed()
	case m.page == help:
		all := m.helpLines()
		body = all[min(m.scroll, len(all)):]
	case m.page == checks:
		all := m.checkLines()
		body = all[min(m.scroll, len(all)):]
	case m.page == paper:
		body = m.sheetLines()
	case m.page == progress:
		body = m.progressLines()
	case m.view == nil:
		body = m.beside([]string{"   " + fg(m.th.Muted, words.T("reading.first"))})
	case len(m.view.Nodes) == 0:
		body = m.beside(m.emptyLines())
	case m.page == single:
		body = m.nodeLines(m.node, m.w-4)
	default:
		body = m.panes()
	}
	lines := m.header()
	if m.banded() {
		lines = append(append(lines, m.rule("─", "-")), m.bandLines()...)
	}
	lines = append(append(lines, m.rule("┬", "+")), body...)
	for len(lines) < m.h {
		lines = append(lines, "")
	}
	lines = append(lines[:m.top()+m.body()], m.rule("┴", "+"))
	lines = append(lines, m.about()...)
	if m.counted() {
		lines = append(lines, m.totals())
	}
	return m.frame(append(lines, m.keys()))
}

// top is how many lines there are above the body: the title and the line below it, and
// between them the band where the page has one.
func (m model) top() int {
	n := 2
	if m.roomy() {
		n++
	}
	if m.banded() {
		n += 3
	}
	return n
}

// body is how many lines there are between those above and those below.
func (m model) body() int {
	n := m.h - m.top() - 2 // A line, and the keys.
	switch {
	case m.page == paper: // Its command can be long.
		n -= len(m.about())
	case m.explains():
		n--
	}
	if m.counted() {
		n--
	}
	return n
}

// explains reports whether there is a line below the body for what the selected row is
// about. Where a second pane says it, there is not.
func (m model) explains() bool {
	return m.view != nil && !m.shown && !m.split() && (m.page == home || m.page == list || m.page == tasks || m.page == builds)
}

// counted reports whether the nodes are counted below the body, on a page that has no room
// for the band.
func (m model) counted() bool {
	return (m.page == home || m.page == list) && m.view != nil && len(m.view.Nodes) > 0 && !m.banded()
}

// split reports whether the page has two panes.
func (m model) split() bool {
	return m.view != nil && len(m.view.Nodes) > 0 && !m.shown && m.left() < m.w
}

func (m model) frame(lines []string) string {
	out := make([]string, m.h)
	for i := range out {
		if i < len(lines) {
			out[i] = fit(lines[i], m.w)
		} else {
			out[i] = strings.Repeat(" ", m.w)
		}
	}
	return strings.Join(out, "\n")
}

// dot is what stands between two pieces of a line.
func (m model) dot() string {
	if m.o.ASCII {
		return "  " + fg(m.th.Faint, "-") + "  "
	}
	return "  " + fg(m.th.Faint, "·") + "  "
}

func (m model) sign(sign, plain string) string {
	if m.o.ASCII {
		return plain
	}
	return sign
}

// capital is a word as it begins a title.
func capital(s string) string {
	if s == "" {
		return s
	}
	return strings.ToUpper(s[:1]) + s[1:]
}

// header is the title: the name and the page on the left, how much and how old it is on
// the right. On a high screen the name has a line of its own, above the machine and the page.
func (m model) header() []string {
	logo := m.logo()
	name := m.name() + " " + fg(m.th.Muted, version.Short())
	where, brief := m.o.Host, "" // And what it is called where there is little room.
	switch m.page {
	case list:
		where = words.T("head.list")
		if m.pick.name != "" {
			where = capital(m.pick.name)
			if m.pick.kind == "image" || m.pick.kind == "group" { // Those are names.
				where, brief = m.pick.name, m.short(m.pick.name)
			}
		}
	case single:
		where = m.node
	case checks:
		where = capital(words.T("key.checks"))
	case help:
		where = capital(words.T("key.help"))
	case tasks:
		where = capital(words.T("key.tasks"))
	case builds:
		where = capital(words.T("key.builds"))
	case progress:
		where = m.task
		if m.one != nil {
			where += " " + m.one.Kind
		}
	case paper:
		where = capital(m.sheet.title)
	}
	var r []string
	unread := "" // That some boot files are not known.
	switch {
	case m.reading && !m.whole && m.view != nil && m.page != checks:
		read := 0
		for _, n := range m.view.Nodes {
			if n.State != state.Unread {
				read++
			}
		}
		r = append(r, fg(m.th.Move, words.T("reading.of", words.Count(read), words.Count(len(m.view.Nodes)))))
	case m.page == checks: // How old the checks are, which is not the age of the nodes.
		if m.checking && m.all != nil {
			r = append(r, fg(m.th.Move, words.T("checks.again")))
		}
		if m.all != nil {
			r = append(r, fg(m.th.Muted, report.Ago(m.now().Sub(m.checked))))
		}
	case m.page == tasks || m.page == progress || m.page == paper || m.page == help: // They are not about how the nodes were.
		if m.deskErr != nil {
			r = append(r, fg(m.th.Bad, words.T("tasks.unread")))
		}
	case m.view == nil:
		if m.reading && m.shown { // The page itself says it of the first time.
			r = append(r, fg(m.th.Move, words.T("reading.again")))
		}
	default:
		if m.reading {
			r = append(r, fg(m.th.Move, words.T("reading.again")))
		}
		// Every node can be well for now, and what they start next is not known.
		if n := len(m.view.Unread()); n > 0 && m.w >= 80 {
			unread = fg(m.th.Wait, words.N("boot.short", n))
			r = append(r, unread)
		}
		// While it is read again, what is on the screen is as old as before.
		if age := report.Ago(m.now().Sub(m.view.At)); m.err != nil {
			r = append(r, fg(m.th.Bad, words.T("reading.old", age)))
		} else {
			r = append(r, fg(m.th.Muted, age))
		}
	}
	many, sorted := "", "" // How many nodes the page is about, and how they are sorted.
	if m.whole {
		n := len(m.view.Nodes)
		if m.page == list {
			n = len(m.ids())
		}
		if m.page == home || m.page == list {
			many = fg(m.th.Muted, words.N("count.nodes", n))
		}
		if m.page == list {
			sorted = fg(m.th.Muted, words.T([]string{"sort.look", "sort.name", "sort.up", "sort.jobs"}[m.order]))
			r = slices.Insert(r, 0, sorted)
		}
	}
	chosen := ""
	if n := len(m.chosen); n > 0 && (m.page == list || m.page == builds) { // Some of them can be out of sight.
		chosen = fg(m.th.Mark, words.T("count.chosen", words.Count(n)))
	}
	var first []string
	l := " " + logo[0] + " " + name
	if m.roomy() {
		first = []string{m.ends(" "+logo[0]+"  "+name, many)}
		l = " " + logo[1] + "  "
		if m.page != home {
			l += fg(m.th.Muted, m.o.Host)
		}
	} else if many != "" {
		r = append([]string{many}, r...)
	}
	if chosen != "" {
		r = append([]string{chosen}, r...)
	}
	joint := m.dot()
	if m.roomy() && m.page == home { // Nothing stands before the machine.
		joint = ""
	}
	looking := m.page == list && (m.finding || m.find != "")
	space := func() int {
		return m.w - 2 - ansi.StringWidth(l) - ansi.StringWidth(joint) - ansi.StringWidth(strings.Join(r, m.dot())) - 4
	}
	need := ansi.StringWidth(where)
	if brief != "" {
		need = ansi.StringWidth(brief)
	}
	if looking {
		need += 6 + ansi.StringWidth(m.find)
	}
	// What the page is about has to be there. How the nodes are sorted goes first, and how many
	// there are before that something is not known.
	for len(r) > 1 && space() < need {
		at := slices.Index(r, sorted)
		if at < 0 && unread != "" {
			at = slices.Index(r, many)
		}
		if at < 0 && (len(r) > 2 || looking) {
			at = len(r) - 2
		}
		if at < 0 {
			break
		}
		r = slices.Delete(r, at, at+1)
	}
	rest, room := strings.Join(r, m.dot()), space()
	if brief != "" && ansi.StringWidth(where) > room {
		where = brief
	}
	if where != "" && room > 6 {
		looks := ""
		if looking {
			cursor := ""
			if m.finding {
				cursor = m.sign("▏", "_")
			}
			// The end of the words is where somebody writes.
			looks = m.find + cursor
			if n := ansi.StringWidth(looks); n > room-4 {
				looks = "…" + ansi.TruncateLeft(looks, n-(room-5), "")
			}
			looks = " " + bold(m.th.Mark, "/") + fg(m.th.Ink, looks)
		}
		if left := room - ansi.StringWidth(looks); left > 3 {
			l += joint + bold(m.th.Ink, ansi.Truncate(where, left, "…")) + looks
		} else {
			l += joint + looks[1:]
		}
	}
	if m.roomy() && m.page == home && m.view != nil && m.view.Version != "" {
		if with := l + m.dot() + fg(m.th.Muted, "xCAT "+m.view.Version); ansi.StringWidth(with)+ansi.StringWidth(rest)+6 <= m.w {
			l = with
		}
	}
	return append(first, m.ends(l, rest))
}

// ends is a line with something at its left and something at its right.
func (m model) ends(l, r string) string { return fit(l, m.w-1-ansi.StringWidth(r)) + r }

// rule is a line over the whole width, with a joint where the one between two panes meets
// it.
func (m model) rule(joint, plain string) string {
	line := []rune(strings.Repeat(m.sign("─", "-"), m.w-2))
	if m.split() {
		line[m.left()-1] = []rune(m.sign(joint, plain))[0]
	}
	return " " + fg(m.th.Rule, string(line))
}

// between is the line at the right of a list, for each of its lines. Where the list has
// more rows than are on the screen, a part of it is heavy and says which those are.
func (m model) between(rows []row) []string {
	out := make([]string, m.body())
	from, to := 0, 0
	if m.page == list || m.page == tasks || m.page == builds {
		shown := m.only(rows)
		if ids := m.ids(); len(shown) > 0 && len(shown) < len(ids) {
			first := max(0, slices.Index(ids, shown[0].id))
			from = first * len(out) / len(ids)
			to = max(from+1, (first+len(shown))*len(out)/len(ids))
		}
	}
	for i := range out {
		switch {
		case i >= from && i < to:
			out[i] = fg(m.th.Faint, m.sign("┃", "#"))
		case to > 0 || m.split():
			out[i] = fg(m.th.Rule, m.sign("│", "|"))
		}
	}
	return out
}

// panes draws the list on the left and what is selected on the right.
func (m model) panes() []string {
	rows, w, id := m.rows(), m.left(), m.selected()
	two := m.split()
	var side []string
	if two {
		side = m.side(id, m.w-w-4)
	}
	line := m.between(rows)
	out := make([]string, m.body())
	for i := range out {
		l := ""
		if i < len(rows) {
			l = "   " + rows[i].text
			if rows[i].id != "" && rows[i].id == id {
				l = " " + highlight(fg(m.th.Mark, m.sign("▌", ">"))+" "+rows[i].text, m.th.Selected, w-2)
			}
		}
		if two {
			r := ""
			if i < len(side) {
				r = side[i]
			}
			l = fit(l, w) + line[i] + "  " + r
		} else if line[i] != "" {
			l = fit(l, w-1) + line[i]
		}
		out[i] = l
	}
	return out
}

// side is what the selected row is about.
func (m model) side(id string, w int) []string {
	switch m.page {
	case list:
		return m.nodeLines(id, w)
	case progress:
		return m.stateLines(m.one, rollout.State(strings.TrimPrefix(id, "at:")), w)
	}
	rows := m.rows()
	if m.page == home {
		rows = m.homeAll()
	}
	for _, r := range rows {
		switch {
		case r.id != id || id == "":
		case r.task != "":
			return m.taskSide(r.task, w)
		case r.node != "":
			return m.nodeLines(r.node, w)
		case r.pick.kind == "image":
			return m.imageLines(r.pick, w)
		default:
			return m.groupLines(r.pick, w)
		}
	}
	return nil
}

// pairs draws names with their values, and a note after the value or, where it does
// not fit, below it.
func (m model) pairs(rows []report.Row, w int) []string {
	name := 0
	for _, r := range rows {
		if r.Value+r.Note != "" {
			name = max(name, ansi.StringWidth(r.Name))
		}
	}
	name = min(name+2, w/2)
	var out []string
	for _, r := range rows {
		if r.Value+r.Note == "" {
			continue
		}
		head := fg(m.th.Muted, fit(r.Name, name))
		if r.Value != "" && r.Note != "" && ansi.StringWidth(r.Value)+2+ansi.StringWidth(r.Note) <= w-name {
			out = append(out, head+fg(m.th.Ink, r.Value)+"  "+fg(m.th.Muted, r.Note))
			continue
		}
		for _, part := range []struct {
			text string
			ink  bool
		}{{r.Value, true}, {r.Note, false}} {
			if part.text == "" {
				continue
			}
			for _, l := range folded(part.text, w-name) {
				c := m.th.Muted
				if part.ink {
					c = m.th.Ink
				}
				out = append(out, head+fg(c, l))
				head = strings.Repeat(" ", name)
			}
		}
	}
	return out
}

// folded cuts a text into lines. A name that is too long for one is cut where it
// has its parts, before the version of an image rather than in the middle of it.
func folded(text string, w int) []string {
	w = max(w, 2) // One letter can take two columns.
	var out []string
	line := ""
	for _, word := range strings.Split(text, " ") {
		if line != "" && ansi.StringWidth(line)+1+ansi.StringWidth(word) <= w {
			line += " " + word
			continue
		}
		if line != "" {
			out = append(out, line)
		}
		for ansi.StringWidth(word) > w {
			head := ansi.Truncate(word, w, "")
			for _, parts := range []string{"./,", "-_:@"} {
				at := strings.LastIndexAny(head, parts)
				for at > 0 && inNumber(word, at) {
					at = strings.LastIndexAny(head[:at], parts)
				}
				if at > 0 {
					head = head[:at+1]
					break
				}
			}
			out, word = append(out, head), word[len(head):]
		}
		line = word
	}
	return append(out, line)
}

// inNumber reports whether a dot is one in a number, as in "rocky9.6", and not the one
// before the date of a build.
func inNumber(word string, at int) bool {
	digit := func(r rune) bool { return r >= '0' && r <= '9' }
	after := word[at+1:]
	n := len(after) - len(strings.TrimLeftFunc(after, digit))
	return word[at] == '.' && at > 0 && digit(rune(word[at-1])) && n > 0 && n < 8
}

// nodeLines is everything about a node.
func (m model) nodeLines(name string, w int) []string {
	if name == "" { // Nothing is selected, as when no node has the words that were looked for.
		return nil
	}
	i := slices.IndexFunc(m.view.Nodes, func(n look.Node) bool { return n.Name == name })
	if i < 0 { // It was there before the last reading.
		return []string{fg(m.th.Muted, words.T("node.gone", name))}
	}
	n := m.view.Nodes[i]
	head := bold(m.th.Ink, n.Name) + "  " + strings.TrimSpace(fg(m.th.Of(n.State), m.mark(n.State))+" "+fg(m.th.Says(n.State), words.State(n.State)))
	out := append([]string{head, ""}, m.pairs(report.NodeRows(m.view, n), w)...)
	if m.page == single {
		for i := range out {
			out[i] = "   " + out[i]
		}
	}
	return out
}

// imageLines is an osimage, how its nodes are and which they are.
func (m model) imageLines(p pick, w int) []string {
	i, ok := m.view.Images[p.name]
	title := p.name
	switch {
	case p.name == "":
		title = words.T("images.nobody")
	case !ok:
		return append([]string{bold(m.th.Ink, title), "", fg(m.th.Bad, words.T("why.undefined", p.name)), ""}, m.nodeMap(p, w)...)
	}
	out := []string{bold(m.th.Ink, title), ""}
	if ok {
		out = append(append(out, m.pairs(report.ImageRows(m.view, i), w)...), "")
	}
	return append(out, m.nodeMap(p, w)...)
}

// groupLines is some nodes that have something in common.
func (m model) groupLines(p pick, w int) []string {
	out := []string{bold(m.th.Ink, p.name), ""}
	if p.kind == "some" {
		// Their names, and what is the same for all of them.
		out = append(out, m.pairs([]report.Row{{Name: words.T("head.list"), Value: some(p.some, 1<<10), Note: ""}}, w)...)
		for _, g := range report.Look(m.view) {
			if slices.Equal(g.Names, p.some) && g.Why != "" {
				out = append(out, m.pairs([]report.Row{{Name: words.T("node.why"), Value: g.Why}}, w)...)
			}
		}
		out = append(out, "")
	}
	return append(out, m.nodeMap(p, w)...)
}

// about is what stands between the page and the keys: what the selected row is about, where
// there is no second pane, and the command that a sheet stands for.
func (m model) about() []string {
	if m.page == paper && !m.shown && m.w >= smallestW {
		if m.sheet.why {
			return nil
		}
		all := folded(quoted(m.sheet.typed()), m.w-6)
		if len(all) > 3 { // The names of the nodes are the long part, and what it does with them comes after those.
			all = []string{all[0], ansi.Truncate(all[1], m.w-8, "") + " …", all[len(all)-1]}
		}
		for i, l := range all {
			head := "   "
			if i == 0 {
				head = " " + bold(m.th.Mark, "$") + " "
			}
			all[i] = head + strings.Repeat(" ", min(i, 1)*2) + fg(m.th.Ink, l)
		}
		return all
	}
	if !m.explains() {
		return nil
	}
	return []string{m.aboutRow()}
}

// aboutRow is the line about the selected row.
func (m model) aboutRow() string {
	id := m.selected()
	for _, r := range m.rows() {
		if r.id != id || id == "" {
			continue
		}
		if r.task != "" && m.page == home {
			return "   " + fg(m.th.Ink, r.task) + m.dot() + fg(m.th.Muted, ansi.Truncate(strings.Join(m.byID(r.task).Images, " "), max(8, m.w-16), "…"))
		}
		if m.page == home && (r.pick.kind == "image" || r.pick.kind == "group") {
			return "   " + fg(m.th.Ink, ansi.Truncate(m.summary(r.pick), m.w-4, "…"))
		}
		who, why, _ := strings.Cut(r.why, " \x00 ")
		if why == "" {
			return ""
		}
		return "   " + fg(m.th.Ink, who) + m.dot() + fg(m.th.Muted, ansi.Truncate(why, max(8, m.w-ansi.StringWidth(who)-10), "…"))
	}
	return ""
}

// summary is one line about how the nodes of an image or a group are.
func (m model) summary(p pick) string {
	counts := map[state.State]int{}
	for _, n := range m.view.Nodes {
		if p.has(n) {
			counts[n.State]++
		}
	}
	var parts []string
	for _, s := range barOrder {
		if counts[s] > 0 {
			parts = append(parts, words.T("images.count", words.Count(counts[s]), words.State(s)))
		}
	}
	return strings.Join(parts, ", ")
}

// totals counts the nodes of the page by state, and shows what the signs mean by it.
func (m model) totals() string {
	counts := m.counts()
	var parts []string
	add := func(s state.State, label string, n int) {
		if n > 0 {
			sign := m.mark(s)
			if sign == " " { // In the bars and in the map it has one.
				sign = m.cell(s)
			}
			parts = append(parts, fg(m.th.Of(s), sign)+" "+fg(m.th.Says(s), label)+" "+bold(m.th.Ink, words.Count(n)))
		}
	}
	// With little room, what went wrong is one number, and then what waits. In the end those
	// that nobody expects anything of are left out.
	for _, join := range []int{0, 1, 2, 3} {
		parts = nil
		bad := []state.State{state.Different, state.Misplaced, state.NoAnswer}
		wait := []state.State{state.Reboot, state.Settings}
		for _, s := range barOrder {
			switch {
			case join > 0 && slices.Contains(bad, s):
				if s == bad[0] {
					add(s, words.T("total.look"), counts[bad[0]]+counts[bad[1]]+counts[bad[2]])
				}
			case join > 2 && (s == state.Disk || s == state.Off):
			case join > 1 && slices.Contains(wait, s):
				if s == wait[0] {
					add(s, words.T("total.wait"), counts[wait[0]]+counts[wait[1]])
				}
			default:
				add(s, words.State(s), counts[s])
			}
		}
		if ansi.StringWidth(strings.Join(parts, "   ")) <= m.w-2 {
			break
		}
	}
	line := " " + strings.Join(parts, "   ")
	if s := report.Scheduler(m.view); s != "" && m.page == home && ansi.StringWidth(line)+ansi.StringWidth(s)+6 <= m.w {
		c := m.th.Muted
		if m.view.QueueErr != nil {
			c = m.th.Wait
		}
		line = fit(line, m.w-1-ansi.StringWidth(s)) + fg(c, s)
	}
	return line
}

// cap is a key on the last line, and where it is.
type cap struct {
	key, label string
	from, to   int
}

// caps are the keys that do something here, as many as there is room for.
func (m model) caps() []cap {
	var all []cap
	add := func(key, label string) { all = append(all, cap{key: key, label: words.T(label)}) }
	acts := func() {
		for _, d := range m.does() {
			all = append(all, cap{key: d[0], label: d[1]})
		}
	}
	switch {
	case m.finding:
		add("enter", "key.done")
		add("esc", "key.clear")
	case m.shown:
		add("r", "key.again")
		add("esc", "key.close")
		add("q", "key.quit")
		return all
	case m.page == paper:
		if s := m.sheet; s.can() {
			add("enter", "key.start")
		}
		if len(m.sheet.there()) > 1 {
			add(m.sign("↑↓", "up/down"), "key.field")
		}
		if s := m.sheet; len(s.there()) > 0 && len(s.fields[s.at].choices) > 1 {
			add(m.sign("←→", "left/right"), "key.change")
		}
		if len(m.sheetText()) > m.sheet.scroll+m.sheetRoom() {
			add("pgdn", "key.more")
		}
		add("esc", "key.back")
	case m.page == home && m.view != nil && len(m.view.Nodes) > 0:
		add("enter", "key.open")
		acts()
		add("n", "key.nodes")
		if m.groups {
			add("g", "key.images")
		} else {
			add("g", "key.groups")
		}
		add("/", "key.find")
		add("c", "key.checks")
		add("r", "key.again")
	case m.page == home:
		add("r", "key.again")
		add("c", "key.checks")
	case m.page == tasks, m.page == progress:
		if len(m.ids()) > 0 {
			add("enter", "key.open")
		}
		acts()
		add("esc", "key.back")
	case m.page == builds:
		add("enter", "key.nodes")
		acts()
		add("space", "key.pick")
		add("esc", "key.back")
	case m.page == list:
		add("enter", "key.open")
		if m.desk() {
			add("space", "key.pick")
		}
		acts()
		add("s", "key.sort")
		add("/", "key.find")
		add("r", "key.again")
		add("esc", "key.back")
	case m.page == single, m.page == checks:
		if m.page == checks && m.text() > m.scroll+m.body() {
			add("down", "key.more")
		}
		acts()
		add("r", "key.again")
		add("esc", "key.back")
	case m.page == help:
		if m.text() > m.scroll+m.body() {
			add("down", "key.more")
		}
		add("esc", "key.back")
	}
	if !m.finding && m.page != help && (m.page != paper || m.shown) {
		add("?", "key.help")
		add("q", "key.quit")
	}
	// The help, and the way back or out, are the last to go: whoever does not see the way back
	// takes the way out.
	keep := 2
	if m.page != home && len(all) > 2 && all[len(all)-3].key == "esc" {
		keep = 3
	}
	for {
		at := 1
		for i, k := range all {
			all[i].from, all[i].to = at, at+ansi.StringWidth(k.key)+3+ansi.StringWidth(k.label)
			at = all[i].to + 2
		}
		switch {
		case at-2 < m.w || len(all) <= keep: // As far as the lines above go.
			return all
		case keep == 3 && all[len(all)-1].key == "q":
			all, keep = all[:len(all)-1], 2
		default:
			all = slices.Delete(all, len(all)-keep-1, len(all)-keep)
		}
	}
}

// keys draws them.
func (m model) keys() string {
	var parts []string
	for _, k := range m.caps() {
		// On a sheet enter begins what is on it, which no other key does.
		parts = append(parts, m.th.key(k.key, k.label, k.key == "enter" && m.page == paper && !m.shown))
	}
	return " " + strings.Join(parts, "  ")
}
