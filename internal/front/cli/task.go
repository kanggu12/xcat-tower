//go:build linux

package cli

import (
	"bufio"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"time"

	"github.com/charmbracelet/x/ansi"
	"github.com/spf13/cobra"
	"golang.org/x/sys/unix"

	"github.com/kanggu12/xcat-tower/internal/core/image"
	"github.com/kanggu12/xcat-tower/internal/core/reason"
	"github.com/kanggu12/xcat-tower/internal/core/rollout"
	"github.com/kanggu12/xcat-tower/internal/core/settings"
	"github.com/kanggu12/xcat-tower/internal/core/task"
	"github.com/kanggu12/xcat-tower/internal/engine/build"
	"github.com/kanggu12/xcat-tower/internal/engine/demo"
	"github.com/kanggu12/xcat-tower/internal/engine/site"
	"github.com/kanggu12/xcat-tower/internal/engine/work"
	"github.com/kanggu12/xcat-tower/internal/front/report"
	"github.com/kanggu12/xcat-tower/internal/front/tui"
	"github.com/kanggu12/xcat-tower/internal/front/words"
	"github.com/kanggu12/xcat-tower/internal/machine/config"
	"github.com/kanggu12/xcat-tower/internal/machine/inside"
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

// here opens this machine's xCAT and the records. The demo has nothing that could be done.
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

// records are what was written down, for a command that only shows it. The demo has some, too.
func (a *app) records(ctx context.Context) (tui.Records, error) {
	if a.demo {
		return a.toys()
	}
	_, records, err := a.here(ctx, true)
	if err != nil {
		return nil, err // Not records: a nil pointer in an interface is not nil.
	}
	return records, nil
}

// toys are the records of the demo.
func (a *app) toys() (*demo.Records, error) {
	if _, err := a.source(); err != nil {
		return nil, err
	}
	return a.toy.Records(time.Now), nil
}

// sketch shows what would be done to make an image of the demo.
func (a *app) sketch(c *cobra.Command, make func(*demo.Records) (*build.Plan, error), order *build.Order, runs string) error {
	r, err := a.toys()
	if err != nil {
		return err
	}
	p, err := make(r)
	if err != nil {
		return err
	}
	set := settings.Default()
	set.Fill()
	a.outline(c, p, set, order, runs)
	return nil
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

// order is the file of a task with what its process has to do, and script the one with
// what is run in an image.
const (
	orderFile  = "order.json"
	scriptFile = "script"
)

// request is somebody's wish for an image.
type request struct {
	c       *cobra.Command
	s       *site.Site
	records *store.Store
	m       *build.Maker
	plan    task.Plan
	order   build.Order
	script  []byte        // nil: there is none.
	runs    string        // What it is called.
	nodes   *rollout.Plan // What is done to nodes, or nil.
	detach  bool
}

// request opens what every command needs that makes images.
func (a *app) request(c *cobra.Command, kind, note string, read bool) (*request, error) {
	s, records, err := a.here(c.Context(), read)
	if err != nil {
		return nil, err
	}
	return &request{c: c, s: s, records: records, m: a.maker(s, records, nil),
		plan: task.Plan{Kind: kind, By: a.by(), Host: a.host, At: time.Now().UTC(), Program: version.String(), Note: note, Command: a.args}}, nil
}

// reserve makes a name sure for the image of a plan. Somebody else can have asked for the
// same one since, and then there is another plan.
func (q *request) reserve(plan func() (*build.Plan, error)) (*image.Record, error) {
	for {
		p, err := plan()
		if err != nil {
			return nil, err
		}
		r := &p.Image
		r.At, r.By, r.Note = q.plan.At, q.plan.By, q.plan.Note
		q.order.Steps = p.Steps
		if err := q.records.Reserve(r); !errors.Is(err, fs.ErrExist) {
			return r, err
		}
	}
}

// known returns the record of an image that was made here.
func (q *request) known(name string) (*image.Record, error) {
	r, err := q.records.Image(name)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, reason.New(reason.NotOurs, name)
	}
	if err != nil {
		return nil, err
	}
	if err := q.m.Stays(q.c.Context(), name); err != nil {
		return nil, err
	}
	return r, nil
}

func (a *app) build() *cobra.Command {
	var note, check string
	var detach, dry bool
	c := &cobra.Command{
		Use: "build OSIMAGE", Args: cobra.MaximumNArgs(1),
		Short: "Build a new image from an osimage, and keep the existing ones",
		RunE: func(c *cobra.Command, args []string) error {
			if (len(args) == 0) == (check == "") {
				a.began = false
				return errors.New(words.T("build.what"))
			}
			if a.demo && dry && check == "" {
				return a.sketch(c, func(r *demo.Records) (*build.Plan, error) { return r.Build(args[0]) }, &build.Order{}, "")
			}
			q, err := a.request(c, task.Build, note, dry)
			if err != nil {
				return err
			}
			q.detach = detach
			if check != "" {
				r, err := q.known(check)
				if err != nil {
					return err
				}
				if q.order.Steps, err = q.m.Again(c.Context(), r); err != nil {
					return err
				}
				return a.start(q, r)
			}
			plan := func() (*build.Plan, error) { return q.m.Plan(c.Context(), args[0]) }
			if dry {
				return a.plan(q, plan)
			}
			r, err := q.reserve(plan)
			if err != nil {
				return err
			}
			return a.start(q, r)
		},
	}
	c.Flags().StringVarP(&note, "note", "m", "", "a note that is kept with the image")
	c.Flags().StringVar(&check, "check", "", "run the build.done hooks on an `image` again")
	c.Flags().BoolVar(&detach, "detach", false, "return once the task has started")
	c.Flags().BoolVar(&dry, "dry-run", false, "show what would be done, and do nothing")
	return c
}

func (a *app) commit() *cobra.Command {
	var note, script, line, resume string
	var install, copies []string
	var initrd, detach, dry bool
	c := &cobra.Command{
		Use: "commit OSIMAGE", Args: cobra.MaximumNArgs(1),
		Short: "Make a modified copy of an image",
		Long: `The image is copied, and the changes are made in the copy. The image itself does not change.

Without --install, --copy, --script or -e, a shell opens in the copy. It sees the files of the
copy and none of this machine. The image's own package manager can install packages from the
repositories of the osimage. The running kernel is that of this machine, so no driver can be
loaded and no kernel parameter set.`,
		RunE: func(c *cobra.Command, args []string) error {
			hands := script == "" && line == "" && len(install)+len(copies) == 0
			usage := func(text string) error {
				a.began = false
				return errors.New(text)
			}
			switch {
			case (len(args) == 0) == (resume == ""):
				return usage(words.T("commit.what"))
			case script != "" && line != "":
				return usage(words.T("commit.both"))
			case hands && !dry && (a.json || detach || !a.asks):
				return usage(words.T("commit.terminal"))
			}
			files, err := copying(copies)
			if err != nil {
				return usage(err.Error())
			}
			var text []byte
			if script != "" {
				if text, err = os.ReadFile(script); err != nil {
					return usage(err.Error())
				}
			}
			if a.demo && dry && resume == "" {
				return a.sketch(c, func(r *demo.Records) (*build.Plan, error) { return r.Copy(args[0], !hands) },
					&build.Order{Install: install, Copy: files}, cmp.Or(line, script))
			}
			q, err := a.request(c, task.Commit, note, dry)
			if err != nil {
				return err
			}
			q.detach, q.order.Initrd, q.order.Install, q.order.Copy = detach, initrd, install, files
			q.script, q.runs = text, script
			if line != "" {
				q.script, q.runs = []byte(line+"\n"), line
			}
			var r *image.Record
			if resume != "" {
				if r, err = q.known(resume); err != nil {
					return err
				}
				switch {
				case !r.Whole.IsZero():
					return reason.New(reason.Finished, resume)
				case r.Copied.IsZero():
					return reason.New(reason.NotCopied, resume)
				}
				q.order.Steps = q.m.Change(true)
			} else {
				plan := func() (*build.Plan, error) { return q.m.PlanCopy(c.Context(), args[0], !hands) }
				if dry {
					return a.plan(q, plan)
				}
				if r, err = q.reserve(plan); err != nil {
					return err
				}
			}
			if !hands || resume == "" {
				if err := a.start(q, r); err != nil {
					return err
				}
				// Its process has written more about it since.
				if r, err = q.known(r.Name); err != nil {
					return err
				}
				if !hands || a.exit != exitDone {
					if a.exit == exitSome && r.Whole.IsZero() && !r.Copied.IsZero() && !a.json {
						fmt.Fprintln(a.out, words.T("commit.left", r.Name))
					}
					return nil
				}
			}
			return a.hands(q, r)
		},
	}
	c.Flags().StringVar(&script, "script", "", "run a script `file` in the copy")
	c.Flags().StringVarP(&line, "exec", "e", "", "run a shell `command` in the copy")
	c.Flags().StringSliceVar(&install, "install", nil, "install `packages` in the copy")
	c.Flags().StringArrayVar(&copies, "copy", nil, "put a file or folder into the copy, as `FROM:TO`. Missing folders above TO are created")
	c.Flags().StringVar(&resume, "continue", "", "continue an unfinished `image`")
	c.Flags().BoolVar(&initrd, "initrd", false, "rebuild the initrd even if the kernel does not change")
	c.Flags().StringVarP(&note, "note", "m", "", "a note that is kept with the image")
	c.Flags().BoolVar(&detach, "detach", false, "return once the task has started")
	c.Flags().BoolVar(&dry, "dry-run", false, "show what would be done, and do nothing")
	return c
}

// copying reads what is to be copied. What is not there is found out before anything is
// made.
func copying(all []string) ([]inside.Copy, error) {
	var out []inside.Copy
	for _, c := range all {
		i := strings.LastIndexByte(c, ':')
		if i <= 0 || !strings.HasPrefix(c[i+1:], "/") {
			return nil, errors.New(words.T("commit.copy", c))
		}
		from, err := filepath.Abs(c[:i])
		if err != nil {
			return nil, err
		}
		if _, err := os.Stat(from); err != nil {
			return nil, err
		}
		out = append(out, inside.Copy{From: from, To: c[i+1:]})
	}
	return out, nil
}

// hands has somebody change a copy by hand, and finishes it when they say so.
func (a *app) hands(q *request, r *image.Record) error {
	ctx := q.c.Context()
	lock, err := q.records.Alone(r.Name)
	if errors.Is(err, store.ErrHeld) {
		return reason.New(reason.Busy, r.Name)
	}
	if err != nil {
		return err
	}
	defer lock.Release()
	q.m.Out = a.out
	if err := q.m.Open(ctx, r.Name); err != nil {
		return err
	}
	defer func() { _ = q.m.Close() }()
	in := bufio.NewReader(os.Stdin)
	left := func() error {
		fmt.Fprintln(a.out, words.T("commit.left", r.Name))
		a.exit = exitGoing
		return nil
	}
	for {
		room, err := q.m.Room(ctx, r)
		if err != nil {
			return err
		}
		room.Shell = true
		fmt.Fprintln(a.out, words.T("commit.shell", r.Name))
		if err := a.enter(room, q.m.Environ(os.Environ())); err != nil {
			return err
		}
		fmt.Fprint(a.out, words.T("commit.pack"))
		said := make(chan string, 1)
		go func() {
			line, err := in.ReadString('\n')
			if err != nil { // Ctrl-D, or nobody is there any more.
				fmt.Fprintln(a.out)
				line = "no"
			}
			said <- strings.TrimSpace(line)
		}()
		var word string
		select {
		case word = <-said:
		case <-ctx.Done(): // Ctrl-C is a no.
			fmt.Fprintln(a.out)
			return left()
		}
		switch word {
		case "yes":
			if err := q.m.Close(); err != nil {
				return err
			}
			lock.Release()
			q.order.Steps = q.m.Change(false)
			q.plan.At = time.Now().UTC()
			return a.start(q, r)
		case "no":
			return left()
		}
	}
}

// enter opens a shell in an image, and comes back when it has ended.
func (a *app) enter(room *inside.Room, env []string) error {
	args, err := room.Args()
	if err != nil {
		return err
	}
	runtime.LockOSThread() // The system ends the shell with the thread that started it.
	defer runtime.UnlockOSThread()
	p := exec.Command(args[0], args[1:]...)
	p.Env, p.Stdin, p.Stdout, p.Stderr = env, os.Stdin, os.Stdout, os.Stderr
	p.SysProcAttr = run.Apart(true, true)
	err = p.Run()
	// The shell had the terminal for itself, and nobody else gives it back.
	signal.Ignore(syscall.SIGTTOU)
	defer signal.Reset(syscall.SIGTTOU)
	_ = unix.IoctlSetPointerInt(int(os.Stdin.Fd()), unix.TIOCSPGRP, unix.Getpgrp())
	var ended *exec.ExitError
	if errors.As(err, &ended) && ended.ExitCode() != 125 { // It is that of the last command there.
		return nil
	}
	return err
}

// plan shows what would be done.
func (a *app) plan(q *request, make func() (*build.Plan, error)) error {
	p, err := make()
	if err != nil {
		return err
	}
	a.outline(q.c, p, q.s.Files.Settings, &q.order, q.runs)
	return nil
}

// outline shows a plan with the commands that it comes to. runs is what is run in the image.
func (a *app) outline(c *cobra.Command, p *build.Plan, s *settings.Settings, order *build.Order, runs string) {
	var commands []string
	i := p.Image
	line := func(args ...string) {
		if len(args) > 0 {
			commands = append(commands, strings.ReplaceAll(strings.Join(args, " "), "{image}", i.Name))
		}
	}
	for _, step := range p.Steps {
		switch step {
		case build.Define:
			line("mkdir", i.Folder)
			line(append([]string{"mkdef"}, xcat.DefineArgs(i.Name, cmp.Or(i.From, i.Recipe), i.Folder)...)...)
		case build.CopyStep:
			line("cp", "-ax", words.T("plan.root", i.From), i.Folder)
		case build.Before:
			line(s.Build.Before...)
		case build.After:
			line(s.Build.After...)
		case build.Edit:
			for _, c := range order.Copy {
				line(words.T("plan.inside"), "cp", c.From, c.To)
			}
			if len(order.Install) > 0 {
				line(append([]string{words.T("plan.inside"), "install"}, order.Install...)...)
			}
			if runs != "" {
				line(words.T("plan.inside"), runs)
			}
		case build.Generate, build.Pack:
			line(step, i.Name)
		case build.Initrd:
			line("genimage", "--onlyinitrd", i.Name, words.T("plan.initrd"))
		case build.Hooks:
			for _, h := range s.Hook {
				if h.On == build.Hooks {
					line(h.Run...)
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
func (a *app) start(q *request, r *image.Record) error {
	// Its process asks again. But this one can still say no without a task.
	lock, err := q.records.Alone(r.Name)
	if errors.Is(err, store.ErrHeld) {
		return reason.New(reason.Busy, r.Name)
	}
	if err != nil {
		return err
	}
	lock.Release()
	files := map[string][]byte{}
	for name, v := range map[string]any{settingsFile: q.s.Files.Settings, orderFile: q.order} {
		text, err := json.Marshal(v)
		if err != nil {
			return err
		}
		files[name] = text
	}
	if q.script != nil {
		files[scriptFile] = q.script
	}
	q.plan.From, q.plan.Images = cmp.Or(r.From, r.Recipe), []string{r.Name}
	return a.launch(q, files)
}

// launch starts the process of a task, and follows it unless nobody waits for it.
func (a *app) launch(q *request, files map[string][]byte) error {
	p, err := work.Start(q.records, q.plan, files, q.nodes, os.Environ(), func(p task.Plan) error {
		return q.records.Note(store.Entry{At: p.At, By: p.By, Host: p.Host, Command: p.Command, Task: p.ID, Images: p.Images})
	})
	if err != nil {
		return err
	}
	// Records grow only here, so here is where old ones go. The task goes on without that.
	now := time.Now()
	if err := q.records.Trim(now.AddDate(0, 0, -q.s.Files.State.KeepDays), now); err != nil {
		fmt.Fprintln(a.err, "xcat-tower: "+words.T("task.trim", err))
	}
	if q.detach {
		return a.begun(q.c, p)
	}
	return a.follow(q.c, q.records, p.ID, false)
}

// begun says which task it is that goes on by itself.
func (a *app) begun(c *cobra.Command, p task.Plan) error {
	if a.json {
		report.NewLines(a.out).Done(name(c), a.exit, p.ID, true, nil)
	} else {
		a.text().Task(p)
	}
	return nil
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
	if p, err := records.Nodes(id); err != nil {
		return err
	} else if p != nil {
		return a.trail(c, records, first, p, output, 0)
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
		if first.Kind == task.Prune { // Its steps have the names of images.
			for _, i := range first.Images {
				t.Wide = max(t.Wide, len(i))
			}
		} else {
			t.Task(first.Plan)
		}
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
					live.draw(a.out, ansi.Truncate(t.Step(now, true, time.Now()), a.live-1, a.cut()))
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
	var why *reason.Reason
	if errors.As(went, &why) && why.Code == reason.Pruning { // Another one has begun since it was asked.
		a.exit = exitHeld
	}
	if k.Result == task.Stopped && name(c) == "abort" { // It was asked to end, and that is what it did.
		a.exit, went = exitDone, nil
		if left := using(records, k); len(left) > 0 {
			a.exit, went = exitSome, reason.New(reason.StillUsed, strings.Join(left, ", "))
		}
		if half := halves(records, k); len(half) > 0 {
			a.exit, went = exitSome, reason.New(reason.BeingDeleted, strings.Join(half, ", "))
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
	if k.Result == task.OK && k.Kind != task.Prune && len(k.Images) == 1 {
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

// halves are the images that a task was deleting when its process was killed. xCAT goes on
// with that by itself.
func halves(records *store.Store, k *store.Task) []string {
	var all []string
	for _, name := range k.Images {
		if d, err := records.Deletion(name); k.Kind == task.Prune && err == nil && d.Half() {
			all = append(all, name)
		}
	}
	return all
}

// cut is what stands for the end of a line that is too long.
func (a *app) cut() string {
	if a.ascii {
		return "~"
	}
	return "…"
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
		Short: "List running and past tasks",
		RunE: func(c *cobra.Command, _ []string) error {
			records, err := a.records(c.Context())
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
	c.Flags().BoolVar(&all, "all", false, "all of them, not only the last 20")
	return c
}

func (a *app) attach() *cobra.Command {
	var output bool
	c := &cobra.Command{
		Use: "attach TASK", Args: cobra.ExactArgs(1),
		Short: "Follow a task, or show how one went",
		RunE: func(c *cobra.Command, args []string) error {
			_, records, err := a.here(c.Context(), true)
			if err != nil {
				return err
			}
			return a.follow(c, records, args[0], output)
		},
	}
	c.Flags().BoolVar(&output, "output", false, "include everything that its programs wrote")
	return c
}

func (a *app) abort() *cobra.Command {
	var detach bool
	c := &cobra.Command{
		Use: "abort TASK", Args: cobra.ExactArgs(1),
		Short: "Abort a task",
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
			if p, err := records.Nodes(id); err != nil {
				return err
			} else if p != nil { // There can be nodes that have to go back.
				return a.tell(c, records, k, rollout.Abort, nil, detach)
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
			} else if _, err := records.Ask(id, store.Request{What: work.Abort, By: by, At: time.Now().UTC()}); err != nil {
				return err
			}
			if detach {
				return a.begun(c, k.Plan)
			}
			return a.follow(c, records, id, false)
		},
	}
	c.Flags().BoolVar(&detach, "detach", false, "return without waiting for the task to end")
	return c
}

func (a *app) history() *cobra.Command {
	return &cobra.Command{
		Use: "history [OSIMAGE]", Args: cobra.MaximumNArgs(1),
		Short: "List the images that were built, by the osimage they came from",
		RunE: func(c *cobra.Command, args []string) error {
			records, err := a.records(c.Context())
			if err != nil {
				return err
			}
			all, err := records.Images()
			if err != nil {
				return err
			}
			gone, err := records.Deletions()
			if err != nil {
				return err
			}
			some := report.Builds(all, first(args))
			if len(args) > 0 && len(some) == 0 {
				if one := all[args[0]]; one != nil { // The name of a build itself.
					some = []*image.Record{one}
				} else {
					a.exit = exitSome // It can be a typing error, and a script has to see that.
				}
			}
			if a.json {
				l := report.NewLines(a.out)
				for _, r := range some {
					l.Build(r, gone[r.Name])
				}
				l.Result(name(c), a.exit, nil, nil)
				return nil
			}
			if a.exit == exitSome {
				fmt.Fprintln(a.out, words.T("history.nobody", args[0]))
				return nil
			}
			a.text().History(some, gone, time.Now())
			return nil
		},
	}
}

func (a *app) diff() *cobra.Command {
	return &cobra.Command{
		Use: "diff [OSIMAGE] OSIMAGE", Args: cobra.RangeArgs(1, 2),
		Short: "Compare two images, or an image with the previous one",
		RunE: func(c *cobra.Command, args []string) error {
			m, err := a.teller(c.Context())
			if err != nil {
				return err
			}
			if len(args) == 1 {
				before, err := m.Before(c.Context(), args[0])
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

// teller is what knows how images were made.
type teller interface {
	Before(ctx context.Context, name string) (string, error)
	Describe(ctx context.Context, name string) (*image.Record, error)
}

func (a *app) teller(ctx context.Context) (teller, error) {
	if a.demo {
		return a.toys()
	}
	s, records, err := a.here(ctx, true)
	if err != nil {
		return nil, err
	}
	return a.maker(s, records, nil), nil
}

func (a *app) imports() *cobra.Command {
	var dry bool
	c := &cobra.Command{
		Use: "import FILE", Args: cobra.ExactArgs(1),
		Short: "Import what is known about images that were built by other means",
		Long: `Each line of FILE is a JSON object about one osimage:

  {"image":"NAME","recipe":"NAME","parent":"NAME","date":"2026-12-24","by":"me","note":"why","script":"what was run"}

Only "image" is required. The images themselves are not touched.
FILE can be - for standard input.`,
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
		Short: "Show who did what, and when",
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
		Use: work.Command + " TASK", Args: cobra.RangeArgs(1, 2), Hidden: true,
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
			take := records.Take
			if len(args) > 1 { // Whoever started this process had the lock, and has given it on.
				take = func(id string) (*store.Record, error) {
					return records.Receive(id, os.NewFile(run.Given, "the file that was given"))
				}
			}
			r, err := take(args[0])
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
	nodes, err := records.Nodes(id)
	if err != nil {
		return err
	}
	if nodes != nil {
		return a.noted(records, id, a.roller(ctx, s, records, r, k, nodes))
	}
	if k.Kind == task.Prune {
		return a.noted(records, id, a.spared(ctx, s, records, r, k))
	}
	var order build.Order
	text, err := records.File(id, orderFile)
	if err != nil {
		return err
	}
	if err := json.Unmarshal(text, &order); err != nil {
		return err
	}
	if at := records.Path(id, scriptFile); exists(at) {
		order.Script = at
	}
	m := a.maker(s, records, a.out)
	name := k.Images[0]
	var steps []work.Step
	lock, err := records.Alone(name)
	switch {
	case errors.Is(err, store.ErrHeld):
		steps = []work.Step{{Name: order.Steps[0], Do: func(context.Context, func(string) error) error { return reason.New(reason.Busy, name) }}}
	case err != nil:
		return err
	default:
		defer lock.Release()
		made, err := records.Image(name) // Nobody else writes it from here on.
		if err != nil {
			return err
		}
		if made.Whole.IsZero() { // It is this task that makes it.
			made.Task = id
			if err := records.SaveImage(made); err != nil {
				return err
			}
		}
		steps = m.Steps(made, order)
	}
	return a.noted(records, id, errors.Join(work.Run(ctx, r, steps), m.Close()))
}

// noted writes down how a task has ended.
func (a *app) noted(records *store.Store, id string, err error) error {
	k, bad := records.Task(id)
	if bad != nil {
		return err
	}
	how := cmp.Or(k.Result, k.Phase)
	if how == task.OK || how == task.Broke || how == task.Stopped || how == string(rollout.Paused) || how == string(rollout.Resting) {
		err = errors.Join(err, records.Note(store.Entry{At: time.Now().UTC(), By: k.By, Host: a.host, Task: id, Images: k.Images, Result: how}))
	}
	return err
}

func exists(path string) bool {
	_, err := os.Lstat(path)
	return err == nil
}
