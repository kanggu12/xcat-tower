package tui

import (
	"slices"
	"strings"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/kanggu12/xcat-tower/internal/core/nodes"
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
	v := tea.NewView(m.draw())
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
		body = m.checkLines()
	case m.page == paper:
		body = m.sheetLines()
	case m.page == progress:
		body = m.progressLines()
	case m.view == nil:
		body = []string{"   " + fg(m.th.Muted, words.T("reading.first"))}
	case len(m.view.Nodes) == 0:
		body = m.emptyLines()
	case m.page == single:
		body = m.nodeLines(m.node, m.w-4)
	default:
		body = m.panes()
	}
	lines := append([]string{m.header(), m.rule(body)}, body...)
	for len(lines) < m.h {
		lines = append(lines, "")
	}
	lines = append(lines[:2+m.body()], "")
	switch m.page {
	case help, checks:
	case tasks, progress, paper:
		lines = append(lines, m.about())
	default:
		lines = append(lines, m.about(), m.totals())
	}
	return m.frame(append(lines, m.keys()))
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

// header is the first line: the name and the page on the left, how much and how old
// it is on the right.
func (m model) header() string {
	l := " " + fg(m.th.Ink, m.sign("▤", "#")) + " " + bold(m.th.Ink, "xcat-tower") + " " + fg(m.th.Muted, version.Short())
	where := m.o.Host
	switch m.page {
	case list:
		where = words.T("head.list")
		if m.pick.name != "" {
			where = m.pick.name
		}
	case single:
		where = m.node
	case checks:
		where = words.T("key.checks")
	case help:
		where = words.T("key.help")
	case tasks:
		where = words.T("key.tasks")
	case builds:
		where = words.T("key.builds")
	case progress:
		where = m.task
		if m.one != nil {
			where += " " + m.one.Kind
		}
	case paper:
		where = m.sheet.title
	}
	var r []string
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
	case m.page == tasks || m.page == progress || m.page == paper: // They are not about how the nodes were.
		if m.deskErr != nil {
			r = append(r, fg(m.th.Bad, words.T("tasks.unread")))
		}
	case m.view == nil:
		if m.reading {
			r = append(r, fg(m.th.Move, words.T("reading.again")))
		}
	default:
		if m.reading {
			r = append(r, fg(m.th.Move, words.T("reading.again")))
		}
		// Every node can be well for now, and what they start next is not known.
		if n := len(m.view.Unread()); n > 0 && m.w >= 80 {
			r = append(r, fg(m.th.Wait, words.N("boot.short", n)))
		}
		// While it is read again, what is on the screen is as old as before.
		if age := report.Ago(m.now().Sub(m.view.At)); m.err != nil {
			r = append(r, fg(m.th.Bad, words.T("reading.old", age)))
		} else {
			r = append(r, fg(m.th.Muted, age))
		}
	}
	if m.whole {
		n := len(m.view.Nodes)
		if m.page == list {
			n = len(m.ids())
		}
		if m.page == home || m.page == list {
			r = append([]string{fg(m.th.Muted, words.N("count.nodes", n))}, r...)
		}
		if m.page == list {
			r = slices.Insert(r, 1, fg(m.th.Muted, words.T([]string{"sort.look", "sort.name", "sort.up", "sort.jobs"}[m.order])))
		}
	}
	rest := strings.Join(r, m.dot())
	room := m.w - 2 - ansi.StringWidth(l) - ansi.StringWidth(m.dot()) - ansi.StringWidth(rest) - 4
	if where != "" && room > 6 {
		l += m.dot() + fg(m.th.Ink, ansi.Truncate(where, room, "…"))
	}
	return fit(l, m.w-1-ansi.StringWidth(rest)) + rest
}

// between is the line between two panes.
func (m model) between() string { return fg(m.th.Rule, m.sign("│", "|")) }

