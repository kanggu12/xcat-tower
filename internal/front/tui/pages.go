package tui

import (
	"errors"

	"github.com/kanggu12/xcat-tower/internal/core/state"
	"github.com/kanggu12/xcat-tower/internal/front/report"
	"github.com/kanggu12/xcat-tower/internal/front/words"
	"github.com/kanggu12/xcat-tower/internal/machine/run"
)

// failed is the page of a reading that gave nothing.
func (m model) failed() []string {
	rows := []report.Row{{Name: words.T("failed.why"), Value: words.Why(m.err)}}
	if m.view != nil {
		rows = append(rows, report.Row{Name: words.T("failed.now"), Value: words.T("failed.old", report.Ago(m.now().Sub(m.view.At)))})
	}
	// A daemon that is gone is what is behind it as a rule, and only then is this of
	// any use.
	var f *run.Failed
	if errors.As(m.err, &f) {
		rows = append(rows, report.Row{Name: words.T("failed.next"), Value: "systemctl status xcatd"})
	}
	out := []string{"   " + fg(m.th.Bad, m.mark(state.NoAnswer)) + " " + bold(m.th.Ink, words.T("failed.title")), ""}
	for _, l := range m.pairs(rows, m.w-6) {
		out = append(out, "   "+l)
	}
	return out
}

// emptyLines is the page of an xCAT without nodes.
func (m model) emptyLines() []string {
	out := []string{"   " + fg(m.th.Ink, words.T("empty.title", m.view.Version)), ""}
	for _, l := range m.pairs([]report.Row{
		{Name: words.T("head.list"), Value: "0", Note: "mkdef -t node ..."},
		{Name: words.T("empty.images"), Value: words.Count(len(m.view.Images)), Note: "copycds ..."},
	}, m.w-6) {
		out = append(out, "   "+l)
	}
	return out
}

// checkLines is what doctor found.
func (m model) checkLines() []string {
	if m.checking && m.all == nil {
		return []string{"   " + fg(m.th.Move, words.T("checks.reading"))}
	}
	var out []string
	for _, c := range m.all {
		s := report.CheckState(c)
		said := m.th.Ink
		if s.NeedsLook() {
			said = m.th.Bad
		}
		line := fg(m.th.Of(s), m.mark(s)) + " " + fg(m.th.Muted, fit(words.T("doctor."+c.Name), 14)) + fg(said, report.Checked(c))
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
		out = append(out, "   "+m.heading(words.T(key), "", min(m.w-4, 90)))
	}
	keys := func(all ...[3]string) {
		for _, k := range all {
			out = append(out, "   "+fit(m.th.key(k[0], "", false), 9)+fg(m.th.Ink, fit(words.T(k[1]), 41))+fg(m.th.Muted, k[2]))
		}
	}
	title("help.keys")
	keys([][3]string{
		{"enter", "help.open", "xcat-tower node NODE"},
		{"n", "help.nodes", "xcat-tower nodes"},
		{"g", "help.groups", ""},
		{"c", "help.checks", "xcat-tower doctor"},
		{"s", "help.sort", ""},
		{"/", "help.find", "xcat-tower nodes NODERANGE"},
		{"r", "help.again", "xcat-tower status"},
		{"q", "help.quit", ""},
	}...)
	if m.o.Desk != nil {
		// Whatever these do is shown first, as the command that would do it, and begins with enter.
		title("help.does")
		keys([][3]string{
			{"h", "help.tasks", "xcat-tower tasks"},
			{"i", "help.builds", "xcat-tower images"},
			{"space", "help.pick", ""},
			{"d", "help.deploy", "xcat-tower deploy OSIMAGE NODERANGE"},
			{"w", "help.power", "xcat-tower power on|off|reboot"},
			{"f", "help.recover", "xcat-tower recover NODERANGE"},
			{"y", "help.diagnose", "xcat-tower diagnose NODERANGE"},
			{"b", "help.build", "xcat-tower build OSIMAGE"},
			{"e", "help.commit", "xcat-tower commit OSIMAGE"},
			{"v", "help.diff", "xcat-tower diff OSIMAGE OSIMAGE"},
			{"x", "help.prune", "xcat-tower prune OSIMAGE"},
			{"p", "help.pause", "xcat-tower pause|resume TASK"},
			{"a", "help.abort", "xcat-tower abort TASK"},
			{"t", "help.retry", "xcat-tower retry TASK"},
			{"u", "help.rollback", "xcat-tower rollback TASK"},
		}...)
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
		out = append(out, "   "+fg(m.th.Of(g.state), m.mark(g.state))+" "+fg(m.th.Says(g.state), fit(words.State(g.state), 20))+fg(m.th.Muted, words.T(g.text)))
	}
	const text, wide = 3 + 90 + 6, 14
	if m.o.ASCII || m.w < text+wide+3 {
		return out
	}
	for i, l := range m.drawn(tower) { // At the right of the keys.
		out[i+1] = fit(out[i+1], text) + l
	}
	return out
}
