//go:build linux

package report

import (
	"cmp"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/kanggu12/xcat-tower/internal/core/image"
	"github.com/kanggu12/xcat-tower/internal/core/nodes"
	"github.com/kanggu12/xcat-tower/internal/core/rollout"
	"github.com/kanggu12/xcat-tower/internal/core/task"
	"github.com/kanggu12/xcat-tower/internal/core/visible"
	"github.com/kanggu12/xcat-tower/internal/engine/build"
	"github.com/kanggu12/xcat-tower/internal/front/mark"
	"github.com/kanggu12/xcat-tower/internal/front/words"
	"github.com/kanggu12/xcat-tower/internal/machine/store"
)

// Went is how far a task has come.
func Went(t *store.Task) mark.Went {
	switch {
	case t.Result == task.OK:
		return mark.Done
	case t.Result == task.Broke:
		return mark.Failed
	case t.Result == task.Stopped:
		return mark.Stopped
	case t.Running:
		return mark.Going
	case t.Phase == string(rollout.Paused):
		return mark.Paused
	case t.Phase == string(rollout.Resting):
		return mark.Held
	}
	return mark.Cut // Nobody works at it, and it has not ended.
}

// Stands is how it stands, for people. One that was asked to stop still runs, and somebody
// who has just asked wants to see that it has heard.
func Stands(t *store.Task) string {
	switch went := Went(t); {
	case went == mark.Going && t.Phase == string(rollout.Stopping):
		return words.T("task.stopping")
	case went == mark.Going && t.Phase == string(rollout.Aborting):
		return words.T("task.aborting")
	default:
		return words.T("task." + went.String())
	}
}

// Took writes how long something took: "3 min 15 s".
func Took(d time.Duration) string {
	d = max(0, d)
	switch {
	case d < 10*time.Second:
		return words.T("took.short", d.Seconds())
	case d < time.Minute:
		return words.T("age.seconds", int(d.Seconds()))
	case d < time.Hour:
		return words.T("took.minutes", int(d.Minutes()), int(d.Seconds())%60)
	}
	return words.T("took.hours", int(d.Hours()), int(d.Minutes())%60)
}

// step is how wide the names of steps are written.
const step = 12

// Step is one line about a step of a task. now is for one that is being done.
func (t Text) Step(s task.Step, going bool, now time.Time) string {
	went := mark.Done
	end := s.Ended
	switch {
	case s.Err != nil:
		went = mark.Failed
	case s.Ended.IsZero() && going:
		went, end = mark.Going, now
	case s.Ended.IsZero():
		went = mark.Cut
	}
	line := mark.OfTask(went, t.ASCII) + " " + pad(s.Name, max(step, t.Wide))
	if !end.IsZero() {
		line += " " + pad(Took(end.Sub(s.Began)), 13)
	}
	switch {
	case s.Err != nil:
		line += " " + words.Why(s.Err)
	case s.Says != "":
		line += " " + s.Says
	}
	return "  " + strings.TrimRight(line, " ")
}

// Task is the first line about a task.
func (t Text) Task(p task.Plan) {
	parts := append([]string{p.ID, p.Kind}, p.Images...)
	if p.Nodes > 0 {
		parts = append(parts, words.N("head.nodes", p.Nodes))
	}
	fmt.Fprintln(t.W, strings.Join(parts, "  "))
}

// Ended is the last line about a task, once nobody works at it any more.
func (t Text) Ended(k *store.Task) {
	went := Went(k)
	line := words.T("task." + went.String())
	if !k.Ended.IsZero() && len(k.Steps) > 0 { // Without a step nothing took any time.
		line += "  " + Took(k.Ended.Sub(k.Began))
	}
	if k.Result == task.Stopped && k.Err != nil {
		line += "  " + words.Why(k.Err)
	}
	fmt.Fprintln(t.W, mark.OfTask(went, t.ASCII)+" "+line)
}

// Made tells what a build came to.
func (t Text) Made(r *image.Record) {
	if !r.Whole.IsZero() {
		fmt.Fprintln(t.W, "  "+words.T("build.made", Size(r.Packed()), Size(r.Unpacked), words.N("packages", len(r.Packages))))
	}
}

