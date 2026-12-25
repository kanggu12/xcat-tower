//go:build linux

package report

import (
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/kanggu12/xcat-tower/internal/core/boot"
	"github.com/kanggu12/xcat-tower/internal/core/reason"
	"github.com/kanggu12/xcat-tower/internal/core/rollout"
	"github.com/kanggu12/xcat-tower/internal/core/state"
	"github.com/kanggu12/xcat-tower/internal/engine/diagnose"
	"github.com/kanggu12/xcat-tower/internal/engine/look"
	"github.com/kanggu12/xcat-tower/internal/front/mark"
	"github.com/kanggu12/xcat-tower/internal/front/words"
)

// Diagnosis writes what was found out about nodes: all of it about one, and of several what
// is wrong, with those together that have the same.
func (t Text) Diagnosis(v *look.View, all []diagnose.Finding) {
	if len(all) == 1 {
		t.finding(v, &all[0])
		return
	}
	type group struct {
		state  state.State
		causes string
		names  []string
	}
	var groups []*group
	for _, f := range all {
		var causes []string
		for _, c := range f.Causes {
			causes = append(causes, words.Why(c))
		}
		text := strings.Join(causes, "\n")
		if text == "" && f.State != state.Off { // Its state says it.
			text = words.T("diag.none")
		}
		i := slices.IndexFunc(groups, func(g *group) bool { return g.state == f.State && g.causes == text })
		if i < 0 {
			i, groups = len(groups), append(groups, &group{state: f.State, causes: text})
		}
		groups[i].names = append(groups[i].names, f.Name)
	}
	slices.SortStableFunc(groups, func(a, b *group) int { return len(b.names) - len(a.names) })
	for i, g := range groups {
		if i > 0 {
			fmt.Fprintln(t.W)
		}
		for j, l := range lines(g.names, 60) {
			if j > 0 {
				fmt.Fprintln(t.W, "  "+l)
				continue
			}
			fmt.Fprintln(t.W, mark.Of(g.state, t.ASCII)+" "+l+"  "+words.State(g.state))
		}
		for l := range strings.Lines(g.causes) {
			fmt.Fprintln(t.W, "    "+strings.TrimSuffix(l, "\n"))
		}
	}
}

// finding writes everything about one node.
func (t Text) finding(v *look.View, f *diagnose.Finding) {
	fmt.Fprintln(t.W, mark.Of(f.State, t.ASCII)+" "+f.Name+"  "+words.State(f.State))
	fmt.Fprintln(t.W)
	for _, c := range f.Causes {
		fmt.Fprintln(t.W, "  "+mark.OfTask(mark.Failed, t.ASCII)+" "+words.Why(c))
	}
	if len(f.Causes) == 0 && f.State != state.Off {
		fmt.Fprintln(t.W, "  "+words.T("diag.none"))
	}
	if len(f.Causes) > 0 || f.State != state.Off { // One that is off has nothing above this.
		fmt.Fprintln(t.W)
	}

	fmt.Fprintln(t.W, words.T("diag.start"))
	if f.LogsErr != nil {
		fmt.Fprintln(t.W, "  "+words.Why(f.LogsErr))
	}
	day := ""
	for _, r := range Course(&f.Start) {
		if d := r.At.Local().Format("Jan 2"); d != day { // Once is enough.
			day = d
			fmt.Fprintln(t.W, "  "+d)
		}
		sign := mark.OfTask(mark.Done, t.ASCII)
		if r.Bad {
			sign = mark.OfTask(mark.Failed, t.ASCII)
		}
		fmt.Fprintln(t.W, strings.TrimRight(fmt.Sprintf("  %s  %s %s  %s", r.At.Local().Format("15:04:05"), sign, pad(r.Name, 12), r.Note), " "))
	}
	if len(f.Start.Events) == 0 && f.LogsErr == nil {
		fmt.Fprintln(t.W, "  "+words.T("diag.nostart", f.Since.Local().Format("Jan 2 15:04")))
	}

	rows := NodeRows(v, f.Node)
	if k := f.Touch; k != nil {
		note := Ago(v.At.Sub(k.At))
		if k.Why.Code != "" {
			note = words.Why(reason.New(k.Why.Code, k.Why.About)) + ", " + note
		}
		is := words.T("task.done")
		if k.State != rollout.Ready {
			is = words.T("roll." + string(k.State))
		}
		rows = append(rows, Row{words.T("diag.task"), k.Task.ID + " " + k.Task.Kind + "  " + is, note})
	}
	if len(f.Lost) > 0 {
		rows = append(rows, Row{words.T("diag.lost"), words.N("files", len(f.Lost)), words.T("diag.lost.note") + ": " + strings.Join(f.Lost, " ")})
	}
	fmt.Fprintln(t.W)
	t.Rows(rows)

	fmt.Fprintln(t.W)
	switch c := f.Console; {
	case f.ConsoleErr != nil:
		fmt.Fprintln(t.W, words.T("diag.console", words.Why(f.ConsoleErr)))
	case c == nil:
		fmt.Fprintln(t.W, words.T("diag.noconsole"))
	default:
		fmt.Fprintln(t.W, words.T("diag.console", c.Path+", "+Ago(v.At.Sub(c.At))))
		for _, l := range c.Lines[max(0, len(c.Lines)-8):] {
			fmt.Fprintln(t.W, "  "+l)
		}
	}
}

