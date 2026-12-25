package tui

import (
	"cmp"
	"image/color"
	"slices"
	"strings"

	"github.com/charmbracelet/colorprofile"
	"github.com/charmbracelet/x/ansi"

	"github.com/kanggu12/xcat-tower/internal/core/nodes"
	"github.com/kanggu12/xcat-tower/internal/core/state"
	"github.com/kanggu12/xcat-tower/internal/engine/look"
	"github.com/kanggu12/xcat-tower/internal/front/mark"
	"github.com/kanggu12/xcat-tower/internal/front/words"
)

// This file draws many nodes at once: the band below the first line, the bars of the
// images, and the map with a sign for every node.

// barOrder is the order of the parts of a bar: what is right, what is on its way,
// what is wrong.
var barOrder = []state.State{state.Same, state.Disk, state.Booting, state.Settings, state.Reboot, state.Off, state.Unknown,
	state.Different, state.Misplaced, state.NoAnswer, state.Unassigned, state.Unread}

// share cuts w cells into parts as large as their numbers. One among thousands still has
// a cell.
func share(counts []int, w int) []int {
	all := 0
	for _, n := range counts {
		all += n
	}
	cells, left := make([]int, len(counts)), w
	if all == 0 {
		return cells
	}
	for i, n := range counts {
		if n > 0 {
			cells[i] = max(1, n*w/all)
			left -= cells[i]
		}
	}
	each := make([]int, len(counts))
	for i := range each {
		each[i] = i
	}
	for ; left > 0; left-- { // What rounding left goes where the most is missing.
		cells[slices.MaxFunc(each, func(a, b int) int { return cmp.Compare(counts[a]*w-cells[a]*all, counts[b]*w-cells[b]*all) })]++
	}
	for ; left < 0; left++ { // What the smallest parts took comes from the largest.
		cells[slices.MaxFunc(each, func(a, b int) int { return cmp.Compare(cells[a], cells[b]) })]--
	}
	return cells
}

// part is some of the nodes of a band.
type part struct {
	n    int
	c    color.Color
	sign string
}

// band draws parts over w cells, as strokes with a gap between them. What each color is
// stands below it. Where there are no colors, the signs are what tells them apart.
func (m model) band(parts []part, w int) string {
	counts := make([]int, len(parts))
	for i, p := range parts {
		counts[i] = p.n
	}
	plain := m.o.ASCII || m.profile != colorprofile.Unknown && m.profile < colorprofile.ANSI
	var b strings.Builder
	for i, n := range share(counts, w) {
		cell := "▌"
		if plain {
			cell = parts[i].sign
		}
		b.WriteString(fg(parts[i].c, strings.Repeat(cell, n)))
	}
	return b.String()
}

// tall is the least height with room for the band.
const tall = 28

// banded reports whether the page has the band below its first line: the pages that are
// about many nodes, where they leave enough of the screen.
func (m model) banded() bool {
	if m.view == nil || len(m.view.Nodes) == 0 || m.shown {
		return false
	}
	switch m.page {
	case home, list:
		return m.h >= tall
	case progress: // Its nodes are what the page is about, and it has fewer lines.
		return m.one != nil && m.one.run != nil && m.h >= tall-6
	}
	return false
}

// bandLines are the band and what its colors are.
func (m model) bandLines() []string {
	if m.page == progress {
		return m.wayLines()
	}
	counts := m.counts()
	parts := make([]part, len(barOrder))
	for i, s := range barOrder {
		parts[i] = part{counts[s], m.th.Of(s), m.cell(s)}
	}
	return []string{" " + m.band(parts, m.w-2), m.totals()}
}

// counts are the nodes of the page by their state.
func (m model) counts() map[state.State]int {
	some := m.view.Nodes
	if m.page == list {
		some = m.picked()
	}
	counts := map[state.State]int{}
	for _, n := range some {
		counts[n.State]++
	}
	return counts
}

// bars is how wide the bars of the images are. All of them have the same.
func bars(w int) int { return max(12, min(w/5, 30)) }

// bar draws how many nodes are in each state: a cell for each node, or for several where
// there are more than cells.
func (m model) bar(counts map[state.State]int, all, w int) string {
	each := make([]int, len(barOrder))
	for i, s := range barOrder {
		each[i] = counts[s]
	}
	var b strings.Builder
	for i, n := range share(each, min(w, all)) {
		if n > 0 {
			b.WriteString(fg(m.th.Of(barOrder[i]), strings.Repeat(m.cell(barOrder[i]), n)))
		}
	}
	return fit(b.String(), w)
}

// mark is the sign of a state.
func (m model) mark(s state.State) string { return mark.Of(s, m.o.ASCII) }

// cell is the sign of a state in a bar and in the map of nodes. Those that are as they
// should be are narrow there, so that each can be told from the next, and one without a
// sign would not be seen.
func (m model) cell(s state.State) string {
	switch sign := m.mark(s); {
	case m.o.ASCII && sign == " ":
		return "."
	case m.o.ASCII:
		return sign
	case sign == " ":
		return "·"
	case s == state.Same:
		return "▮"
	default:
		return sign
	}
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
	note := words.Count(len(all))
	if each > 1 {
		note = words.T("map.each", each) + "  " + note
	}
	out := []string{m.heading(words.T("map.title"), note, w)}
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

// heading is the title of a part of the page, with a line from it to what there is to say
// about it at the other end.
func (m model) heading(text, note string, w int) string {
	n := w - ansi.StringWidth(text) - 1
	if note != "" {
		n -= ansi.StringWidth(note) + 1
	}
	s := bold(m.th.Ink, text) + " " + fg(m.th.Rule, strings.Repeat(m.sign("─", "-"), max(0, n)))
	if note != "" {
		s += " " + fg(m.th.Muted, note)
	}
	return s
}
