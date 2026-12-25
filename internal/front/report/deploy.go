//go:build linux

package report

import (
	"cmp"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/charmbracelet/x/ansi"

	"github.com/kanggu12/xcat-tower/internal/core/fact"
	"github.com/kanggu12/xcat-tower/internal/core/nodes"
	"github.com/kanggu12/xcat-tower/internal/core/reason"
	"github.com/kanggu12/xcat-tower/internal/core/rollout"
	"github.com/kanggu12/xcat-tower/internal/core/state"
	"github.com/kanggu12/xcat-tower/internal/core/task"
	"github.com/kanggu12/xcat-tower/internal/engine/deploy"
	"github.com/kanggu12/xcat-tower/internal/front/mark"
	"github.com/kanggu12/xcat-tower/internal/front/words"
	"github.com/kanggu12/xcat-tower/internal/machine/store"
)

// Images are the osimages that a plan gives to nodes.
func Images(p *rollout.Plan) []string {
	all := map[string]bool{}
	for i := range p.Nodes {
		if p.Assign {
			all[p.Nodes[i].To] = true
		}
	}
	return slices.SortedFunc(maps.Keys(all), nodes.Compare)
}

// Rollout shows what a plan would do to nodes, and which it leaves as they are.
func (t Text) Rollout(p *deploy.Plan) {
	if len(p.Nodes) > 0 {
		fmt.Fprintln(t.W, strings.Join(append([]string{p.Kind}, Images(p.Plan)...), "  "))
		t.Rows(rollRows(p))
	}
	if len(p.Left) == 0 {
		return
	}
	type key struct {
		weight deploy.Weight
		why    string
	}
	left := map[key][]string{}
	for _, l := range p.Left {
		k := key{p.Weight(l), words.Why(l.Why)}
		left[k] = append(left[k], l.Name)
	}
	fmt.Fprintln(t.W, words.T("roll.left"))
	wide := 0
	var rows [][3]string
	for _, k := range slices.SortedFunc(maps.Keys(left), func(a, b key) int { return cmp.Or(cmp.Compare(b.weight, a.weight), cmp.Compare(a.why, b.why)) }) {
		sign := map[deploy.Weight]string{deploy.Fine: mark.OfTask(mark.Done, t.ASCII), deploy.Kept: mark.OfTask(mark.Stopped, t.ASCII),
			deploy.Missed: mark.OfTask(mark.Failed, t.ASCII), deploy.Unread: mark.Of(state.Unknown, t.ASCII)}[k.weight]
		for i, l := range lines(left[k], 40) {
			row := [3]string{" ", l, ""}
			if i == 0 {
				row = [3]string{sign, l, k.why}
			}
			rows, wide = append(rows, row), max(wide, ansi.StringWidth(l))
		}
	}
	for _, r := range rows {
		fmt.Fprintln(t.W, strings.TrimRight("  "+r[0]+" "+pad(r[1], wide)+"  "+r[2], " "))
	}
}

