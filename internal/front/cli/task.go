//go:build linux

package cli

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"strings"
	"time"

	"github.com/charmbracelet/x/ansi"
	"github.com/spf13/cobra"

	"github.com/kanggu12/xcat-tower/internal/core/image"
	"github.com/kanggu12/xcat-tower/internal/core/reason"
	"github.com/kanggu12/xcat-tower/internal/core/settings"
	"github.com/kanggu12/xcat-tower/internal/core/task"
	"github.com/kanggu12/xcat-tower/internal/engine/build"
	"github.com/kanggu12/xcat-tower/internal/engine/site"
	"github.com/kanggu12/xcat-tower/internal/engine/work"
	"github.com/kanggu12/xcat-tower/internal/front/report"
	"github.com/kanggu12/xcat-tower/internal/front/words"
	"github.com/kanggu12/xcat-tower/internal/machine/config"
	"github.com/kanggu12/xcat-tower/internal/machine/run"
	"github.com/kanggu12/xcat-tower/internal/machine/store"
	"github.com/kanggu12/xcat-tower/internal/machine/xcat"
	"github.com/kanggu12/xcat-tower/internal/version"
)

// The commands in this file make images, and show what was done and what is being
// done.

// settingsFile is the file of a task with the settings that it goes by, also when they
// are changed while it runs.
const settingsFile = "settings.json"

// here opens this machine's xCAT and the records. The demo has neither.
func (a *app) here(ctx context.Context, read bool) (*site.Site, *store.Store, error) {
	src, err := a.source()
	if err != nil {
		return nil, nil, err
	}
	s, ok := src.(*site.Site)
	if !ok {
		return nil, nil, reason.New(reason.Demo, "")
	}
	if os.Geteuid() != 0 { // The records are root's, and so are the folders of images.
		return nil, nil, reason.New(reason.NotRoot, "")
	}
	records, err := s.Records(ctx, read)
	var newer *store.Newer
	if errors.As(err, &newer) {
		err = reason.New(reason.NewerRecords, "")
	}
	return s, records, err
}

// maker makes images with the settings and the programs of a site.
func (a *app) maker(s *site.Site, records *store.Store, out io.Writer) *build.Maker {
	return &build.Maker{Machine: s, Run: s.Run, Env: s.Env, Store: records, Settings: s.Files.Settings, Host: a.host, Out: out, Now: time.Now}
}

// by is who runs this, by the name from before sudo.
func (a *app) by() string {
	for _, k := range []string{"SUDO_USER", "LOGNAME", "USER"} {
		if v, _ := a.lookup(k); v != "" {
			return v
		}
	}
	return "root"
}

func (a *app) build() *cobra.Command {
	var note, check string
	var detach, dry bool
	c := &cobra.Command{
		Use: "build OSIMAGE", Args: cobra.MaximumNArgs(1),
		Short: "Make a new image from an osimage, beside those that are there",
		RunE: func(c *cobra.Command, args []string) error {
			if (len(args) == 0) == (check == "") {
				a.began = false
				return errors.New(words.T("build.what"))
			}
			s, records, err := a.here(c.Context(), dry)
			if err != nil {
				return err
			}
			m := a.maker(s, records, nil)
			p := task.Plan{Kind: task.Build, By: a.by(), Host: a.host, At: time.Now().UTC(), Program: version.String(), Note: note, Command: a.args}
			if check != "" {
				r, err := records.Image(check)
				if errors.Is(err, fs.ErrNotExist) {
					return reason.New(reason.NotOurs, check)
				}
				if err != nil {
					return err
				}
				if r.Whole.IsZero() {
					return reason.New(reason.NotPacked, check)
				}
				p.From, p.Images = r.Recipe, []string{r.Name}
				return a.start(c, s, records, p, nil, detach)
			}
			plan, err := m.Plan(c.Context(), args[0])
			if err != nil {
				return err
			}
			if dry {
				a.plan(c, s.Files.Settings, plan)
				return nil
			}
			r := &plan.Image
			r.At, r.By, r.Note = p.At, p.By, note
			// Somebody else can have asked for the same name since.
			for err = records.Reserve(r); errors.Is(err, fs.ErrExist); err = records.Reserve(r) {
				if plan, err = m.Plan(c.Context(), args[0]); err != nil {
					return err
				}
				plan.Image.At, plan.Image.By, plan.Image.Note = r.At, r.By, r.Note
				r = &plan.Image
			}
			if err != nil {
				return err
			}
			p.From, p.Images = r.Recipe, []string{r.Name}
			return a.start(c, s, records, p, r, detach)
		},
	}
	c.Flags().StringVar(&note, "note", "", "a line about it that is kept with the image")
	c.Flags().StringVar(&check, "check", "", "ask the build.done hooks about an image again")
	c.Flags().BoolVar(&detach, "detach", false, "return as soon as it has begun")
	c.Flags().BoolVar(&dry, "dry-run", false, "show what would be done, and do nothing")
	return c
}