// Tasks lists tasks.
func (t Text) Tasks(all []*store.Task, now time.Time) {
	if len(all) == 0 {
		fmt.Fprintln(t.W, words.T("tasks.none"))
		return
	}
	var rows [][]string
	for _, k := range all {
		what := ""
		if n := len(k.Steps); n > 0 && k.Result != task.OK {
			what = k.Steps[n-1].Name
		}
		if k.Err != nil {
			what = strings.TrimPrefix(what+": "+words.Why(k.Err), ": ")
		}
		if k.Of != "" {
			what = strings.TrimPrefix(what+"  "+words.T("tasks.of", k.Of), "  ")
		}
		images := strings.Join(k.Images, " ")
		if n := len(k.Images); n > 2 { // All of them would make the table wider than any terminal.
			images = words.T("tasks.more", k.Images[0], words.Count(n-1))
		}
		count := ""
		if k.Nodes > 0 {
			count = words.Count(k.Nodes)
		}
		rows = append(rows, []string{mark.OfTask(Went(k), t.ASCII) + " " + k.ID, k.Kind, images, count,
			Stands(k), Ago(now.Sub(k.At)), k.By, what})
	}
	table(t.W, "", []column{{"  " + words.T("col.task"), false}, {words.T("col.does"), false}, {words.T("col.image"), false}, {words.T("col.nodes"), true},
		{words.T("col.state"), false}, {words.T("col.began"), true}, {words.T("col.by"), false}, {words.T("col.at"), false}}, rows)
}

// Builds returns the builds of a recipe, or of every one, the newest first.
func Builds(all map[string]*image.Record, recipe string) []*image.Record {
	some := slices.Collect(maps.Values(all))
	some = slices.DeleteFunc(some, func(r *image.Record) bool { return recipe != "" && r.Recipe != recipe })
	slices.SortFunc(some, func(a, b *image.Record) int {
		return cmp.Or(nodes.Compare(a.Recipe, b.Recipe), b.At.Compare(a.At), nodes.Compare(b.Name, a.Name))
	})
	return some
}

// Fitness is what can be done with a build, for people and programs.
func Fitness(r *image.Record, d *image.Deletion) string {
	switch {
	case d != nil && !d.Gone.IsZero():
		return "deleted"
	case d.Half():
		return "half-gone"
	case r.Fit():
		return "ready"
	case r.Rejected != "":
		return "rejected"
	case !r.Whole.IsZero():
		return "unchecked"
	}
	return "unfinished"
}

// History lists builds.
func (t Text) History(all []*image.Record, gone map[string]*image.Deletion, now time.Time) {
	if len(all) == 0 {
		fmt.Fprintln(t.W, words.T("history.none"))
		return
	}
	var rows [][]string
	last := ""
	for _, r := range all {
		if last != "" && last != r.Recipe {
			rows = append(rows, make([]string, 7)) // Room between two recipes.
		}
		last = r.Recipe
		fit := Fitness(r, gone[r.Name])
		sign := " " // There is nothing any more that it could be about.
		if fit != "deleted" {
			sign = mark.OfTask(map[string]mark.Went{"ready": mark.Done, "rejected": mark.Failed, "unchecked": mark.Stopped, "unfinished": mark.Cut, "half-gone": mark.Cut}[fit], t.ASCII)
		}
		size := ""
		if n := r.Packed(); n > 0 {
			size = Size(n)
		}
		say := r.Note
		if r.Rejected != "" {
			say = r.Rejected
		}
		made := "" // Nobody has said when, for one that was brought.
		if !r.At.IsZero() {
			made = Ago(now.Sub(r.At))
		}
		rows = append(rows, []string{sign + " " + r.Name, words.T("build." + fit), made, size, r.Kernel, r.By, say})
	}
	table(t.W, "", []column{{"  " + words.T("col.image"), false}, {words.T("col.state"), false}, {words.T("col.made"), true},
		{words.T("col.size"), true}, {words.T("col.kernel"), false}, {words.T("col.by"), false}, {words.T("col.note"), false}}, rows)
}

