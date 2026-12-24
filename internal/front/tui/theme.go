package tui

import (
	"image/color"
	"strings"

	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/colorprofile"
	"github.com/charmbracelet/x/ansi"

	"github.com/kanggu12/xcat-tower/internal/core/state"
)

// Theme is one set of colors, for a dark or a light terminal. A node that is as it
// should be has none: color is only on what is on its way, waits, or went wrong.
type Theme struct {
	Dark bool
	// Ink and Muted are the two levels of text, Faint the dots between pieces of it,
	// and Rule the lines between the parts of the screen.
	Ink, Muted, Faint, Rule color.Color
	// Move is what is under way, Wait what waits, Bad what went wrong.
	Move, Wait, Bad color.Color
	// Selected is the background of the selected row, Key that of the keys.
	Selected, Key color.Color
}

// NewTheme returns the theme for a dark or a light background.
func NewTheme(dark bool) Theme {
	ld := lipgloss.LightDark(dark)
	return Theme{
		Dark:     dark,
		Ink:      ld(lipgloss.Color("#17191D"), lipgloss.Color("#E7E9ED")),
		Muted:    ld(lipgloss.Color("#5A616D"), lipgloss.Color("#A0A7B3")),
		Faint:    ld(lipgloss.Color("#8A919D"), lipgloss.Color("#6C7380")),
		Rule:     ld(lipgloss.Color("#D8DCE2"), lipgloss.Color("#32373F")),
		Move:     ld(lipgloss.Color("#0B65C2"), lipgloss.Color("#6CB2FF")),
		Wait:     ld(lipgloss.Color("#96600A"), lipgloss.Color("#EBBB4A")),
		Bad:      ld(lipgloss.Color("#C32F39"), lipgloss.Color("#FF7272")),
		Selected: ld(lipgloss.Color("#E9EDF2"), lipgloss.Color("#262B33")),
		Key:      ld(lipgloss.Color("#E9EBEF"), lipgloss.Color("#2B2F36")),
	}
}

// In is the theme for a terminal with so many colors. With 16 the nearest ones to
// those above would run together, so they are named, and text has the color that
// the terminal gives it.
func (t Theme) In(p colorprofile.Profile) Theme {
	if p == colorprofile.Unknown || p >= colorprofile.ANSI256 {
		return t
	}
	ld := lipgloss.LightDark(t.Dark)
	gray := lipgloss.Color("8")
	t.Ink, t.Faint = lipgloss.NoColor{}, gray
	t.Muted = ld(gray, lipgloss.Color("7"))
	t.Rule = ld(lipgloss.Color("7"), gray)
	t.Move = ld(lipgloss.Color("4"), lipgloss.Color("12"))
	t.Wait = ld(lipgloss.Color("3"), lipgloss.Color("11"))
	t.Bad = ld(lipgloss.Color("1"), lipgloss.Color("9"))
	t.Selected = ld(lipgloss.Color("7"), lipgloss.Color("0"))
	t.Key = ld(lipgloss.Color("7"), gray)
	return t
}

// Of is the color of a state. Every state has a sign of its own as well.
func (t Theme) Of(s state.State) color.Color {
	switch s {
	case state.Booting:
		return t.Move
	case state.Reboot, state.Settings, state.Unknown:
		return t.Wait
	case state.Different, state.Misplaced, state.NoAnswer:
		return t.Bad
	case state.Same:
		return t.Muted
	}
	return t.Faint
}

// fg writes text in a color.
func fg(c color.Color, s string) string { return lipgloss.NewStyle().Foreground(c).Render(s) }

// bold writes text in a color, and bold.
func bold(c color.Color, s string) string {
	return lipgloss.NewStyle().Foreground(c).Bold(true).Render(s)
}

// key draws a key as a small cap with what it does after it.
func (t Theme) key(k, label string) string {
	return lipgloss.NewStyle().Background(t.Key).Foreground(t.Ink).Bold(true).Padding(0, 1).Render(k) + " " + fg(t.Muted, label)
}

// fit makes a line exactly w cells wide.
func fit(s string, w int) string {
	if ansi.StringWidth(s) > w {
		s = ansi.Truncate(s, w, "…")
	}
	return s + strings.Repeat(" ", max(0, w-ansi.StringWidth(s)))
}

// right puts text at the end of w cells.
func right(s string, w int) string {
	if ansi.StringWidth(s) > w {
		s = ansi.Truncate(s, w, "…")
	}
	return strings.Repeat(" ", max(0, w-ansi.StringWidth(s))) + s
}

// highlight puts a background behind a line that has styles of its own: each of
// them ends with a reset, after which it has to be set again.
func highlight(s string, bg color.Color, w int) string {
	on, _, _ := strings.Cut(lipgloss.NewStyle().Background(bg).Render("x"), "x")
	s = strings.ReplaceAll(fit(s, w), "\x1b[m", "\x1b[m"+on)
	return on + strings.ReplaceAll(s, "\x1b[0m", "\x1b[0m"+on) + "\x1b[m"
}