// rollRows are the facts about a plan that somebody looks at before it begins.
func rollRows(p *deploy.Plan) []Row {
	runs := map[string]int{}
	down := map[string]bool{} // By their BMCs.
	for _, n := range p.View.Nodes {
		down[n.Name] = fact.Is(n.Power, false)
	}
	var off int
	var hand, stay, outside, silent, cut int
	var stuck []string // Those that nothing is known for to go back to.
	apart := 0
	said := map[string]bool{} // Why those are out of the scheduler.
	var size int64
	loads := map[int64]bool{}
	for i := range p.Nodes {
		n := &p.Nodes[i]
		switch {
		case n.Well || !down[n.Name]:
			runs[n.Ran]++
		default: // What it ran is of no matter now.
			off++
		}
		if n.Outside && p.Drain && !n.Stay {
			outside++
		}
		if n.Apart != "" && !n.Stay {
			apart++
			said[n.Apart] = true
		}
		if n.Cut {
			cut++
		}
		if !n.Well && !down[n.Name] {
			silent++
		}
		goes := false
		switch {
		case n.Stay:
			stay++
		case n.ByHand && !p.Off:
			hand++
		default:
			goes = p.Boot
		}
		if goes && !n.Disk && p.Size[n.To] > 0 {
			size += p.Size[n.To]
			loads[p.Size[n.To]] = true
		}
		if _, ok := p.View.Images[cmp.Or(n.Ran, n.Had)]; p.Assign && !ok {
			stuck = append(stuck, n.Name)
		}
	}
	var names []string
	for i := range p.Nodes {
		names = append(names, p.Nodes[i].Name)
	}
	count := words.Count(len(names))
	if len(p.Left) > 0 {
		count = words.T("roll.of", count, words.Count(len(names)+len(p.Left)))
	}
	rows := []Row{}
	for i, l := range lines(names, 60) {
		row := Row{Name: words.T("roll.nodes"), Value: count, Note: l}
		if i > 0 {
			row = Row{Note: l}
		}
		rows = append(rows, row)
	}
	title := words.T("roll.run")
	for _, image := range slices.SortedFunc(maps.Keys(runs), func(a, b string) int {
		if a == "" || b == "" { // What is not known comes last.
			return cmp.Compare(len(b), len(a))
		}
		return cmp.Or(runs[b]-runs[a], nodes.Compare(a, b))
	}) {
		rows = append(rows, Row{title, words.Count(runs[image]), cmp.Or(image, words.T("roll.nothing"))})
		title = ""
	}
	if off > 0 {
		rows = append(rows, Row{title, words.Count(off), words.T("roll.down")})
	}
	add := func(name string, n int, note string) {
		if n > 0 {
			rows = append(rows, Row{words.T(name), words.Count(n), note})
		}
	}
	if busy := p.Busy(); cut > 0 {
		add("roll.jobs", busy, words.T("roll.ended"))
	} else {
		add("roll.jobs", busy, words.T("roll.waits", age(p.DrainWait)))
	}
	if p.Kind != task.PowerOn {
		add("roll.silent", silent, words.T("roll.last"))
	}
	add("roll.outside", outside, words.T("roll.outside.note"))
	if note := words.T("roll.apart.note"); len(said) == 1 {
		add("roll.apart", apart, note+": "+slices.Collect(maps.Keys(said))[0])
	} else {
		add("roll.apart", apart, note)
	}
	add("roll.hand", hand, words.T("roll.hand.note"))
	add("roll.stay", stay, words.T("roll.stay.note"))
	add("roll.stuck", len(stuck), strings.Join(nodes.Fold(stuck), ","))
	if size > 0 {
		each := ""
		if len(loads) == 1 && len(p.Nodes) > 1 {
			each = words.T("roll.each", Size(slices.Collect(maps.Keys(loads))[0]))
		}
		rows = append(rows, Row{words.T("roll.load"), Size(size), each})
	}
	if len(p.Cargo) > 0 {
		var all int64
		var to []string
		for _, c := range p.Cargo {
			if all += c.Size; !slices.Contains(to, c.Server) {
				to = append(to, c.Server)
			}
		}
		rows = append(rows, Row{words.T("roll.cargo"), Size(all), words.T("roll.cargo.note", strings.Join(nodes.Fold(to), ","))})
	}
	if p.Boot || p.Off {
		switch {
		case p.Canary > 0 && p.StopThere:
			rows = append(rows, Row{words.T("roll.first"), words.Count(min(p.Canary, len(p.Nodes))), words.T("roll.first.stop")})
		case p.Canary > 0:
			rows = append(rows, Row{words.T("roll.first"), words.Count(min(p.Canary, len(p.Nodes))), words.T("roll.first.note", words.Count(p.Fanout), words.N("count.failures", p.StopAfter))})
		default:
			rows = append(rows, Row{words.T("roll.wide"), words.Count(p.Fanout), words.T("roll.wide.note", words.N("count.failures", p.StopAfter))})
		}
	}
	return rows
}

// Commands shows what a plan would run.
func (t Text) Commands(all []deploy.Command) {
	fmt.Fprintln(t.W, words.T("roll.commands"))
	for _, c := range all {
		fmt.Fprintln(t.W, "  "+command(c))
	}
}