// Diff tells what is not the same in two images.
func (t Text) Diff(a, b string, d *image.Changes) {
	to := "→"
	if t.ASCII {
		to = "->"
	}
	fmt.Fprintf(t.W, "%s %s %s\n", a, to, b)
	if d.None() {
		fmt.Fprintln(t.W, words.T("diff.none"))
		return
	}
	section := func(title string, all []image.Change) {
		if len(all) == 0 {
			return
		}
		fmt.Fprintf(t.W, "\n%s\n", title)
		wide := 0
		for _, c := range all {
			wide = max(wide, len(c.Name))
		}
		for _, c := range all {
			sign, value := " ", c.Old+" "+to+" "+c.New
			switch "" {
			case c.Old:
				sign, value = "+", c.New
			case c.New:
				sign, value = "-", c.Old
			}
			fmt.Fprintln(t.W, strings.TrimRight(sign+" "+pad(c.Name, wide)+"  "+value, " "))
		}
	}
	for _, k := range d.Kernel {
		t.Rows([]Row{{words.T("diff.kernel"), cmp.Or(k.Old, "?") + " " + to + " " + cmp.Or(k.New, "?"), ""}})
	}
	section(words.N("diff.packages", len(d.Packages)), d.Packages)
	section(words.T("diff.attrs"), d.Attrs)
	for _, f := range d.Lists {
		fmt.Fprintf(t.W, "\n%s\n", f.Path)
		for _, l := range f.Lines {
			fmt.Fprintln(t.W, l[:1]+" "+visible.Text(l[1:]))
		}
	}
}

// Brought tells what became of what was known about images.
func (t Text) Brought(all []build.Brought, dry bool) {
	fresh, had := 0, 0
	for _, b := range all {
		switch {
		case b.Err != nil:
			fmt.Fprintln(t.W, mark.OfTask(mark.Failed, t.ASCII)+" "+b.Image+"  "+words.Why(b.Err))
		case b.New:
			fresh++
		default:
			had++
		}
	}
	if dry {
		fmt.Fprintln(t.W, words.T("import.would", words.Count(fresh), words.Count(had)))
		return
	}
	fmt.Fprintln(t.W, words.T("import.new", words.Count(fresh), words.Count(had)))
}

// Audit lists who did what.
func (t Text) Audit(all []store.Entry) {
	if len(all) == 0 {
		fmt.Fprintln(t.W, words.T("audit.none"))
		return
	}
	var rows [][]string
	for _, e := range all {
		what := strings.Join(e.Command, " ")
		if e.Result != "" {
			what = words.T("task."+e.Result) + "  " + strings.Join(e.Images, " ")
		}
		rows = append(rows, []string{e.At.Local().Format("2006-01-02 15:04:05"), e.By, e.Task, what})
	}
	table(t.W, "", []column{{words.T("col.when"), false}, {words.T("col.by"), false}, {words.T("col.task"), false}, {words.T("col.what"), false}}, rows)
}

// Plan shows what a build would do. commands are the lines that would run.
func (t Text) Plan(p *build.Plan, commands []string) {
	rows := []Row{{Name: words.T("plan.image"), Value: p.Image.Name}, {Name: words.T("image.folder"), Value: p.Image.Folder}}
	need := words.T("plan.need.unknown", Size(p.Free))
	if p.Need > 0 {
		need = words.T("plan.need", Size(p.Need), Size(p.Free))
	}
	rows = append(rows, Row{Name: words.T("plan.room"), Value: need})
	t.Rows(rows)
	fmt.Fprintln(t.W)
	for _, c := range commands {
		fmt.Fprintln(t.W, "  "+c)
	}
}

// Event writes the line of something that happened in a task.
func (l Lines) Event(id string, e task.Event) {
	_ = l.enc.Encode(struct {
		Type string `json:"type"`
		Task string `json:"task"`
		task.Event
	}{"event", id, e})
}

