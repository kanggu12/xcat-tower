package tui

import (
	"errors"

	"github.com/kanggu12/xcat-tower/internal/core/state"
	"github.com/kanggu12/xcat-tower/internal/front/i18n"
	"github.com/kanggu12/xcat-tower/internal/front/report"
	"github.com/kanggu12/xcat-tower/internal/machine/run"
)

// failed is the page of a reading that gave nothing.
func (m model) failed() []string {
	rows := []report.Row{{Name: i18n.T("failed.why"), Value: i18n.Why(m.err)}}
	if m.view != nil {
		rows = append(rows, report.Row{Name: i18n.T("failed.now"), Value: i18n.T("failed.old", ago(m.now().Sub(m.view.At)))})
	}
	// A daemon that is gone is what is behind it as a rule, and only then is this of
	// any use.
	var f *run.Failed
	if errors.As(m.err, &f) {
		rows = append(rows, report.Row{Name: i18n.T("failed.next"), Value: "systemctl status xcatd"})
	}
	out := []string{"   " + fg(m.th.Bad, m.mark(state.NoAnswer)) + " " + bold(m.th.Ink, i18n.T("failed.title")), ""}
	for _, l := range m.pairs(rows, m.w-6) {
		out = append(out, "   "+l)
	}
	return out
}

// emptyLines is the page of an xCAT without nodes.
func (m model) emptyLines() []string {
	out := []string{"   " + fg(m.th.Ink, i18n.T("empty.title", m.view.Version)), ""}
	for _, l := range m.pairs([]report.Row{
		{Name: i18n.T("head.list"), Value: "0", Note: "mkdef -t node ..."},
		{Name: i18n.T("empty.images"), Value: i18n.Count(len(m.view.Images)), Note: "copycds ..."},
	}, m.w-6) {
		out = append(out, "   "+l)
	}
	return out
}

// checkLines is what doctor found.
func (m model) checkLines() []string {
	if m.checking && m.all == nil {
		return []string{"   " + fg(m.th.Move, i18n.T("checks.reading"))}
	}
	var out []string
	for _, c := range m.all {
		s := report.CheckState(c)
		line := fg(m.th.Of(s), m.mark(s)) + " " + fg(m.th.Muted, fit(i18n.T("doctor."+c.Name), 14)) + fg(m.th.Ink, report.Checked(c))
		out = append(out, "   "+line)
	}
	return out
}

// helpLines are the keys, the commands that do the same, and the signs.
func (m model) helpLines() []string {
	var out []string
	title := func(key string) {
		if len(out) > 0 {
			out = append(out, "")
		}
		out = append(out, "   "+bold(m.th.Ink, i18n.T(key)))
	}
	title("help.keys")
	for _, k := range [][3]string{
		{"enter", "help.open", "xcat-tower node NODE"},
		{"esc", "help.back", ""},
		{"n", "help.nodes", "xcat-tower nodes"},
		{"g", "help.groups", ""},
		{"c", "help.checks", "xcat-tower doctor"},
		{"s", "help.sort", ""},
		{"/", "help.find", "xcat-tower nodes NODERANGE"},
		{"r", "help.again", "xcat-tower status"},
		{"q", "help.quit", ""},
	} {
		out = append(out, "   "+fit(m.th.key(k[0], ""), 9)+fg(m.th.Ink, fit(i18n.T(k[1]), 40))+fg(m.th.Muted, k[2]))
	}
	title("help.signs")
	for _, g := range []struct {
		state state.State
		text  string
	}{
		{state.Same, "help.match"}, {state.Booting, "help.booting"}, {state.Reboot, "help.reboot"}, {state.Settings, "help.settings"},
		{state.Different, "help.different"}, {state.Misplaced, "help.misplaced"}, {state.NoAnswer, "help.no-answer"},
		{state.Unknown, "help.unknown"}, {state.Off, "help.off"},
	} {
		out = append(out, "   "+fg(m.th.Of(g.state), m.mark(g.state)+" "+fit(i18n.State(g.state), 20))+fg(m.th.Muted, i18n.T(g.text)))
	}
	return out
}