// command is one line for something that would be run, and where.
func command(c deploy.Command) string {
	some := strings.Join(nodes.Fold(c.Nodes), ",")
	switch {
	case c.Step != "" && c.Within:
		return words.T("roll.step", some, c.Step) + " " + c.Line
	case c.Step != "":
		return words.T("roll.step.here", some, c.Step) + " " + c.Line
	case c.Within:
		return words.T("roll.within", some) + " " + c.Line
	}
	return c.Line
}

// Rollout writes a line for each node that was asked for, and one with the whole of it.
func (l Lines) Rollout(p *deploy.Plan, commands []deploy.Command) {
	type node struct {
		Type    string `json:"type"`
		Name    string `json:"name"`
		Goes    bool   `json:"goes"`
		To      string `json:"to,omitempty"`       // The osimage that it gets, or starts again with.
		Had     string `json:"assigned,omitempty"` // Now.
		Ran     string `json:"running,omitempty"`  // Now.
		Busy    bool   `json:"jobs"`
		Cut     bool   `json:"jobs_end,omitempty"`      // They are not waited for.
		Silent  bool   `json:"silent,omitempty"`        // It does not answer.
		ByHand  bool   `json:"by_hand,omitempty"`       // Somebody has to switch it on.
		Stay    bool   `json:"only_assigned,omitempty"` // It runs its image already.
		Outside bool   `json:"unscheduled,omitempty"`
		Apart   string `json:"kept_out,omitempty"` // Why it is out of the scheduler, and stays out.
		Why     *why   `json:"why"`                // Why it is left as it is.
	}
	for i := range p.Nodes {
		n := &p.Nodes[i]
		_ = l.enc.Encode(node{"plan-node", n.Name, true, n.To, n.Had, n.Ran, n.Busy, n.Cut, !n.Well, n.ByHand, n.Stay, n.Outside && p.Drain, n.Apart, nil})
	}
	for _, left := range p.Left {
		_ = l.enc.Encode(node{Type: "plan-node", Name: left.Name, Why: whyOf(left.Why)})
	}
	cargo := []carried{}
	for _, c := range p.Cargo {
		cargo = append(cargo, carried{c.Server, c.Image, c.Size})
	}
	run := []string{}
	for _, c := range commands {
		run = append(run, command(c))
	}
	_ = l.enc.Encode(struct {
		Type      string    `json:"type"`
		Kind      string    `json:"kind"`
		Images    []string  `json:"images"`
		Nodes     int       `json:"nodes"`
		Left      int       `json:"left"`
		Busy      int       `json:"jobs"` // How many nodes have some.
		Canary    int       `json:"canary"`
		StopThere bool      `json:"stop_after_canary"`
		Fanout    int       `json:"fanout"`
		StopAfter int       `json:"stop_after_failures"`
		Copies    []carried `json:"copies"` // To service nodes, before nodes behind them are taken.
		Commands  []string  `json:"commands"`
	}{"plan", p.Kind, append([]string{}, Images(p.Plan)...), len(p.Nodes), len(p.Left), p.Busy(), p.Canary, p.StopThere, p.Fanout, p.StopAfter, cargo, run})
}

// carried is an osimage that is copied to a service node.
type carried struct {
	Server string `json:"server"`
	Image  string `json:"image"`
	Size   int64  `json:"size"`
}

// Rolling follows a task whose nodes are on their way.
type Rolling struct {
	Text
	plan *rollout.Plan
	run  *rollout.Run
	was  task.Event // The last thing that was asked for.
	bad  int        // How many nodes have failed since then.
}

// NewRolling returns one that has seen nothing yet.
func NewRolling(t Text, p *rollout.Plan) *Rolling {
	return &Rolling{Text: t, plan: p, run: rollout.Fold(p, nil)}
}

// Failed is how many nodes have failed since something was last asked for.
func (r *Rolling) Failed() int { return r.bad }

// Counts is how many nodes are in each state.
func (r *Rolling) Counts() map[string]int {
	all := map[string]int{}
	for _, at := range r.run.Nodes {
		all[string(at.State)]++
	}
	return all
}