// Passed is a step of a start as a line.
type Passed struct {
	At   time.Time
	Name string
	Note string
	Bad  bool
}

// Course is how a start went: the first time for each step, and all that went wrong.
func Course(s *boot.Start) []Passed {
	var all []Passed
	seen := map[boot.Step]bool{}
	told := map[string]bool{}
	for _, e := range s.Events {
		name := words.T("step." + e.Step.String())
		if e.Bad != "" {
			note := words.Why(reason.New(e.Bad, e.What))
			if !told[note] {
				all = append(all, Passed{e.At, name, note, true})
			}
			told[note] = true
			continue
		}
		if seen[e.Step] {
			continue
		}
		seen[e.Step] = true
		note := ""
		if e.Step == boot.Address || e.Step == boot.Loader || e.Step == boot.Kernel {
			note = e.What
		}
		all = append(all, Passed{e.At, name, note, false})
	}
	if s.Tries > 1 && len(all) > 0 {
		last := &all[len(all)-1]
		last.Note = strings.TrimPrefix(last.Note+"  "+words.N("diag.tries", s.Tries), "  ")
	}
	return all
}

type diagnosis struct {
	Type    string       `json:"type"`
	Name    string       `json:"name"`
	State   string       `json:"state"`
	Causes  []*why       `json:"causes"`
	CameTo  string       `json:"came_to"` // The last step of its last start.
	Steps   []passed     `json:"steps"`
	LogsNo  *why         `json:"logs_why"` // Why the logs could not be read, or not all.
	Since   time.Time    `json:"logs_since"`
	Console *consoleTail `json:"console"`
	Task    *touch       `json:"last_task"`
	Lost    []string     `json:"lost_capabilities"`
}

type passed struct {
	Step string    `json:"step"`
	At   time.Time `json:"at"`
	What string    `json:"what,omitempty"`
	Bad  string    `json:"bad,omitempty"`
}

type consoleTail struct {
	Path  string       `json:"path"`
	At    time.Time    `json:"at"`
	Old   bool         `json:"old"` // Nothing was written to it since the start.
	Says  []boot.Heard `json:"says"`
	Lines []string     `json:"lines"`
}

type touch struct {
	ID    string    `json:"id"`
	Kind  string    `json:"kind"`
	State string    `json:"state"`
	Why   *why      `json:"why"`
	At    time.Time `json:"at"`
}

// Diagnosis writes a line for each node.
func (l Lines) Diagnosis(_ *look.View, all []diagnose.Finding) {
	for _, f := range all {
		o := diagnosis{Type: "diagnosis", Name: f.Name, State: f.State.String(), Causes: []*why{}, CameTo: f.Start.Furthest().String(),
			Steps: []passed{}, LogsNo: whyOf(f.LogsErr), Lost: append([]string{}, f.Lost...), Since: f.Since.UTC().Truncate(time.Second)}
		for _, c := range f.Causes {
			o.Causes = append(o.Causes, whyOf(c))
		}
		for _, e := range f.Start.Events {
			o.Steps = append(o.Steps, passed{e.Step.String(), e.At.UTC(), e.What, e.Bad})
		}
		if c := f.Console; c != nil {
			o.Console = &consoleTail{c.Path, c.At.UTC().Truncate(time.Second), f.Old, append([]boot.Heard{}, f.Heard...), c.Lines[max(0, len(c.Lines)-20):]}
		}
		if k := f.Touch; k != nil {
			o.Task = &touch{k.Task.ID, k.Task.Kind, string(k.State), nil, k.At.UTC().Truncate(time.Second)}
			if k.Why.Code != "" {
				o.Task.Why = whyOf(reason.New(k.Why.Code, k.Why.About))
			}
		}
		_ = l.enc.Encode(o)
	}
}
