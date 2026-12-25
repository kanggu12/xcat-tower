//go:build linux

package tui

import (
	"cmp"
	"image/color"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/charmbracelet/x/ansi"

	"github.com/kanggu12/xcat-tower/internal/core/nodes"
	"github.com/kanggu12/xcat-tower/internal/core/rollout"
	"github.com/kanggu12/xcat-tower/internal/core/task"
	"github.com/kanggu12/xcat-tower/internal/front/mark"
	"github.com/kanggu12/xcat-tower/internal/front/report"
	"github.com/kanggu12/xcat-tower/internal/front/words"
	"github.com/kanggu12/xcat-tower/internal/machine/store"
)

// This file has the pages about what is being done: the list of tasks, one of them, and the
// images that were made.

// ofTask is the colour of how far a task has come, or of the nodes that are there.
func (t Theme) ofTask(w mark.Went) color.Color {
	switch w {
	case mark.Going:
		return t.Move
	case mark.Paused, mark.Held:
		return t.Wait
	case mark.Failed, mark.Cut:
		return t.Bad
	case mark.Done:
		return t.Fine
	}
	return t.Faint
}

// saysTask is the color of the word for that. That it went well needs none.
func (t Theme) saysTask(w mark.Went) color.Color {
	if w == mark.Done {
		return t.Muted
	}
	return t.ofTask(w)
}

// turning are the signs of a task that goes on, one each second: it can be seen that it does,
// and that the screen does.
var turning = []string{"◐", "◓", "◑", "◒"}

// signOf is the sign of a task in its color.
func (m model) signOf(went mark.Went) string {
	sign := mark.OfTask(went, m.o.ASCII)
	if went == mark.Going && !m.o.ASCII {
		sign = turning[m.ticks%len(turning)]
	}
	return fg(m.th.ofTask(went), sign)
}

// purpose says what a task is for: its image, by its short name or its date where there is no
// room for the whole one, or how many of them.
func (m model) purpose(j job, room int) string {
	if len(j.Images) == 0 {
		return ""
	}
	name, more := j.Images[0], len(j.Images)-1
	if more > 0 {
		room -= 12
	}
	if ansi.StringWidth(name) > room {
		name = m.short(name)
	}
	if _, part := recipe(j.Images[0]); part != "" && ansi.StringWidth(name) > room { // The date tells builds apart.
		name = part
	}
	name = ansi.Truncate(name, max(room, 8), "…")
	if more > 0 {
		return words.T("tasks.more", name, words.Count(more))
	}
	return name
}

// stands says how it stands, in a few words.
func (j job) stands() string {
	went := j.went()
	word := report.Stands(j.Task)
	if j.run == nil || !j.Alive() {
		return word
	}
	parts := []string{words.T("tasks.ready", words.Count(j.count(rollout.Ready)), words.Count(len(j.plan.Nodes)))}
	if n := j.count(rollout.Failed); n > 0 {
		parts = append(parts, words.T("tasks.failed", words.Count(n)))
	}
	if went != mark.Going {
		parts = append(parts, word)
	}
	return strings.Join(parts, ", ")
}

// standing is that in its colors: what failed is red, whatever the rest is.
func (m model) standing(j job) string {
	c, text := m.th.saysTask(j.went()), j.stands()
	if j.run == nil || !j.Alive() || j.count(rollout.Failed) == 0 {
		return fg(c, text)
	}
	parts := strings.Split(text, ", ")
	parts[0], parts[1] = fg(c, parts[0]), fg(m.th.Bad, parts[1])
	for i := 2; i < len(parts); i++ {
		parts[i] = fg(c, parts[i])
	}
	return strings.Join(parts, fg(m.th.Faint, ", "))
}

// liveRows are the tasks on the first page, as many as there is room for.
func (m model) liveRows(room int) []row {
	var rows []row
	w := m.left() - 4
	for _, j := range m.live {
		if len(rows) == room {
			break
		}
		text := m.signOf(j.went()) + " " + fg(m.th.Ink, fit(j.ID, 5)+" "+j.Kind) + "  "
		room := w - ansi.StringWidth(j.stands()) - 1
		text += fg(m.th.Muted, m.purpose(j, room-ansi.StringWidth(text)-1))
		rows = append(rows, row{id: "task:" + j.ID, task: j.ID, text: fit(text, room) + " " + m.standing(j)})
	}
	return rows
}