// Event takes the next event, and returns what people are told about it. Most of them only
// change the numbers.
func (r *Rolling) Event(e task.Event) []string {
	stopping := r.run.Phase == rollout.Stopping || r.run.Phase == rollout.Aborting
	r.run.Add(e)
	why := ""
	if e.Code != "" {
		why = words.Why(e.Why())
	}
	line := func(went mark.Went, names []string, text string) (all []string) {
		for i, l := range lines(names, 60) {
			if i == 0 {
				l = mark.OfTask(went, r.ASCII) + " " + strings.TrimSpace(l+"  "+text)
			} else {
				l = "  " + l
			}
			all = append(all, "  "+l)
		}
		return all
	}
	say := func(key string) string { return strings.TrimSpace(words.T(key) + "  " + why) }
	switch e.What {
	case task.Goes:
		switch rollout.State(e.To) {
		case rollout.Ready:
			if r.plan.Off {
				return line(mark.Done, e.Nodes, say("at.off"))
			}
			return line(mark.Done, e.Nodes, say("at.ready"))
		case rollout.Failed:
			r.bad += len(e.Nodes)
			return line(mark.Failed, e.Nodes, say("at.failed"))
		case rollout.Skipped:
			return line(mark.Stopped, e.Nodes, say("at.skipped"))
		case rollout.Held:
			return line(mark.Held, e.Nodes, say("at.held"))
		}
	case task.Turns:
		switch to := rollout.Phase(e.To); {
		case to == rollout.Window:
			if r.plan.StopThere {
				return []string{"  " + words.T("roll.passed")}
			}
			return []string{"  " + words.T("roll.follow")}
		case to == rollout.Stopping && !stopping:
			return []string{"  " + words.T("roll.stopping", why)}
		}
	case task.Did:
		if rollout.Verb(e.Verb) == rollout.Copy {
			if why != "" {
				return line(mark.Failed, []string{e.On}, why)
			}
			return line(mark.Done, []string{e.On}, words.T("roll.copied", e.To))
		}
	case task.Asked:
		r.was, r.bad = e, 0
		return []string{"  " + words.T("roll.asked", e.By, e.About)}
	case task.Hooked:
		if why != "" {
			return []string{"  " + mark.OfTask(mark.Failed, r.ASCII) + " " + words.T("roll.hook", e.On, why)}
		}
	}
	return nil
}

// onWay are the states that a node passes, as the live line has them.
var onWay = []rollout.State{rollout.Draining, rollout.Assigning, rollout.Leaving, rollout.Booting, rollout.Halting, rollout.Checking,
	rollout.Returning, rollout.Undoing, rollout.Mending, rollout.Held, rollout.Failed, rollout.Skipped, rollout.Waiting}

// Line is how it stands, in one line: "◐ 31 of 203 ready, 20 draining, 131 waiting".
func (r *Rolling) Line(went mark.Went) string {
	return "  " + mark.OfTask(went, r.ASCII) + " " + r.Sum(false)
}

// Sum is the same without a sign. over is set when nothing more comes.
func (r *Rolling) Sum(over bool) string {
	counts := r.Counts()
	key := "roll.ready"
	if r.plan.Off {
		key = "roll.off"
	}
	parts := []string{words.T(key, words.Count(counts[string(rollout.Ready)]), words.Count(len(r.plan.Nodes)))}
	for _, s := range onWay {
		key := "roll." + string(s)
		if s == rollout.Waiting && over { // Nothing comes any more.
			key = "roll.never"
		}
		if n := counts[string(s)]; n > 0 {
			parts = append(parts, words.Count(n)+" "+words.T(key))
		}
	}
	if some := r.run.Copying; len(some) > 0 && !over {
		parts = append(parts, words.T("roll.copying", strings.Join(nodes.Fold(some), ",")))
	}
	return strings.Join(parts, ", ")
}

