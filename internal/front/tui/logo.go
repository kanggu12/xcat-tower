package tui

import (
	"strings"

	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/colorprofile"
)

// This file has the logo as a terminal can draw it: the head of the cat for the first
// lines, and the whole tower where there is room. A letter is one pixel, a in the shade and
// b in the light, and two rows of pixels make one line of the screen. The left half is in
// the shade and the ears are the other way round, as in the logo.

// face sits on the line below the title.
var face = []string{
	"b....a",
	"aaabbb",
	"a.ab.b",
	"aaabbb",
}

// tower is the cat on its board, with its tail and the ball on a string, the rope and the
// house with a door.
var tower = []string{
	"..bb......aa..",
	"..bbb....aaa..",
	"..aaaaabbbbb..",
	"..aa.aabb.bb..",
	"..aaaaabbbbb..",
	"..aaaaabbbbb..",
	"..............",
	"aaaaaaabbbbbbb",
	"..a.........b.",
	"..a..aabb...b.",
	".aa........bb.",
	".....aabb..bb.",
	"..............",
	"..aaaaabbbbb..",
	"..aaaaabbbbb..",
	"..aaaa..bbbb..",
	"..aaaa..bbbb..",
	"aaaaaa..bbbbbb",
}

// colored reports whether two things can be told apart by their color alone.
func (m model) colored() bool {
	return m.profile == colorprofile.Unknown || m.profile >= colorprofile.ANSI
}

// drawn makes lines of the screen from pixels.
func (m model) drawn(pixels []string) []string {
	lines := make([]string, len(pixels)/2)
	for i := range lines {
		var b strings.Builder
		for x := range pixels[2*i] {
			top, low := pixels[2*i][x], pixels[2*i+1][x]
			ink := lipgloss.NewStyle().Foreground(m.th.Shade)
			if top == 'b' || top == '.' && low == 'b' {
				ink = ink.Foreground(m.th.Lit)
			}
			switch {
			case top == '.' && low == '.':
				b.WriteString(" ")
			case low == '.':
				b.WriteString(ink.Render("▀"))
			case top == '.':
				b.WriteString(ink.Render("▄"))
			case top == low || !m.colored():
				b.WriteString(ink.Render("█"))
			case low == 'a': // Two pixels in one cell: the lower one is what is behind the upper one.
				b.WriteString(ink.Background(m.th.Shade).Render("▀"))
			default:
				b.WriteString(ink.Background(m.th.Lit).Render("▀"))
			}
		}
		lines[i] = b.String()
	}
	return lines
}

// roomy reports whether the title has two lines.
func (m model) roomy() bool { return m.h >= tall }

// logo is what stands before the name, for each line of the title: the head of the cat, or
// no more than its ears where there is only one line.
func (m model) logo() []string {
	shade, lit := func(s string) string { return bold(m.th.Shade, s) }, func(s string) string { return bold(m.th.Lit, s) }
	switch {
	case m.roomy() && m.o.ASCII:
		return []string{shade("/\\_") + lit("_/\\"), shade("| o") + lit("o |")}
	case m.roomy():
		return m.drawn(face)
	case m.o.ASCII:
		return []string{shade("^") + lit("^")}
	}
	return []string{fg(m.th.Shade, "▙") + fg(m.th.Lit, "▟")}
}

// name is the name as the logo has it: its hyphen is a board of the tower.
func (m model) name() string {
	return bold(m.th.Ink, "xcat") + bold(m.th.Mark, "-") + bold(m.th.Ink, "tower")
}

// beside puts the tower at the left of a page that has only a few lines to say, and those
// at half its height. Without room for it, they are all there is.
func (m model) beside(say []string) []string {
	const high, wide = 9, 14
	if m.o.ASCII || m.body() < high+2 || len(say) > high {
		return say
	}
	out := make([]string, high)
	from := (high - len(say)) / 2
	for i, l := range m.drawn(tower) {
		out[i] = "   " + l
		if i >= from && i-from < len(say) {
			out[i] += say[i-from]
		}
	}
	return append([]string{""}, out...)
}