// everyJob are the tasks of the list: those that go on as they are now, and those that have
// ended as they were read last.
func (m model) everyJob() []job {
	live := map[string]job{}
	for _, j := range m.live {
		live[j.ID] = j
	}
	var all []job
	for _, j := range m.past {
		if now, ok := live[j.ID]; ok {
			j = now
			delete(live, j.ID)
		}
		all = append(all, j)
	}
	for _, j := range live { // They have begun since.
		all = append(all, j)
	}
	slices.SortStableFunc(all, func(a, b job) int {
		// What goes on or waits for somebody is on top.
		if a.Alive() != b.Alive() {
			if a.Alive() {
				return -1
			}
			return 1
		}
		return task.Number(b.ID) - task.Number(a.ID)
	})
	return all
}

// taskRows lays out the list of tasks.
func (m model) taskRows() []row {
	all, w := m.everyJob(), m.left()-4
	if len(all) == 0 {
		return []row{{text: fg(m.th.Muted, words.T("tasks.none"))}}
	}
	type cells struct{ id, kind, what, nodes, stands, began, by string }
	head := cells{"  " + words.T("col.task"), words.T("col.does"), words.T("col.image"), words.T("col.nodes"), words.T("col.state"), words.T("col.began"), words.T("col.by")}
	table := make([]cells, len(all))
	for i, j := range all {
		count := ""
		if j.Nodes > 0 {
			count = words.Count(j.Nodes)
		}
		table[i] = cells{"  " + j.ID, j.Kind, m.purpose(j, 1<<10), count, m.standing(j), report.Ago(m.now().Sub(j.At)), j.By}
	}
	width := func(of func(cells) string) int {
		n := ansi.StringWidth(of(head))
		for _, c := range table {
			n = max(n, ansi.StringWidth(of(c)))
		}
		return n
	}
	id, kind, count := width(func(c cells) string { return c.id }), width(func(c cells) string { return c.kind }), width(func(c cells) string { return c.nodes })
	stands, began, by := width(func(c cells) string { return c.stands }), width(func(c cells) string { return c.began }), width(func(c cells) string { return c.by })
	what := width(func(c cells) string { return c.what })
	// The name of the image gives way first, down to where its build can still be read.
	rest := func() int {
		n := id + kind + stands + 4
		for _, c := range []int{count, began, by} {
			if c > 0 {
				n += c + 2
			}
		}
		return w - n - 2
	}
	for _, drop := range []*int{&by, &count, &began} {
		if rest() < min(what, 18) {
			*drop = 0
		}
	}
	what = max(0, min(what, rest()))
	line := func(c cells, sign string, mid string, soft, ink func(string) string) string {
		s := sign + ink(fit(c.id, id)[ansi.StringWidth(sign):]) + "  " + ink(fit(c.kind, kind)) + "  "
		if what > 0 {
			s += soft(fit(mid, what)) + "  "
		}
		if count > 0 {
			s += soft(right(c.nodes, count)) + "  "
		}
		s += fit(c.stands, stands)
		if began > 0 {
			s += "  " + soft(right(c.began, began))
		}
		if by > 0 {
			s += "  " + soft(fit(c.by, by))
		}
		return s
	}
	muted := func(s string) string { return fg(m.th.Muted, s) }
	ink := func(s string) string { return fg(m.th.Ink, s) }
	rows := make([]row, len(all))
	for i, j := range all {
		rows[i] = row{id: "task:" + j.ID, task: j.ID, text: line(table[i], m.signOf(j.went())+" ", m.purpose(j, what), muted, ink), why: j.ID + " \x00 " + m.whyJob(j)}
	}
	room := m.body() - 1
	from := window(rows, m.selected(), room)
	faint := func(s string) string { return fg(m.th.Faint, s) }
	head.stands = faint(head.stands)
	return append([]row{{text: line(head, "", head.what, faint, faint)}}, rows[from:min(len(rows), from+room)]...)
}

// whyJob is what there is to say about a task besides how it stands.
func (m model) whyJob(j job) string {
	var parts []string
	if j.Err != nil {
		parts = append(parts, words.Why(j.Err))
	}
	if j.Of != "" {
		parts = append(parts, words.T("tasks.of", j.Of))
	}
	if j.Note != "" {
		parts = append(parts, j.Note)
	}
	return strings.Join(parts, ", ")
}

// along is the order of the states of nodes, as the band of a task has them from the left and
// its page from the top: those that are done first, and at the end those that have yet to begin.
var along = []rollout.State{rollout.Ready, rollout.Skipped, rollout.Failed, rollout.Held, rollout.Mending, rollout.Undoing, rollout.Returning,
	rollout.Checking, rollout.Halting, rollout.Booting, rollout.Leaving, rollout.Assigning, rollout.Draining, rollout.Waiting}