// plan shows what a build would do.
func (a *app) plan(c *cobra.Command, s *settings.Settings, p *build.Plan) {
	var commands []string
	for _, step := range p.Steps {
		line := func(args []string) {
			if len(args) > 0 {
				commands = append(commands, strings.ReplaceAll(strings.Join(args, " "), "{image}", p.Image.Name))
			}
		}
		switch step {
		case build.Define:
			line([]string{"mkdir", p.Image.Folder})
			line(append([]string{"mkdef"}, xcat.DefineArgs(p.Image.Name, p.Image.Recipe, p.Image.Folder)...))
		case build.Before:
			line(s.Build.Before)
		case build.After:
			line(s.Build.After)
		case build.Generate, build.Pack:
			line([]string{step, p.Image.Name})
		case build.Hooks:
			for _, h := range s.Hook {
				if h.On == build.Hooks {
					line(h.Run)
				}
			}
		}
	}
	if a.json {
		l := report.NewLines(a.out)
		l.Plan(p, commands)
		l.Done(name(c), a.exit, "", false, nil)
		return
	}
	a.text().Plan(p, commands)
}

// start writes a task down, has a process of its own work at it, and follows it.
// r is the image that it makes, or nil when it makes none.
func (a *app) start(c *cobra.Command, s *site.Site, records *store.Store, p task.Plan, r *image.Record, detach bool) error {
	text, err := json.Marshal(s.Files.Settings)
	if err != nil {
		return err
	}
	p, err = work.Start(records, p, map[string][]byte{settingsFile: text}, os.Environ(), func(p task.Plan) error {
		if r != nil {
			r.Task = p.ID
			if err := records.SaveImage(r); err != nil {
				return err
			}
		}
		return records.Note(store.Entry{At: p.At, By: p.By, Host: p.Host, Command: p.Command, Task: p.ID, Images: p.Images})
	})
	if err != nil {
		return err
	}
	if detach {
		if a.json {
			report.NewLines(a.out).Done(name(c), a.exit, p.ID, true, nil)
			return nil
		}
		a.text().Task(p)
		return nil
	}
	return a.follow(c, records, p.ID, false)
}