// rule is the line under the header, with a joint where the panes meet it.
func (m model) rule(body []string) string {
	line := []rune(strings.Repeat(m.sign("─", "-"), m.w-2))
	if len(body) > 0 {
		if i := strings.Index(body[0], m.between()); i >= 0 {
			line[ansi.StringWidth(body[0][:i])-1] = []rune(m.sign("┬", "+"))[0]
		}
	}
	return " " + fg(m.th.Rule, string(line))
}

// panes draws the list on the left and what is selected on the right.
func (m model) panes() []string {
	rows, w, id := m.rows(), m.left(), m.selected()
	two := w < m.w
	var side []string
	if two {
		side = m.side(id, m.w-w-4)
	}
	out := make([]string, m.body())
	for i := range out {
		l := ""
		if i < len(rows) {
			l = "   " + rows[i].text
			if rows[i].id != "" && rows[i].id == id {
				l = " " + highlight(fg(m.th.Ink, m.sign("▌", ">"))+" "+rows[i].text, m.th.Selected, w-2)
			}
		}
		if two {
			r := ""
			if i < len(side) {
				r = side[i]
			}
			l = fit(l, w) + m.between() + "  " + r
		}
		out[i] = l
	}
	return out
}

// side is what the selected row is about.
func (m model) side(id string, w int) []string {
	if m.page == list {
		return m.nodeLines(id, w)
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
			head := ansi.Truncate(word, max(w, 2), "")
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
	i := slices.IndexFunc(m.view.Nodes, func(n look.Node) bool { return n.Name == name })
	if i < 0 { // It was there before the last reading.
		return []string{fg(m.th.Muted, words.T("node.gone", name))}
	}
	n := m.view.Nodes[i]
	head := bold(m.th.Ink, n.Name) + "  " + fg(m.th.Of(n.State), strings.TrimSpace(m.mark(n.State)+" "+words.State(n.State)))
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
		return append([]string{bold(m.th.Ink, title), "", fg(m.th.Bad, words.T("why.undefined", p.name))}, m.nodeMap(p, w)...)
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

// nodeMap draws every node as one sign, ten to a group. Where there are too many
// for the pane, a sign is several nodes and shows the worst of them.
func (m model) nodeMap(p pick, w int) []string {
	var all []look.Node
	for _, n := range m.view.Nodes {
		if p.has(n) {
			all = append(all, n)
		}
	}
	slices.SortStableFunc(all, func(a, b look.Node) int { return nodes.Compare(a.Name, b.Name) })
	tens := max(1, (w+1)/11)
	room := max(1, m.body()-14) * tens * 10
	each := (len(all) + room - 1) / room
	if each < 1 {
		return nil
	}
	title := bold(m.th.Ink, words.T("map.title")) + "  " + fg(m.th.Muted, words.Count(len(all)))
	if each > 1 {
		title += "  " + fg(m.th.Faint, words.T("map.each", each))
	}
	out := []string{title}
	var b strings.Builder
	cells := 0
	for part := range slices.Chunk(all, each) {
		s := slices.MinFunc(part, func(a, b look.Node) int { return worst(a) - worst(b) }).State
		b.WriteString(fg(m.th.Of(s), m.cell(s)))
		cells++
		switch {
		case cells%(tens*10) == 0:
			out = append(out, b.String())
			b.Reset()
		case cells%10 == 0:
			b.WriteString(" ")
		}
	}
	if b.Len() > 0 {
		out = append(out, b.String())
	}
	return out
}

// about is the line above the totals: what the selected row is about, where there is
// no second pane, and the words that are looked for.
func (m model) about() string {
	if m.page == list && (m.finding || m.find != "") {
		cursor := ""
		if m.finding {
			cursor = m.sign("▏", "_")
		}
		return " " + fg(m.th.Muted, words.T("key.find")) + "  " + fg(m.th.Ink, m.find+cursor)
	}
	if m.page == paper && !m.shown {
		if m.sheet.why {
			return ""
		}
		return " " + fg(m.th.Muted, ansi.Truncate(quoted(m.sheet.typed()), m.w-2, "…"))
	}
	if m.view == nil || m.shown || m.left() < m.w || m.page != home && m.page != list && m.page != tasks && m.page != builds {
		return ""
	}
	id := m.selected()
	for _, r := range m.rows() {
		if r.id != id || id == "" {
			continue
		}
		if r.task != "" && m.page == home {
			return " " + fg(m.th.Ink, r.task) + m.dot() + fg(m.th.Muted, ansi.Truncate(strings.Join(m.byID(r.task).Images, " "), max(8, m.w-14), "…"))
		}
		if m.page == home && (r.pick.kind == "image" || r.pick.kind == "group") {
			return " " + fg(m.th.Ink, ansi.Truncate(m.summary(r.pick), m.w-3, "…"))
		}
		who, why, _ := strings.Cut(r.why, " \x00 ")
		if why == "" {
			return ""
		}
		return " " + fg(m.th.Ink, who) + m.dot() + fg(m.th.Muted, ansi.Truncate(why, max(8, m.w-ansi.StringWidth(who)-8), "…"))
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

// totals counts the nodes by state, and shows what the signs mean by it.
func (m model) totals() string {
	if m.view == nil || m.page == help || m.page == checks || m.page == tasks || m.page == progress || m.page == paper {
		return ""
	}
	counts := map[state.State]int{}
	for _, n := range m.view.Nodes {
		counts[n.State]++
	}
	var parts []string
	add := func(s state.State, label string, n int) {
		if n > 0 {
			parts = append(parts, fg(m.th.Of(s), strings.TrimSpace(m.mark(s)+" "+label))+" "+fg(m.th.Ink, words.Count(n)))
		}
	}
	// With little room, what went wrong is one number, and then what waits.
	for _, join := range []int{0, 1, 2} {
		parts = nil
		bad := []state.State{state.Different, state.Misplaced, state.NoAnswer}
		wait := []state.State{state.Reboot, state.Settings}
		for _, s := range barOrder {
			switch {
			case join > 0 && slices.Contains(bad, s):
				if s == bad[0] {
					add(s, words.T("look.title"), counts[bad[0]]+counts[bad[1]]+counts[bad[2]])
				}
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

// keys are the keys that do something here.
func (m model) keys() string {
	type k struct{ key, label string }
	var all []k
	add := func(key, label string) { all = append(all, k{key, words.T(label)}) }
	acts := func() {
		for _, d := range m.does() {
			all = append(all, k{d[0], d[1]})
		}
	}
	switch {
	case m.finding:
		add("enter", "key.done")
		add("esc", "key.clear")
	case m.shown:
		add("r", "key.again")
		add("esc", "key.close")
	case m.page == paper:
		if s := m.sheet; s.can() {
			add("enter", "key.start")
		}
		if len(m.sheet.fields) > 1 {
			add(m.sign("↑↓", "up/down"), "key.field")
		}
		if s := m.sheet; len(s.fields) > 0 && len(s.fields[s.at].choices) > 1 {
			add(m.sign("←→", "left/right"), "key.change")
		}
		if len(m.sheetText()) > m.sheetRoom() {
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
		acts()
		add("r", "key.again")
		add("esc", "key.back")
	case m.page == help:
		if len(m.helpLines()) > m.body() {
			add("down", "key.more")
		}
		add("esc", "key.back")
	}
	if !m.finding && m.page != help && (m.page != paper || m.shown) {
		add("?", "key.help")
		add("q", "key.quit")
	}
	for { // The help and the way out are the last to go.
		parts := make([]string, len(all))
		for i, k := range all {
			parts[i] = m.th.key(k.key, k.label)
		}
		if line := " " + strings.Join(parts, "  "); ansi.StringWidth(line) <= m.w || len(all) < 3 {
			return line
		}
		all = slices.Delete(all, len(all)-3, len(all)-2)
	}
}
