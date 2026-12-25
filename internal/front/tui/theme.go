package tui

import (
	"image/color"
	"strings"

	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/colorprofile"
	"github.com/charmbracelet/x/ansi"

	"github.com/kanggu12/xcat-tower/internal/core/state"
)

// Theme is one set of colors, for a dark or a light terminal. The nodes that are as
// they should be are in the blue of the logo and stay quiet. What is on its way, waits
// or went wrong has a color that stands out from them.
type Theme struct {
	Dark bool
	// Ink, Muted and Faint are the three levels of text, and Rule the lines between the
	// parts of the screen.
	Ink, Muted, Faint, Rule color.Color
	// Mark is for the name, the cursor and the key that begins something. Fine is a node
	// that is as it should be.
	Mark, Fine color.Color
	// Shade and Lit are the two halves of the logo.
	Shade, Lit color.Color
	// Move is what is under way, Wait what waits, Bad what went wrong.
	Move, Wait, Bad color.Color
	// Selected is the background of the selected row, Key that of the keys, and Ground
	// what is written on Mark.
	Selected, Key, Ground color.Color
}

// The backgrounds that are taken for one that the terminal does not tell.
var (
	night      = lipgloss.Color("#101216")
	paperWhite = lipgloss.Color("#FFFFFF")
)

// NewTheme returns the theme for a dark or a light background.
func NewTheme(dark bool) Theme {
	ld := lipgloss.LightDark(dark)
	t := Theme{
		Dark:  dark,
		Ink:   ld(lipgloss.Color("#17191D"), lipgloss.Color("#E8EAEE")),
		Muted: ld(lipgloss.Color("#565D69"), lipgloss.Color("#A6ACB8")),
		Faint: ld(lipgloss.Color("#6B7280"), lipgloss.Color("#828A98")),
		Mark:  ld(lipgloss.Color("#2F55B8"), lipgloss.Color("#9DB4F7")),
		Fine:  ld(lipgloss.Color("#5C80DC"), lipgloss.Color("#5C80DC")),
		Shade: ld(lipgloss.Color("#3B5FBC"), lipgloss.Color("#5C80DC")),
		Lit:   ld(lipgloss.Color("#7E99E2"), lipgloss.Color("#B1C3F7")),
		Move:  ld(lipgloss.Color("#086C89"), lipgloss.Color("#7FD8F7")),
		Wait:  ld(lipgloss.Color("#8A5A08"), lipgloss.Color("#EBBB4A")),
		Bad:   ld(lipgloss.Color("#BC2A34"), lipgloss.Color("#FF7B7B")),
	}
	return t.Over(ld(paperWhite, night))
}

// Over lays the lines and the surfaces over the background that the terminal has. Each is
// that background with a little of the text or of the mark in it, so that they belong to
// it whether it is black, gray or blue.
func (t Theme) Over(ground color.Color) Theme {
	line, row, key := 0.17, 0.14, 0.13
	if !t.Dark { // Dark on light is seen sooner than light on dark.
		line, row, key = 0.16, 0.10, 0.09
	}
	t.Ground = ground
	t.Rule, t.Selected, t.Key = mix(ground, t.Ink, line), mix(ground, t.Mark, row), mix(ground, t.Ink, key)
	return t
}

// mix is one color with a part of another in it.
func mix(a, b color.Color, part float64) color.Color {
	ar, ag, ab, _ := a.RGBA()
	br, bg, bb, _ := b.RGBA()
	of := func(x, y uint32) uint8 { return uint8((float64(x)*(1-part) + float64(y)*part) / 257) }
	return color.RGBA{of(ar, br), of(ag, bg), of(ab, bb), 255}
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
	t.Mark = ld(lipgloss.Color("4"), lipgloss.Color("12"))
	t.Fine = lipgloss.Color("4")
	t.Shade, t.Lit = lipgloss.Color("4"), lipgloss.Color("12")
	t.Move = ld(lipgloss.Color("6"), lipgloss.Color("14"))
	t.Wait = ld(lipgloss.Color("3"), lipgloss.Color("11"))
	t.Bad = ld(lipgloss.Color("1"), lipgloss.Color("9"))
	t.Selected = ld(lipgloss.Color("7"), lipgloss.Color("0"))
	t.Key = ld(lipgloss.Color("7"), gray)
	t.Ground = ld(lipgloss.Color("15"), lipgloss.Color("0"))
	return t
}

// Of is the color of a state. Every state has a sign of its own as well.
func (t Theme) Of(s state.State) color.Color {
	switch s {
	case state.Same:
		return t.Fine
	case state.Booting:
		return t.Move
	case state.Reboot, state.Settings, state.Unknown:
		return t.Wait
	case state.Different, state.Misplaced, state.NoAnswer:
		return t.Bad
	}
	return t.Faint
}

// Says is the color of the word for a state. That a node is as it should be needs none.
func (t Theme) Says(s state.State) color.Color {
	if s == state.Same {
		return t.Muted
	}
	return t.Of(s)
}

// fg writes text in a color.
func fg(c color.Color, s string) string { return lipgloss.NewStyle().Foreground(c).Render(s) }

// bold writes text in a color, and bold.
func bold(c color.Color, s string) string {
	return lipgloss.NewStyle().Foreground(c).Bold(true).Render(s)
}

// key draws a key as a small cap with what it does after it. The one that begins
// something is filled.
func (t Theme) key(k, label string, first bool) string {
	face := lipgloss.NewStyle().Background(t.Key).Foreground(t.Ink).Bold(true).Padding(0, 1)
	if first {
		return face.Background(t.Mark).Foreground(t.Ground).Render(k) + " " + fg(t.Ink, label)
	}
	return face.Render(k) + " " + fg(t.Muted, label)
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