// follow shows a task until it has ended. The exit status is that of the task.
func (a *app) follow(c *cobra.Command, records *store.Store, id string, output bool) error {
	first, err := records.Task(id)
	if errors.Is(err, fs.ErrNotExist) {
		return reason.New(reason.NoTask, id)
	}
	if err != nil {
		return err
	}
	changed := name(c) != "attach" // It only looks.
	var v work.View
	live := &screenLine{}
	switch {
	case a.json:
		l := report.NewLines(a.out)
		v.Event = func(e task.Event) { l.Event(id, e) }
	default:
		t := a.text()
		t.Task(first.Plan)
		var events []task.Event
		v.Event = func(e task.Event) {
			events = append(events, e)
			if e.What == task.Done || e.What == task.Failed {
				steps := task.Fold(events).Steps
				live.clear(a.out)
				fmt.Fprintln(a.out, t.Step(steps[len(steps)-1], false, time.Now()))
			}
		}
		switch {
		case output:
			v.Output = a.out
		case a.live > 0: // The step that is being done, and the last thing that was said.
			v.Output = live
			v.Tick = func() {
				if steps := task.Fold(events).Steps; len(steps) > 0 && steps[len(steps)-1].Ended.IsZero() {
					now := steps[len(steps)-1]
					now.Says = cmp.Or(live.said, now.Says)
					live.draw(a.out, ansi.Truncate(t.Step(now, true, time.Now()), a.live-1, "…"))
				}
			}
		}
	}
	k, err := work.Follow(c.Context(), records, id, v)
	live.clear(a.out)
	if c.Context().Err() != nil { // Ctrl-C ends the looking, not the work.
		a.exit = exitGoing
		if a.json {
			report.NewLines(a.out).Done(name(c), a.exit, id, changed, nil)
			return nil
		}
		fmt.Fprintln(a.out, words.T("task.goes-on", id))
		return nil
	}
	if err != nil {
		return err
	}
	went := k.Err
	if k.Result != task.OK {
		a.exit = exitSome
	}
	if k.Result == task.Stopped && name(c) == "abort" { // It was asked to end, and that is what it did.
		a.exit, went = exitDone, nil
		if left := using(records, k); len(left) > 0 {
			a.exit, went = exitSome, reason.New(reason.StillUsed, strings.Join(left, ", "))
		}
	}
	if a.json {
		report.NewLines(a.out).Done(name(c), a.exit, id, changed, went)
		return nil
	}
	if n := len(k.Steps); n > 0 && k.Steps[n-1].Ended.IsZero() { // Nobody knows how it ended.
		fmt.Fprintln(a.out, a.text().Step(k.Steps[n-1], false, time.Now()))
	}
	a.text().Ended(k)
	if went != nil && a.exit == exitSome && name(c) == "abort" {
		fmt.Fprintln(a.out, "  "+words.Why(went))
	}
	if k.Result == task.OK && len(k.Images) == 1 {
		if r, err := records.Image(k.Images[0]); err == nil {
			a.text().Made(r)
		}
	}
	return nil
}

// using is what still works in the folders of a task that has ended: nobody was there to
// end the programs of a process that was killed.
func using(records *store.Store, k *store.Task) []string {
	var left []string
	for _, name := range k.Images {
		if r, err := records.Image(name); err == nil && r.Task == k.ID {
			left = append(left, run.Using(r.Folder)...)
		}
	}
	return left
}

// screenLine is the last line of a terminal, which is written again and again.
type screenLine struct {
	said  string // The last line of what programs wrote.
	part  string
	drawn bool
}

func (s *screenLine) Write(p []byte) (int, error) {
	lines := strings.Split(s.part+string(p), "\n")
	s.part = lines[len(lines)-1]
	if len(s.part) > 4096 {
		s.part = ""
	}
	for _, l := range lines[:len(lines)-1] {
		if l = strings.TrimSpace(ansi.Strip(l)); l != "" {
			s.said = strings.Map(func(r rune) rune {
				if r < ' ' || r == 0x7f {
					return ' '
				}
				return r
			}, l[strings.LastIndexByte(l, '\r')+1:])
		}
	}
	return len(p), nil
}

func (s *screenLine) draw(w io.Writer, line string) {
	fmt.Fprint(w, "\r\x1b[K"+line)
	s.drawn = true
}

func (s *screenLine) clear(w io.Writer) {
	if s.drawn {
		fmt.Fprint(w, "\r\x1b[K")
	}
	s.drawn, s.said = false, ""
}