// atState is how far the nodes in a state have come.
func atState(s rollout.State) mark.Went {
	switch s {
	case rollout.Waiting, rollout.Draining:
		return mark.Paused // It is not their turn, or they have jobs.
	case rollout.Held:
		return mark.Held
	case rollout.Failed:
		return mark.Failed
	case rollout.Skipped:
		return mark.Stopped
	case rollout.Ready:
		return mark.Done
	}
	return mark.Going
}

// atWord is what the page of a task calls a state.
func (j job) atWord(s rollout.State) string {
	switch {
	case s == rollout.Ready && j.plan.Off:
		return words.T("at.off")
	case s == rollout.Ready:
		return words.T("at.ready")
	case s == rollout.Waiting && !j.Alive():
		return words.T("roll.never")
	}
	return words.T("roll." + string(s))
}

// in are the nodes of a task in a state.
func (j job) in(s rollout.State) []string {
	var all []string
	for n, at := range j.run.Nodes {
		if at.State == s {
			all = append(all, n)
		}
	}
	slices.SortFunc(all, nodes.Compare)
	return all
}

// inState is the color of the nodes in a state. That it is not their turn yet is nothing to
// look at.
func (t Theme) inState(s rollout.State) color.Color {
	if s == rollout.Waiting {
		return t.Faint
	}
	return t.ofTask(atState(s))
}

// wayLines are the band of a task and how far it is: those that are ready on the left, and
// those whose turn it is not yet on the right.
func (m model) wayLines() []string {
	j := m.one
	var parts []part
	for _, s := range along {
		c, sign := m.th.inState(s), mark.OfTask(atState(s), m.o.ASCII)
		if s == rollout.Waiting {
			c = m.th.Rule // What is not begun is the empty part of the band.
		}
		parts = append(parts, part{j.count(s), c, sign})
	}
	went := j.went()
	word := words.T("tasks.ready", words.Count(j.count(rollout.Ready)), words.Count(len(j.plan.Nodes)))
	left := " " + m.signOf(went) + " " + bold(m.th.Ink, word)
	if n := j.count(rollout.Failed); n > 0 {
		left += m.dot() + fg(m.th.Bad, words.T("tasks.failed", words.Count(n)))
	}
	right := fg(m.th.saysTask(went), report.Stands(j.Task))
	if took := m.took(j); took != "" {
		right += m.dot() + fg(m.th.Muted, took)
	}
	return []string{" " + m.band(parts, m.w-2), fit(left, m.w-1-ansi.StringWidth(right)) + right}
}

// took is how long a task went on, or has so far.
func (m model) took(j *job) string {
	if j.Began.IsZero() {
		return ""
	}
	end := j.Ended
	if end.IsZero() {
		end = m.now()
	}
	return report.Took(end.Sub(j.Began))
}

// stateRows are the states that nodes of the open task are in, each with a cell for every
// node, or for several where there are too many.
func (m model) stateRows() []row {
	j := m.one
	if j == nil || j.run == nil {
		return nil
	}
	label, count, most := 0, 0, 0
	for _, s := range along {
		if n := j.count(s); n > 0 {
			label, count, most = max(label, ansi.StringWidth(j.atWord(s))), max(count, ansi.StringWidth(words.Count(n))), max(most, n)
		}
	}
	room := max(10, m.left()-label-count-10)
	each := (most + room - 1) / room
	var rows []row
	for _, s := range along {
		some := j.in(s)
		if len(some) == 0 {
			continue
		}
		went := atState(s)
		sign, c := mark.OfTask(went, m.o.ASCII), m.th.inState(s)
		cell := sign
		if went == mark.Done && !m.o.ASCII {
			cell = "▮"
		}
		rows = append(rows, row{id: "at:" + string(s), pick: pick{"some", j.ID + " " + j.atWord(s), some},
			text: fg(c, sign) + " " + fg(m.th.Ink, fit(j.atWord(s), label)) + "  " + fg(m.th.Ink, right(words.Count(len(some)), count)) + "  " + fg(c, strings.Repeat(cell, (len(some)+each-1)/each))})
	}
	if each > 1 {
		rows = append(rows, row{text: "  " + fg(m.th.Faint, words.T("map.each", each))})
	}
	return rows
}