// Task writes the line of a task.
func (l Lines) Task(k *store.Task) {
	type part struct {
		Name  string     `json:"name"`
		Began time.Time  `json:"began"`
		Ended *time.Time `json:"ended"`
		Why   *why       `json:"why"`
		Says  string     `json:"says,omitempty"`
	}
	steps := []part{}
	for _, s := range k.Steps {
		steps = append(steps, part{s.Name, s.Began, moment(s.Ended), whyOf(s.Err), s.Says})
	}
	_ = l.enc.Encode(struct {
		Type   string     `json:"type"`
		ID     string     `json:"id"`
		Kind   string     `json:"kind"`
		State  string     `json:"state"`
		Images []string   `json:"images"`
		By     string     `json:"by"`
		Host   string     `json:"host"`
		At     time.Time  `json:"at"`
		Ended  *time.Time `json:"ended"`
		Why    *why       `json:"why"`
		Note   string     `json:"note,omitempty"`
		Nodes  int        `json:"nodes,omitempty"`
		Of     string     `json:"of,omitempty"` // The task that it does again or takes back.
		Steps  []part     `json:"steps"`
	}{"task", k.ID, k.Kind, Went(k).String(), k.Images, k.By, k.Host, k.At, moment(k.Ended), whyOf(k.Err), k.Note, k.Nodes, k.Of, steps})
}

// moment is null for a time that has not come.
func moment(t time.Time) *time.Time {
	if t.IsZero() {
		return nil
	}
	return &t
}

// Build writes the line of a build. What is long is left out.
func (l Lines) Build(r *image.Record, d *image.Deletion) {
	var gone *time.Time
	if d != nil {
		gone = moment(d.Gone)
	}
	_ = l.enc.Encode(struct {
		Type     string     `json:"type"`
		Name     string     `json:"name"`
		Recipe   string     `json:"recipe"`
		From     string     `json:"from,omitempty"` // The image that it is a changed copy of.
		State    string     `json:"state"`
		Kind     string     `json:"kind"`
		Task     string     `json:"task"`
		At       *time.Time `json:"at"` // null for one that was brought, when nobody knows it.
		Whole    *time.Time `json:"whole_at"`
		By       string     `json:"by"`
		Note     string     `json:"note,omitempty"`
		Rejected string     `json:"rejected,omitempty"`
		ID       string     `json:"id,omitempty"`
		Kernel   string     `json:"kernel,omitempty"`
		Folder   string     `json:"folder"`
		Size     int64      `json:"size"`
		Unpacked int64      `json:"unpacked"`
		Deleted  *time.Time `json:"deleted_at"`
	}{"build", r.Name, r.Recipe, r.From, Fitness(r, d), r.Kind, r.Task, moment(r.At), moment(r.Whole), r.By, r.Note, r.Rejected, r.ID, r.Kernel, r.Folder, r.Packed(), r.Unpacked, gone})
}

// Diff writes the line of a comparison.
func (l Lines) Diff(a, b string, d *image.Changes) {
	_ = l.enc.Encode(struct {
		Type string `json:"type"`
		Old  string `json:"old"`
		New  string `json:"new"`
		*image.Changes
	}{"diff", a, b, d})
}

// Brought writes a line for each image that something was known about.
func (l Lines) Brought(all []build.Brought) {
	for _, b := range all {
		_ = l.enc.Encode(struct {
			Type  string `json:"type"`
			Image string `json:"image"`
			New   bool   `json:"new"`
			Why   *why   `json:"why"`
		}{"import", b.Image, b.New, whyOf(b.Err)})
	}
}

// Audit writes a line for each entry.
func (l Lines) Audit(all []store.Entry) {
	for _, e := range all {
		_ = l.enc.Encode(struct {
			Type string `json:"type"`
			store.Entry
		}{"entry", e})
	}
}

// Plan writes the line of what a build would do.
func (l Lines) Plan(p *build.Plan, commands []string) {
	_ = l.enc.Encode(struct {
		Type     string   `json:"type"`
		Image    string   `json:"image"`
		Recipe   string   `json:"recipe"`
		Folder   string   `json:"folder"`
		Need     int64    `json:"need"` // 0 when nobody knows.
		Free     int64    `json:"free"`
		Steps    []string `json:"steps"`
		Commands []string `json:"commands"`
	}{"plan", p.Image.Name, p.Image.Recipe, p.Image.Folder, p.Need, p.Free, p.Steps, commands})
}

// Done writes the last line of a command that worked at a task, or would have.
func (l Lines) Done(command string, exit int, id string, changed bool, err error) {
	_ = l.enc.Encode(Result{Type: "result", Format: Format, Command: command, Exit: exit, Error: whyOf(err), Task: id, Changed: &changed})
}