func (a *app) tasks() *cobra.Command {
	var all bool
	c := &cobra.Command{
		Use: "tasks", Args: cobra.NoArgs,
		Short: "What is being done, and what was done last",
		RunE: func(c *cobra.Command, _ []string) error {
			_, records, err := a.here(c.Context(), true)
			if err != nil {
				return err
			}
			found, err := records.Tasks()
			if err != nil {
				return err
			}
			if len(found) > 20 && !all {
				found = found[:20]
			}
			if a.json {
				l := report.NewLines(a.out)
				for _, k := range found {
					l.Task(k)
				}
				l.Result(name(c), a.exit, nil, nil)
				return nil
			}
			a.text().Tasks(found, time.Now())
			return nil
		},
	}
	c.Flags().BoolVar(&all, "all", false, "every one, not only the last 20")
	return c
}

func (a *app) attach() *cobra.Command {
	var output bool
	c := &cobra.Command{
		Use: "attach TASK", Args: cobra.ExactArgs(1),
		Short: "Follow a task, or see how one went",
		RunE: func(c *cobra.Command, args []string) error {
			_, records, err := a.here(c.Context(), true)
			if err != nil {
				return err
			}
			return a.follow(c, records, args[0], output)
		},
	}
	c.Flags().BoolVar(&output, "output", false, "with everything that its programs wrote")
	return c
}

func (a *app) abort() *cobra.Command {
	return &cobra.Command{
		Use: "abort TASK", Args: cobra.ExactArgs(1),
		Short: "Stop a task",
		RunE: func(c *cobra.Command, args []string) error {
			_, records, err := a.here(c.Context(), false)
			if err != nil {
				return err
			}
			id, by := args[0], a.by()
			k, err := records.Task(id)
			switch {
			case errors.Is(err, fs.ErrNotExist):
				return reason.New(reason.NoTask, id)
			case err != nil:
				return err
			case !k.Alive():
				return reason.New(reason.NotAtWork, id)
			}
			if err := records.Note(store.Entry{At: time.Now().UTC(), By: by, Host: a.host, Command: a.args, Task: id, Images: k.Images}); err != nil {
				return err
			}
			if !k.Running { // Its process is gone. What is left is to say that it is over.
				r, err := records.Take(id)
				if err != nil {
					return err
				}
				err = r.Add(task.Event{What: task.Ended, Result: task.Stopped, Code: reason.Aborted, About: by})
				r.Close()
				if err != nil {
					return err
				}
			} else if err := records.Ask(id, store.Request{What: work.Abort, By: by, At: time.Now().UTC()}); err != nil {
				return err
			}
			return a.follow(c, records, id, false)
		},
	}
}

func (a *app) history() *cobra.Command {
	return &cobra.Command{
		Use: "history [OSIMAGE]", Args: cobra.MaximumNArgs(1),
		Short: "The images that were made, by the osimage that they came from",
		RunE: func(c *cobra.Command, args []string) error {
			_, records, err := a.here(c.Context(), true)
			if err != nil {
				return err
			}
			all, err := records.Images()
			if err != nil {
				return err
			}
			some := report.Builds(all, first(args))
			if a.json {
				l := report.NewLines(a.out)
				for _, r := range some {
					l.Build(r)
				}
				l.Result(name(c), a.exit, nil, nil)
				return nil
			}
			a.text().History(some, time.Now())
			return nil
		},
	}
}

func (a *app) diff() *cobra.Command {
	return &cobra.Command{
		Use: "diff [OSIMAGE] OSIMAGE", Args: cobra.RangeArgs(1, 2),
		Short: "What is not the same in two images, or in one and the one before it",
		RunE: func(c *cobra.Command, args []string) error {
			s, records, err := a.here(c.Context(), true)
			if err != nil {
				return err
			}
			m := a.maker(s, records, nil)
			if len(args) == 1 {
				before, err := m.Before(args[0])
				if err != nil {
					return err
				}
				args = []string{before, args[0]}
			}
			var both [2]*image.Record
			for i, name := range args {
				if both[i], err = m.Describe(c.Context(), name); err != nil {
					return err
				}
			}
			d := image.Diff(both[0], both[1])
			if !d.None() { // As diff has it.
				a.exit = exitSome
			}
			if a.json {
				l := report.NewLines(a.out)
				l.Diff(args[0], args[1], d)
				l.Result(name(c), a.exit, nil, nil)
				return nil
			}
			a.text().Diff(args[0], args[1], d)
			return nil
		},
	}
}