// Rolled is the last lines about a task whose nodes were on their way, and what can be
// done next.
func (r *Rolling) Rolled(k *store.Task) {
	went := Went(k)
	line := mark.OfTask(went, r.ASCII) + " " + words.T("task."+went.String())
	if !k.Ended.IsZero() {
		line += "  " + Took(k.Ended.Sub(k.Began))
	}
	fmt.Fprintln(r.W, line+"  "+r.Sum(k.Result != ""))
	if k.Err != nil && (went == mark.Paused || k.Result != "") {
		fmt.Fprintln(r.W, "  "+words.Why(k.Err))
	}
	counts := r.Counts()
	next := ""
	switch {
	case went == mark.Paused || went == mark.Cut:
		next = "roll.next.paused"
	case went == mark.Held:
		next = "roll.next.held"
	case k.Result == task.Broke && counts[string(rollout.Failed)]+counts[string(rollout.Skipped)] > 0:
		if next = "roll.next.failed"; !r.plan.Assign || counts[string(rollout.Ready)] == 0 { // There is nothing to take back.
			next = "roll.next.again"
		}
	}
	if next != "" {
		fmt.Fprintln(r.W, "  "+words.T(next, k.ID))
	}
}

// Script is one that was made of a profile.
func (l Lines) Script(profile, text string) {
	_ = l.enc.Encode(struct {
		Type    string `json:"type"`
		Profile string `json:"profile"`
		Text    string `json:"text"`
	}{"script", profile, text})
}

// Locks lists who has which nodes.
func (t Text) Locks(all map[string]store.Hold, now time.Time) {
	if len(all) == 0 {
		fmt.Fprintln(t.W, words.T("locks.none"))
		return
	}
	var rows [][]string
	for _, g := range held(all) {
		for i, l := range lines(g.names, 40) {
			row := []string{"", "", l, "", "", ""}
			if i == 0 {
				row = []string{mark.OfTask(Went(g.task), t.ASCII) + " " + g.task.ID, g.task.Kind, l, words.T("task." + Went(g.task).String()), Ago(now.Sub(g.task.At)), g.task.By}
			}
			rows = append(rows, row)
		}
	}
	table(t.W, "", []column{{"  " + words.T("col.task"), false}, {words.T("col.does"), false}, {words.T("col.nodes"), false},
		{words.T("col.state"), false}, {words.T("col.began"), true}, {words.T("col.by"), false}}, rows)
}

// Locks writes a line for each task that has nodes.
func (l Lines) Locks(all map[string]store.Hold) {
	for _, g := range held(all) {
		_ = l.enc.Encode(struct {
			Type  string    `json:"type"`
			Task  string    `json:"task"`
			Kind  string    `json:"kind"`
			State string    `json:"state"`
			By    string    `json:"by"`
			At    time.Time `json:"at"`
			Nodes []string  `json:"nodes"`
		}{"lock", g.task.ID, g.task.Kind, Went(g.task).String(), g.task.By, g.task.At, g.names})
	}
}

type holder struct {
	task  *store.Task
	names []string
}

// held puts nodes together that the same task has.
func held(all map[string]store.Hold) []*holder {
	of := map[string]*holder{}
	for n, h := range all {
		if of[h.Task.ID] == nil {
			of[h.Task.ID] = &holder{task: h.Task}
		}
		of[h.Task.ID].names = append(of[h.Task.ID].names, n)
	}
	some := slices.Collect(maps.Values(of))
	for _, g := range some {
		slices.SortFunc(g.names, nodes.Compare)
	}
	slices.SortFunc(some, func(a, b *holder) int { return task.Number(a.task.ID) - task.Number(b.task.ID) })
	return some
}

// Holders names those who have nodes, for one line: "t45 (kim) has c1-c4".
func Holders(all map[string]store.Hold) error {
	var parts []string
	for _, g := range held(all) {
		parts = append(parts, g.task.ID+" ("+g.task.By+"): "+strings.Join(nodes.Fold(g.names), ","))
	}
	return reason.New(reason.Taken, strings.Join(parts, "; "))
}

// Rolled writes the last line of a command that worked at a task with nodes.
func (l Lines) Rolled(command string, exit int, id string, changed bool, counts map[string]int, err error) {
	_ = l.enc.Encode(Result{Type: "result", Format: Format, Command: command, Exit: exit, Error: whyOf(err), Task: id, Changed: &changed, Counts: counts})
}

// Code is the code of a reason, or "".
func Code(err error) string {
	var r *reason.Reason
	if errors.As(err, &r) {
		return r.Code
	}
	return ""
}