// progressRows is the page of a task: what it is, and how far its nodes or its steps are.
func (m model) progressRows() []row {
	j := m.one
	if j == nil {
		return []row{{text: fg(m.th.Muted, words.T("task.reading", m.task))}}
	}
	rows := []report.Row{}
	add := func(name, value, note string) {
		if value != "" {
			rows = append(rows, report.Row{Name: name, Value: value, Note: note})
		}
	}
	if !m.banded() { // The band has it otherwise.
		add(words.T("task.stands"), report.Stands(j.Task), m.took(j))
	}
	if j.Err != nil {
		add(words.T("node.why"), words.Why(j.Err), "")
	} else if j.run != nil && j.run.Why.Code != "" {
		add(words.T("node.why"), words.Why(task.Event{Code: j.run.Why.Code, About: j.run.Why.About}.Why()), "")
	}
	names := j.Images
	if len(names) > 3 {
		names = append(slices.Clone(names[:3]), words.N("look.more", len(j.Images)-3))
	}
	add(words.T("sheet.image"), strings.Join(names, " "), "")
	add(words.T("task.by"), j.By, report.Ago(m.now().Sub(j.At)))
	add(words.T("task.of"), j.Of, "")
	add(words.T("sheet.note"), j.Note, "")
	if j.run != nil && len(j.run.Copying) > 0 {
		add(words.T("roll.cargo"), strings.Join(j.run.Copying, ", "), "")
	}
	var out []row
	w := m.left() - 4
	sign := ""
	if !m.banded() {
		sign = "  "
	}
	for i, l := range m.pairs(rows, w-len(sign)) {
		if i == 0 && sign != "" {
			l = m.signOf(j.went()) + " " + l
		} else {
			l = sign + l
		}
		out = append(out, row{text: l})
	}
	out = append(out, row{})
	if j.run == nil {
		for _, l := range m.stepLines(j, m.body()-len(out)) {
			out = append(out, row{text: l})
		}
		return out
	}
	out = append(out, row{text: m.heading(words.T("map.title"), words.Count(len(j.plan.Nodes)), w)})
	out = append(out, m.stateRows()...)
	if m.split() { // Otherwise the nodes of the selected state are there.
		for _, l := range m.lately(j, m.body()-len(out)-2, w) {
			out = append(out, row{text: l})
		}
	}
	return out
}

// lately are the nodes that have come to another state last, the newest first. Those that
// came there together are on one line.
func (m model) lately(j *job, room, w int) []string {
	if room < 3 {
		return nil
	}
	type move struct {
		at    time.Time
		state rollout.State
		some  []string
	}
	together := map[string]*move{}
	for n, at := range j.run.Nodes {
		if at.Since.IsZero() || at.State == rollout.Waiting {
			continue
		}
		key := at.Since.Format(time.DateTime) + " " + string(at.State)
		if together[key] == nil {
			together[key] = &move{at: at.Since, state: at.State}
		}
		together[key].some = append(together[key].some, n)
	}
	all := slices.SortedFunc(maps.Values(together), func(a, b *move) int { return cmp.Or(b.at.Compare(a.at), cmp.Compare(a.state, b.state)) })
	all = all[:min(len(all), room-1, 8)]
	if len(all) == 0 {
		return nil
	}
	names, word := 0, 0
	for _, a := range all {
		slices.SortFunc(a.some, nodes.Compare)
		names, word = max(names, ansi.StringWidth(strings.Join(nodes.Fold(a.some), ","))), max(word, ansi.StringWidth(j.atWord(a.state)))
	}
	names = min(names, w/3)
	out := []string{"", m.heading(words.T("map.lately"), "", w)}
	for _, a := range all {
		c, ago := m.th.inState(a.state), report.Ago(m.now().Sub(a.at))
		l := fg(c, mark.OfTask(atState(a.state), m.o.ASCII)) + " " + fg(m.th.Ink, fit(strings.Join(nodes.Fold(a.some), ","), names)) + "  " + fg(m.th.Muted, fit(j.atWord(a.state), word))
		out = append(out, fit(l, w-ansi.StringWidth(ago))+fg(m.th.Muted, ago))
	}
	return out[:min(len(out), room+1)]
}

// progressLines draws it. Where there is no second pane, the nodes in the selected state are
// below.
func (m model) progressLines() []string {
	out := m.panes()
	if m.one == nil || m.one.run == nil || m.split() {
		return out
	}
	n := len(m.progressRows()) + 1
	for i, l := range m.stateLines(m.one, rollout.State(strings.TrimPrefix(m.selected(), "at:")), m.w-4) {
		if n+i < len(out) {
			out[n+i] = "   " + l
		}
	}
	return out
}