func (a *app) imports() *cobra.Command {
	var dry bool
	c := &cobra.Command{
		Use: "import FILE", Args: cobra.ExactArgs(1),
		Short: "Keep what is known about images that were made by other means",
		Long: `Each line of FILE is a JSON object about one osimage:

  {"image":"NAME","recipe":"NAME","parent":"NAME","date":"2026-12-24","by":"me","note":"why","script":"what was run"}

Only "image" has to be there. The images themselves are not touched.
FILE can be - for the standard input.`,
		RunE: func(c *cobra.Command, args []string) error {
			s, records, err := a.here(c.Context(), dry)
			if err != nil {
				return err
			}
			var from io.Reader = os.Stdin
			if args[0] != "-" {
				f, err := os.Open(args[0])
				if err != nil {
					return err
				}
				defer func() { _ = f.Close() }()
				from = f
			}
			all, err := a.maker(s, records, nil).Import(c.Context(), from, !dry)
			changed := false
			for _, b := range all {
				changed = changed || b.New && !dry
				if b.Err != nil {
					a.exit = exitSome
				}
			}
			if changed {
				if err := records.Note(store.Entry{At: time.Now().UTC(), By: a.by(), Host: a.host, Command: a.args}); err != nil {
					return err
				}
			}
			if a.json {
				l := report.NewLines(a.out)
				l.Brought(all)
				if err == nil {
					l.Done(name(c), a.exit, "", changed, nil)
				}
				return err
			}
			a.text().Brought(all, dry)
			return err
		},
	}
	c.Flags().BoolVar(&dry, "dry-run", false, "show what would be done, and do nothing")
	return c
}

func (a *app) audit() *cobra.Command {
	return &cobra.Command{
		Use: "audit", Args: cobra.NoArgs,
		Short: "Who did what, and when",
		RunE: func(c *cobra.Command, _ []string) error {
			_, records, err := a.here(c.Context(), true)
			if err != nil {
				return err
			}
			all, err := records.Entries()
			if err != nil {
				return err
			}
			if a.json {
				l := report.NewLines(a.out)
				l.Audit(all)
				l.Result(name(c), a.exit, nil, nil)
				return nil
			}
			a.text().Audit(all)
			return nil
		},
	}
}

// work is what the process of a task runs. Nobody has to type it.
func (a *app) work() *cobra.Command {
	return &cobra.Command{
		Use: work.Command + " TASK", Args: cobra.ExactArgs(1), Hidden: true,
		RunE: func(c *cobra.Command, args []string) error {
			_, records, err := a.here(c.Context(), false)
			if err != nil {
				return err
			}
			text, err := records.File(args[0], settingsFile)
			if err != nil {
				return err
			}
			own := &settings.Settings{}
			if err := json.Unmarshal(text, own); err != nil {
				return err
			}
			s, err := site.Open(&config.Files{Settings: own}, os.Environ())
			if err != nil {
				return err
			}
			r, err := records.Take(args[0])
			if err != nil {
				return err
			}
			defer r.Close()
			return a.do(c.Context(), s, records, r, args[0])
		},
	}
}

// do works at a task that this process has taken.
func (a *app) do(ctx context.Context, s *site.Site, records *store.Store, r *store.Record, id string) error {
	k, err := records.Task(id)
	if err != nil {
		return err
	}
	m := a.maker(s, records, a.out)
	made, err := records.Image(k.Images[0])
	if err != nil {
		return err
	}
	steps := m.Steps(made)
	if made.Task != id { // Another task has made it, and this one only looks at it again.
		steps = m.Recheck(made)
	}
	err = errors.Join(work.Run(ctx, r, steps), m.Close())
	if k, bad := records.Task(id); bad == nil {
		err = errors.Join(err, records.Note(store.Entry{At: time.Now().UTC(), By: k.By, Host: a.host, Task: id, Images: k.Images, Result: k.Result}))
	}
	return err
}
