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

// about says what a task is for: its image, or how many of them.
func (j job) about(room int) string {
	switch n := len(j.Images); {
	case n == 0:
		return ""
	case n > 1:
		return words.T("tasks.more", ansi.Truncate(j.Images[0], max(room-12, 8), "…"), words.Count(n-1))
	}
	_, part := recipe(j.Images[0])
	if ansi.StringWidth(j.Images[0]) > room && part != "" { // Which build it is says the most.
		return "…" + ansi.TruncateLeft(j.Images[0], ansi.StringWidth(j.Images[0])-room+1, "")
	}
	return ansi.Truncate(j.Images[0], max(room, 8), "…")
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

// liveRows are the tasks on the first page, as many as there is room for.
func (m model) liveRows(room int) []row {
	var rows []row
	w := m.left() - 4
	for _, j := range m.live {
		if len(rows) == room {
			break
		}
		went := j.went()
		stands, failed := j.stands(), ""
		if a, b, some := strings.Cut(stands, ", "); some && j.count(rollout.Failed) > 0 {
			stands, failed = a, ", "+b
		}
		text := m.signOf(went) + " " + fg(m.th.Ink, fit(j.ID, 5)+" "+j.Kind) + "  "
		room := w - ansi.StringWidth(stands+failed) - 1
		text += fg(m.th.Muted, j.about(room-ansi.StringWidth(text)-1))
		rows = append(rows, row{id: "task:" + j.ID, task: j.ID, text: fit(text, room) + " " + fg(m.th.saysTask(went), stands) + fg(m.th.Bad, failed)})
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
		table[i] = cells{"  " + j.ID, j.Kind, j.about(1 << 10), count, j.stands(), report.Ago(m.now().Sub(j.At)), j.By}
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
	line := func(c cells, sign string, mid string, tint, soft, ink func(string) string) string {
		s := sign + ink(fit(c.id, id)[ansi.StringWidth(sign):]) + "  " + ink(fit(c.kind, kind)) + "  "
		if what > 0 {
			s += soft(fit(mid, what)) + "  "
		}
		if count > 0 {
			s += soft(right(c.nodes, count)) + "  "
		}
		s += tint(fit(c.stands, stands))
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
		went := j.went()
		tint := func(s string) string { return fg(m.th.saysTask(went), s) }
		rows[i] = row{id: "task:" + j.ID, task: j.ID, text: line(table[i], m.signOf(went)+" ", j.about(what), tint, muted, ink), why: j.ID + " \x00 " + m.whyJob(j)}
	}
	room := m.body() - 1
	from := window(rows, m.selected(), room)
	faint := func(s string) string { return fg(m.th.Faint, s) }
	return append([]row{{text: line(head, "", head.what, faint, faint, faint)}}, rows[from:min(len(rows), from+room)]...)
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

// along is the order of the states that nodes pass on their way, as the page of a task has
// them from the top down.
var along = []rollout.State{rollout.Waiting, rollout.Draining, rollout.Assigning, rollout.Leaving, rollout.Booting, rollout.Halting, rollout.Checking,
	rollout.Returning, rollout.Undoing, rollout.Mending, rollout.Held, rollout.Failed, rollout.Skipped, rollout.Ready}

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
	for i := len(along) - 1; i >= 0; i-- {
		c, sign := m.th.inState(along[i]), mark.OfTask(atState(along[i]), m.o.ASCII)
		if along[i] == rollout.Waiting {
			c = m.th.Rule // What is not begun is the empty part of the band.
		}
		parts = append(parts, part{j.count(along[i]), c, sign})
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
	out := []string{m.heading(j.atWord(s), words.Count(len(j.in(s))), w)}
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
		out = append(out, m.painted(strings.TrimPrefix(t.Step(s, j.Running, m.now()), "  "), false)...)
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
	all, w := m.diskless(), m.left()-4
	if len(all) == 0 {
		return []row{{text: fg(m.th.Muted, words.T("images.undefined"))}}
	}
	used := report.Counts(m.view)
	const count, state, made, size = 7, 10, 11, 6
	label := func(n string) string {
		if _, part := recipe(n); part != "" {
			return "  " + part
		}
		return n
	}
	name := 14
	for _, n := range all {
		if l := ansi.StringWidth(label(n)); l+2 <= w-count-state-made-size-8 { // A longer one has a line for itself.
			name = max(name, l+2)
		}
	}
	note := w - name - count - state - made - size - 10
	line := func(first, nodes, stands, when, big, says string, tint color.Color) string {
		s := first + fg(m.th.Muted, right(nodes, count)) + "  " + fg(tint, fit(stands, state)) + "  " + fg(m.th.Muted, right(when, made)+"  "+right(big, size))
		if note >= 8 {
			s += "  " + fg(m.th.Muted, ansi.Truncate(says, note, "…"))
		}
		return s
	}
	var rows []row
	last := ""
	for _, n := range all {
		if of, part := recipe(n); part != "" && of != last {
			rows = append(rows, row{text: "  " + fg(m.th.Ink, of)})
			last = of
		}
		i, r := m.view.Images[n], m.made[n]
		given := 0
		for _, c := range used[n] {
			given += c
		}
		fitness, word, tint := m.fitness(n), "", m.th.Muted
		if fitness != "" {
			word = words.T("build." + fitness)
		}
		switch fitness {
		case "rejected", "half-gone":
			tint = m.th.Bad
		case "unfinished", "unchecked":
			tint = m.th.Wait
		}
		at := i.Packed.At
		if r != nil && !r.At.IsZero() {
			at = r.At
		}
		number, when, big, says := "", "", "", ""
		if given > 0 {
			number = words.Count(given)
		}
		if !at.IsZero() {
			when = report.Ago(m.now().Sub(at))
		}
		if i.Packed.Size > 0 {
			big = report.Size(i.Packed.Size)
		}
		if r != nil {
			says = cmp.Or(r.Rejected, r.Note)
		}
		first := "  "
		if slices.Contains(m.chosen, n) {
			first = m.sign("●", "*") + " "
		}
		if ansi.StringWidth(label(n))+2 > name { // Never cut: half a name is another name.
			rows = append(rows, row{text: fg(m.th.Ink, first+n)})
			first = strings.Repeat(" ", name)
		} else {
			first = fit(first+label(n), name)
		}
		rows = append(rows, row{id: "image:" + n, pick: pick{kind: "image", name: n}, why: n + " \x00 " + says,
			text: line(fg(m.th.Ink, first), number, word, when, big, says, tint)})
	}
	head := fg(m.th.Faint, ansi.Strip(line(fit("  "+words.T("col.image"), name), words.T("col.nodes"), words.T("col.state"), words.T("col.made"), words.T("col.size"), words.T("col.note"), m.th.Faint)))
	room := m.body() - 1
	from := window(rows, m.selected(), room)
	return append([]row{{text: head}}, rows[from:min(len(rows), from+room)]...)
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