// stateLines are the nodes in a state, those with the same reason together.
func (m model) stateLines(j *job, s rollout.State, w int) []string {
	by := map[string][]string{}
	for _, n := range j.in(s) {
		why := ""
		if at := j.run.Nodes[n]; at.Why.Code != "" {
			why = words.Why(task.Event{Code: at.Why.Code, About: at.Why.About}.Why())
		}
		by[why] = append(by[why], n)
	}
	if len(by) == 0 {
		return nil
	}
	out := []string{m.heading(capital(j.atWord(s)), words.Count(len(j.in(s))), w)}
	for _, why := range slices.SortedFunc(maps.Keys(by), func(a, b string) int { return cmp.Or(len(by[b])-len(by[a]), cmp.Compare(a, b)) }) {
		for _, l := range folded(strings.Join(nodes.Fold(by[why]), ", "), w) {
			out = append(out, fg(m.th.Ink, l))
		}
		if why != "" {
			for _, l := range folded(why, w-2) {
				out = append(out, "  "+fg(m.th.Muted, l))
			}
		}
	}
	return out
}

// stepLines are the steps of a task that makes or deletes images, and below what its
// programs have said last.
func (m model) stepLines(j *job, room int) []string {
	t := report.Text{ASCII: m.o.ASCII}
	if j.Kind == task.Prune { // Its steps have the names of images.
		for _, i := range j.Images {
			t.Wide = max(t.Wide, ansi.StringWidth(i))
		}
	}
	var out []string
	for _, s := range j.Steps {
		line := strings.TrimPrefix(t.Step(s, j.Running, m.now()), "  ")
		if s.Err != nil && j.Err != nil && words.Why(s.Err) == words.Why(j.Err) { // It is said above why.
			line = strings.TrimRight(strings.TrimSuffix(line, words.Why(s.Err)), " ")
		}
		out = append(out, m.painted(line)...)
	}
	left := room - len(out) - 2
	if left < 2 || len(j.says) == 0 || j.says[len(j.says)-1] == "" {
		return out
	}
	out = append(out, "", m.heading(words.T("task.says"), "", m.w-4))
	for _, l := range j.says[max(0, len(j.says)-left+1):] {
		out = append(out, fg(m.th.Muted, ansi.Truncate(clean(l), m.w-4, "…")))
	}
	return out
}

// clean takes out of a line what would move the cursor.
func clean(s string) string {
	s = strings.TrimRight(ansi.Strip(s), "\r")
	s = s[strings.LastIndexByte(s, '\r')+1:] // What was written over is not there any more.
	return strings.Map(func(r rune) rune {
		if r < ' ' || r == 0x7f {
			return ' '
		}
		return r
	}, s)
}

// built are the osimages in the order of their list: each before its builds, and of those the
// newest first.
func (m model) built() []string {
	all := m.diskless()
	slices.SortStableFunc(all, func(a, b string) int {
		ra, pa := recipe(a)
		rb, pb := recipe(b)
		return cmp.Or(nodes.Compare(ra, rb), cmp.Compare(b2i(pa != ""), b2i(pb != "")))
	})
	return all
}

// fitness is what can be done with an image that was made here, or "".
func (m model) fitness(name string) string {
	r := m.made[name]
	if r == nil {
		return ""
	}
	return report.Fitness(r, m.gone[name])
}

// buildRows lays out the list of osimages: the builds of each below its name, the newest
// one first.
func (m model) buildRows() []row {
	all, w := m.built(), m.left()-4
	if len(all) == 0 {
		return []row{{text: fg(m.th.Muted, words.T("images.undefined"))}}
	}
	used := report.Counts(m.view)
	type cells struct{ name, nodes, stands, made, size, says string }
	head := cells{"  " + words.T("col.image"), words.T("col.nodes"), words.T("col.state"), words.T("col.made"), words.T("col.size"), words.T("col.note")}
	table := make([]cells, len(all))
	tints := make([]color.Color, len(all))
	for i, n := range all {
		is, r := m.view.Images[n], m.made[n]
		c := cells{name: "  " + n}
		if _, part := recipe(n); part != "" {
			c.name = "    " + part
		}
		given := 0
		for _, count := range used[n] {
			given += count
		}
		if given > 0 {
			c.nodes = words.Count(given)
		}
		fitness := m.fitness(n)
		if tints[i] = m.th.Muted; fitness != "" {
			c.stands = words.T("build." + fitness)
		}
		switch fitness {
		case "rejected", "half-gone":
			tints[i] = m.th.Bad
		case "unfinished", "unchecked":
			tints[i] = m.th.Wait
		}
		at := is.Packed.At
		if r != nil && !r.At.IsZero() {
			at = r.At
		}
		if !at.IsZero() {
			c.made = report.Ago(m.now().Sub(at))
		}
		if is.Packed.Size > 0 {
			c.size = report.Size(is.Packed.Size)
		}
		if r != nil {
			c.says = cmp.Or(r.Rejected, r.Note)
		}
		table[i] = c
	}
	width := func(of func(cells) string) int {
		n := ansi.StringWidth(of(head))
		for _, c := range table {
			n = max(n, ansi.StringWidth(of(c)))
		}
		return n
	}
	count, stands := width(func(c cells) string { return c.nodes }), width(func(c cells) string { return c.stands })
	made, size := width(func(c cells) string { return c.made }), width(func(c cells) string { return c.size })
	rest := w - count - stands - made - size - 8
	name := ansi.StringWidth(head.name)
	for _, c := range table {
		if l := ansi.StringWidth(c.name); l <= rest { // A longer one has a line for itself.
			name = max(name, l)
		}
	}
	note := rest - name - 2
	line := func(first string, c cells, tint color.Color) string {
		s := first + "  " + fg(m.th.Muted, right(c.nodes, count)) + "  " + fg(tint, fit(c.stands, stands)) + "  " + fg(m.th.Muted, right(c.made, made)+"  "+right(c.size, size))
		if note >= 8 {
			s += "  " + fg(m.th.Muted, ansi.Truncate(c.says, note, "…"))
		}
		return s
	}
	var rows []row
	last := ""
	for i, n := range all {
		if of, part := recipe(n); part != "" && of != last {
			rows = append(rows, row{text: "  " + fg(m.th.Ink, of)})
			last = of
		} else if part == "" { // It is the title of its builds as well.
			last = n
		}
		c := table[i]
		text := c.name
		if slices.Contains(m.chosen, n) {
			text = m.sign("●", "*") + text[1:]
		}
		first := fit(text, name)
		if ansi.StringWidth(text) > name { // Never cut: half a name is another name.
			rows = append(rows, row{text: fg(m.th.Ink, text)})
			first = strings.Repeat(" ", name)
		}
		rows = append(rows, row{id: "image:" + n, pick: pick{kind: "image", name: n}, why: n + " \x00 " + c.says, text: line(fg(m.th.Ink, first), c, tints[i])})
	}
	title := fg(m.th.Faint, ansi.Strip(line(fit(head.name, name), head, m.th.Faint)))
	room := m.body() - 1
	from := window(rows, m.selected(), room)
	return append([]row{{text: title}}, rows[from:min(len(rows), from+room)]...)
}

// taskSide is a task next to the list that the cursor is on.
func (m model) taskSide(id string, w int) []string {
	j := m.byID(id)
	went := j.went()
	out := []string{bold(m.th.Ink, j.ID+" "+j.Kind) + "  " + m.signOf(went) + " " + fg(m.th.saysTask(went), report.Stands(j.Task)), ""}
	rows := []report.Row{{Name: words.T("sheet.image"), Value: strings.Join(j.Images, " ")}, {Name: words.T("task.by"), Value: j.By, Note: report.Ago(m.now().Sub(j.At))}, {Name: words.T("sheet.note"), Value: j.Note}}
	if j.Err != nil {
		rows = append(rows, report.Row{Name: words.T("node.why"), Value: words.Why(j.Err)})
	}
	out = append(append(out, m.pairs(rows, w)...), "")
	if j.run == nil {
		return out
	}
	out = append(out, m.heading(words.T("map.title"), words.Count(len(j.plan.Nodes)), w))
	for _, s := range along {
		if n := j.count(s); n > 0 {
			c := m.th.inState(s)
			out = append(out, fg(c, mark.OfTask(atState(s), m.o.ASCII))+" "+fg(m.th.Muted, fit(j.atWord(s), 20))+" "+fg(m.th.Ink, right(words.Count(n), 6)))
		}
	}
	return out
}

// byID is a task by its number.
func (m model) byID(id string) job {
	for _, j := range m.everyJob() {
		if j.ID == id {
			return j
		}
	}
	return job{Task: &store.Task{}}
}
