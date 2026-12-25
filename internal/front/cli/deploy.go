//go:build linux

package cli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"slices"
	"strconv"
	"time"

	"github.com/charmbracelet/x/ansi"
	"github.com/spf13/cobra"

	"github.com/kanggu12/xcat-tower/internal/core/image"
	"github.com/kanggu12/xcat-tower/internal/core/nodes"
	"github.com/kanggu12/xcat-tower/internal/core/reason"
	"github.com/kanggu12/xcat-tower/internal/core/rollout"
	"github.com/kanggu12/xcat-tower/internal/core/settings"
	"github.com/kanggu12/xcat-tower/internal/core/task"
	"github.com/kanggu12/xcat-tower/internal/engine/deploy"
	"github.com/kanggu12/xcat-tower/internal/engine/look"
	"github.com/kanggu12/xcat-tower/internal/engine/site"
	"github.com/kanggu12/xcat-tower/internal/engine/work"
	"github.com/kanggu12/xcat-tower/internal/front/mark"
	"github.com/kanggu12/xcat-tower/internal/front/report"
	"github.com/kanggu12/xcat-tower/internal/front/words"
	"github.com/kanggu12/xcat-tower/internal/machine/store"
)

// The commands in this file do something to nodes.

const (
	// filesFile is the file of a task with what the files of its osimages were like when it
	// began, and stepFile, with the name of a step, one with the script of that.
	filesFile = "files.json"
	stepFile  = "step."
)

// rolling is what somebody says about a task that does something to nodes.
type rolling struct {
	want             deploy.Want
	note, after      string
	yes, dry, detach bool
	expect           int           // How many nodes are to be switched off, or -1.
	wait             time.Duration // How long to wait for other tasks that have the nodes.
	missed           bool          // Some nodes are left out that should not be.
	typed            func(flag string) bool
}

// flags are those that every one of these commands has.
func (o *rolling) flags(c *cobra.Command) *cobra.Command {
	o.want.Canary, o.want.Now, o.expect = -1, -1, -1
	f := c.Flags()
	o.typed = f.Changed
	f.BoolVarP(&o.yes, "yes", "y", false, "do not ask")
	f.BoolVar(&o.dry, "dry-run", false, "show what would be done, and do nothing")
	f.BoolVar(&o.detach, "detach", false, "return as soon as it has begun")
	f.StringVarP(&o.note, "note", "m", "", "a line about it that is kept with the task, and that Slurm shows as the reason")
	f.DurationVar(&o.wait, "lock-wait", 0, "how long to wait for other tasks that have some of the nodes")
	return c
}

// waves are the flags for how many nodes go at a time. up has those for nodes that work now.
func (o *rolling) waves(c *cobra.Command, up bool) {
	f := c.Flags()
	f.IntVar(&o.want.Fanout, "fanout", 0, "how many nodes are on their way at the same time")
	if up {
		f.IntVar(&o.want.Now, "now", -1, "end the jobs on this many nodes in place of waiting for them. It has to be how many have some")
	}
}

// first are the flags for those that go first.
func (o *rolling) first(c *cobra.Command) {
	f := c.Flags()
	f.IntVar(&o.want.Canary, "canary", -1, "how many nodes go first")
	f.StringSliceVar(&o.want.First, "canary-nodes", nil, "the nodes that go first, as a noderange")
	f.StringVar(&o.after, "after-canary", "", "go or stop, when the first ones are ready")
}

// unscheduled and unseen are the flags that take nodes which are left out otherwise.
func (o *rolling) unscheduled(c *cobra.Command) {
	c.Flags().BoolVar(&o.want.Unscheduled, "include-unscheduled", false, "also take nodes that Slurm does not have")
}

func (o *rolling) unseen(c *cobra.Command) {
	c.Flags().BoolVar(&o.want.Unseen, "include-unseen", false, "also take nodes that do not answer and have never been seen to run an image")
}

// check looks at what was typed.
func (a *app) check(o *rolling) error {
	bad := ""
	switch {
	case o.after != "" && o.after != "go" && o.after != "stop":
		bad = words.T("roll.after")
	case o.typed("fanout") && o.want.Fanout < 1:
		bad = words.T("roll.fanout")
	case o.typed("canary") && o.want.Canary < 0:
		bad = words.T("roll.canary")
	case o.typed("now") && o.want.Now < 0:
		bad = words.T("roll.now")
	case o.dry:
	case o.want.Kind == task.PowerOff && o.expect < 0 && (a.json || !a.asks || o.yes):
		bad = words.T("roll.expect")
	case !o.yes && o.expect < 0 && (a.json || !a.asks):
		bad = words.T("prune.terminal")
	}
	if bad != "" {
		a.began = false
		return errors.New(bad)
	}
	if o.after != "" {
		stop := o.after == "stop"
		o.want.StopThere = &stop
	}
	return nil
}

func (a *app) assign() *cobra.Command {
	o := &rolling{}
	c := o.flags(&cobra.Command{
		Use: "assign OSIMAGE NODERANGE", Args: cobra.ExactArgs(2),
		Short: "Give nodes an osimage for their next boot",
		Long: `The nodes keep working with what they run. Whoever restarts one of them, by whatever means,
starts the osimage on it.`,
		RunE: func(c *cobra.Command, args []string) error {
			o.want.Kind, o.want.Image = task.Assign, args[0]
			return a.roll(c, o, look.Options{Range: args[1]}, nil)
		},
	})
	o.unseen(c)
	return c
}

func (a *app) deploy() *cobra.Command {
	o := &rolling{}
	c := o.flags(&cobra.Command{
		Use: "deploy OSIMAGE NODERANGE", Args: cobra.ExactArgs(2),
		Short: "Give nodes an osimage and restart them into it, a few at a time",
		Long: `Each node is taken out of Slurm, and is given the osimage and restarted once its jobs have
ended. It goes back to Slurm when it runs the osimage and its steps have passed.

Some nodes go first, and the others follow when those are ready. It stops by itself when too
many nodes fail. Nodes that run the osimage already are left alone.`,
		RunE: func(c *cobra.Command, args []string) error {
			o.want.Kind, o.want.Image = task.Deploy, args[0]
			return a.roll(c, o, look.Options{Range: args[1]}, nil)
		},
	})
	o.waves(c, true)
	o.first(c)
	o.unscheduled(c)
	o.unseen(c)
	c.Flags().BoolVar(&o.want.Again, "again", false, "also restart nodes that run the osimage already")
	return c
}

func (a *app) power() *cobra.Command {
	group := &cobra.Command{Use: "power", Short: "Switch nodes on or off, or restart them"}
	for _, x := range []struct{ kind, use, short, long string }{
		{task.PowerOn, "on NODERANGE", "Switch nodes on and make them ready to work", ""},
		{task.PowerOff, "off NODERANGE", "Switch nodes off once their jobs have ended",
			`They stay out of Slurm until power on, or recover, has made them ready again.`},
		{task.Reboot, "reboot NODERANGE", "Restart nodes once their jobs have ended",
			`They start what they are assigned, and go back to Slurm when their steps have passed.`},
	} {
		o := &rolling{}
		c := o.flags(&cobra.Command{
			Use: x.use, Args: cobra.ExactArgs(1), Short: x.short, Long: x.long,
			RunE: func(c *cobra.Command, args []string) error {
				o.want.Kind = x.kind
				return a.roll(c, o, look.Options{Range: args[0]}, nil)
			},
		})
		o.waves(c, x.kind != task.PowerOn)
		o.unscheduled(c)
		if x.kind == task.PowerOff {
			c.Flags().IntVar(&o.expect, "expect", -1, "switch them off without asking, if there are this many")
		}
		group.AddCommand(c)
	}
	return group
}

func (a *app) ready() *cobra.Command {
	o := &rolling{}
	return o.flags(&cobra.Command{
		Use: "ready NODERANGE", Args: cobra.ExactArgs(1),
		Short: "Take nodes through the steps of their profiles",
		Long:  `What passes its check already is left alone. Slurm is not told anything.`,
		RunE: func(c *cobra.Command, args []string) error {
			o.want.Kind = task.Ready
			return a.roll(c, o, look.Options{Range: args[0]}, nil)
		},
	})
}

func (a *app) recover() *cobra.Command {
	o := &rolling{}
	return o.flags(&cobra.Command{
		Use: "recover [NODERANGE]", Args: cobra.MaximumNArgs(1),
		Short: "Make nodes ready that have restarted by themselves, and give them back to Slurm",
		Long: `It is about nodes that are up while Slurm has them down for a reason of its own, and those
that a task has left out. Those that somebody keeps out stay so.`,
		RunE: func(c *cobra.Command, args []string) error {
			o.want.Kind = task.Recover
			return a.roll(c, o, look.Options{Range: first(args)}, nil)
		},
	})
}

// roll shows what is to be done to nodes, asks, and has a process of its own do it. more may
// change what is wanted once it is known how the nodes are.
func (a *app) roll(c *cobra.Command, o *rolling, view look.Options, more func(q *request, v *look.View) error) error {
	if err := a.check(o); err != nil {
		return err
	}
	if a.demo && o.dry {
		return a.imagine(c, o, view)
	}
	q, err := a.request(c, o.want.Kind, o.note, o.dry)
	if err != nil {
		return err
	}
	return a.rollOn(q, o, view, more)
}

// rollOn is roll for a request that is there already.
func (a *app) rollOn(q *request, o *rolling, view look.Options, more func(q *request, v *look.View) error) error {
	ctx, c := q.c.Context(), q.c
	if len(o.want.First) > 0 {
		var all []string
		for _, r := range o.want.First {
			some, err := q.s.Range(ctx, r)
			if err != nil {
				return err
			}
			all = append(all, some...)
		}
		o.want.First = all
	}
	v, err := look.Look(ctx, q.s, view)
	if err != nil {
		return err
	}
	if len(v.Nodes) == 0 {
		a.began = false
		if view.Range == "" {
			return errors.New(words.T("nodes.none"))
		}
		return errors.New(words.T("nodes.norange", view.Range))
	}
	plan := func(v *look.View) (*deploy.Plan, error) {
		if more != nil {
			if err := more(q, v); err != nil {
				return nil, err
			}
		}
		return a.planner(q).Make(ctx, v, o.want)
	}
	p, err := plan(v)
	if err != nil {
		return err
	}
	if a.foretold(c, o, p, p.Commands(q.s.Files.Settings, q.s.QueueName)) {
		return nil
	}
	switch {
	case o.expect >= 0:
		if o.expect != len(p.Nodes) {
			return reason.New(reason.Count, strconv.Itoa(len(p.Nodes)))
		}
	case o.want.Kind == task.PowerOff: // Whoever types the number has read it.
		if a.ask(ctx, words.T("roll.count")) != strconv.Itoa(len(p.Nodes)) {
			fmt.Fprintln(a.out, words.T("roll.no"))
			return nil
		}
	case !o.yes:
		if a.ask(ctx, words.T("roll.ask")) != "yes" {
			fmt.Fprintln(a.out, words.T("roll.no"))
			return nil
		}
	}
	files := map[string][]byte{}
	if files[settingsFile], err = json.Marshal(q.s.Files.Settings); err != nil {
		return err
	}
	for name, step := range q.s.Files.Step {
		if step.Script != "" {
			if files[stepFile+name], err = os.ReadFile(step.Script); err != nil {
				return err
			}
		}
	}
	q.detach = o.detach
	for end := time.Now().Add(o.wait); ; {
		if files[filesFile], err = json.Marshal(p.Files); err != nil {
			return err
		}
		q.plan.Images, q.plan.Nodes, q.nodes = report.Images(p.Plan), len(p.Nodes), p.Plan
		q.plan.At = time.Now().UTC() // It can have taken a while to answer.
		var taken *store.Taken
		err := a.launch(q, files)
		if !errors.As(err, &taken) {
			if a.exit == exitDone && o.missed {
				a.exit = exitSome
			}
			return err
		}
		if err := a.free(ctx, q.records, p, taken, end); err != nil {
			return err
		}
		// The other task has changed these nodes: what they run, what they are assigned, and
		// which of them have jobs. So it is looked again, and only at those that were agreed to.
		names := make([]string, len(p.Nodes))
		for i := range p.Nodes {
			names[i] = p.Nodes[i].Name
		}
		was := p
		if v, err = look.Look(ctx, q.s, look.Options{Names: names}); err != nil {
			return err
		}
		if p, err = plan(v); err != nil {
			return err
		}
		if (len(p.Nodes) == 0 || !same(was, p)) && a.foretold(c, o, p, nil) {
			return nil
		}
	}
}

// free waits until no other task has nodes of a plan.
func (a *app) free(ctx context.Context, records *store.Store, p *deploy.Plan, taken *store.Taken, end time.Time) error {
	by := taken.By
	for len(by) > 0 {
		if !time.Now().Before(end) {
			return report.Holders(by)
		}
		select {
		case <-ctx.Done():
			return reason.New(reason.Stopped, "")
		case <-time.After(time.Second):
		}
		all, err := records.Holds("")
		if err != nil {
			return err
		}
		by = map[string]store.Hold{}
		for i := range p.Nodes {
			if h, ok := all[p.Nodes[i].Name]; ok {
				by[p.Nodes[i].Name] = h
			}
		}
	}
	return nil
}

// same reports whether two plans come to the same for whoever has read the first one.
func same(a, b *deploy.Plan) bool {
	return a.Busy() == b.Busy() && slices.EqualFunc(a.Nodes, b.Nodes, func(a, b rollout.Node) bool { return a.Name == b.Name && a.To == b.To && a.Ran == b.Ran })
}

// foretold shows a plan, and reports whether that was all: there is nothing to do, or it
// was only to be shown.
func (a *app) foretold(c *cobra.Command, o *rolling, p *deploy.Plan, commands []deploy.Command) bool {
	if a.json {
		report.NewLines(a.out).Rollout(p, commands)
	} else {
		a.text().Rollout(p)
	}
	worst, fine := p.Worst()
	o.missed = worst >= deploy.Missed
	if len(p.Nodes) > 0 && !o.dry {
		return false
	}
	var why error
	switch {
	case len(p.Nodes) > 0 || fine:
		if o.missed {
			a.exit = exitSome
		}
	case worst == deploy.Unread:
		a.exit, why = exitUnknown, p.Left[0].Why
	default:
		a.exit, why = exitRefused, p.Left[0].Why
	}
	switch {
	case a.json:
		report.NewLines(a.out).Done(name(c), a.exit, "", false, why)
	case len(p.Nodes) == 0:
		fmt.Fprintln(a.out, words.T("roll.none"))
	default:
		fmt.Fprintln(a.out)
		a.text().Commands(commands)
	}
	return true
}

// imagine shows what would be done to the nodes of the demo.
func (a *app) imagine(c *cobra.Command, o *rolling, view look.Options) error {
	if _, err := a.source(); err != nil {
		return err
	}
	v, err := look.Look(c.Context(), a.toy, view)
	if err != nil {
		return err
	}
	known, set := a.toy.Records(time.Now), settings.Default()
	set.Fill()
	p, err := (&deploy.Planner{Machine: a.toy, Settings: set, Host: a.host,
		Stays: func(context.Context, string) error { return nil }, Record: known.Image, Seen: known.Seen, Taken: known.Taken}).Make(c.Context(), v, o.want)
	if err != nil {
		return err
	}
	a.foretold(c, o, p, p.Commands(set, func(node string) string { return node }))
	return nil
}

// planner makes plans with the records and the settings of a site.
func (a *app) planner(q *request) *deploy.Planner {
	host, _ := os.Hostname()
	runs := map[string]*rollout.Run{}
	return &deploy.Planner{Machine: q.s, Settings: q.s.Files.Settings, Host: host, Stays: q.m.Stays,
		Record: func(name string) (*image.Record, error) {
			r, err := q.records.Image(name)
			if errors.Is(err, fs.ErrNotExist) {
				return nil, nil
			}
			return r, err
		},
		// A site that gives nodes back by itself has those out that are ready, too.
		Ready: func(id, node string) bool {
			r, known := runs[id]
			if !known {
				_, _, r, _ = rolled(q.records, id)
				runs[id] = r
			}
			return r != nil && r.Nodes[node] != nil && r.Nodes[node].State == rollout.Ready
		},
		Seen: func() (map[string]bool, error) {
			past, err := q.records.Past()
			seen := map[string]bool{}
			for n, p := range past {
				seen[n] = p.Seen
			}
			return seen, err
		},
		Taken: func() (map[string]string, error) {
			holds, err := q.records.Holds("")
			by := map[string]string{}
			for n, h := range holds {
				by[n] = h.Task.ID
			}
			return by, err
		},
	}
}

// rolled returns a task that does something to nodes, and how far it is.
func rolled(records *store.Store, id string) (*store.Task, *rollout.Plan, *rollout.Run, error) {
	k, err := records.Task(id)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil, nil, reason.New(reason.NoTask, id)
	}
	if err != nil {
		return nil, nil, nil, err
	}
	p, err := records.Nodes(id)
	if err != nil {
		return nil, nil, nil, err
	}
	if p == nil {
		return nil, nil, nil, reason.New(reason.OneGo, id)
	}
	events, err := records.Events(id)
	if err != nil {
		return nil, nil, nil, err
	}
	return k, p, rollout.Fold(p, events), nil
}

func (a *app) pause() *cobra.Command {
	var detach bool
	c := &cobra.Command{
		Use: "pause TASK", Args: cobra.ExactArgs(1),
		Short: "Have a task take no more nodes, and stop when those on their way are done",
		RunE: func(c *cobra.Command, args []string) error {
			_, records, err := a.here(c.Context(), false)
			if err != nil {
				return err
			}
			k, _, _, err := rolled(records, args[0])
			switch {
			case err != nil:
				return err
			case !k.Alive():
				return reason.New(reason.NotAtWork, args[0])
			case !k.Running && detach:
				return a.begun(c, k.Plan)
			case !k.Running: // It does nothing, and does not have to be started for that.
				return a.follow(c, records, k.ID, false)
			}
			return a.tell(c, records, k, rollout.Pause, nil, detach)
		},
	}
	c.Flags().BoolVar(&detach, "detach", false, "return as soon as it was asked")
	return c
}

func (a *app) resume() *cobra.Command {
	var skip, detach bool
	now := -1
	c := &cobra.Command{
		Use: "resume TASK", Args: cobra.ExactArgs(1),
		Short: "Have a task go on that was paused, has stopped or was cut off",
		Long: `Every node is looked at anew, and goes on from where it is. Failures are counted from
the beginning.`,
		RunE: func(c *cobra.Command, args []string) error {
			s, records, err := a.here(c.Context(), false)
			if err != nil {
				return err
			}
			k, p, r, err := rolled(records, args[0])
			switch {
			case err != nil:
				return err
			case !k.Alive():
				return reason.New(reason.NotAtWork, args[0])
			case r.Phase == rollout.Aborting:
				return reason.New(reason.GoesBack, args[0])
			case k.Running && r.Phase != rollout.Stopping && !skip:
				return reason.New(reason.AtWork, args[0])
			}
			var cut []string
			if now >= 0 {
				if cut, err = busy(c.Context(), s, p, r); err != nil {
					return err
				}
				if len(cut) != now {
					return reason.New(reason.Count, strconv.Itoa(len(cut)))
				}
			}
			what := rollout.Resume
			if skip {
				what = rollout.Skip
			}
			return a.tell(c, records, k, what, cut, detach)
		},
	}
	c.Flags().BoolVar(&detach, "detach", false, "return as soon as it goes on")
	c.Flags().BoolVar(&skip, "skip-canary", false, "have all the others follow, though the first ones are not ready")
	c.Flags().IntVar(&now, "now", -1, "end the jobs on this many nodes in place of waiting for them. It has to be how many have some")
	return c
}

// busy are the nodes of a task that have not gone down yet and have jobs.
func busy(ctx context.Context, s *site.Site, p *rollout.Plan, r *rollout.Run) ([]string, error) {
	q, err := s.Queue(ctx)
	if err != nil {
		return nil, err
	}
	var all []string
	for i := range p.Nodes {
		n := &p.Nodes[i]
		at := r.Nodes[n.Name].State
		if at != rollout.Waiting && at != rollout.Draining || n.Outside || n.Stay || n.ByHand && !p.Off || q.Name == nil {
			continue
		}
		if jobs, _ := q.Nodes[q.Name(n.Name)].Jobs.Get(); jobs > 0 {
			all = append(all, n.Name)
		}
	}
	return all, nil
}

// tell asks a task for something and follows it from there on. Where no process is at it,
// there is one from then on.
func (a *app) tell(c *cobra.Command, records *store.Store, k *store.Task, what string, some []string, detach bool) error {
	now := time.Now().UTC()
	p, err := records.Nodes(k.ID)
	if err != nil {
		return err
	}
	events, err := records.Events(k.ID)
	if err != nil {
		return err
	}
	from := 0
	if len(events) > 0 {
		from = events[len(events)-1].Seq
	}
	if err := records.Note(store.Entry{At: now, By: a.by(), Host: a.host, Command: a.args, Task: k.ID, Images: k.Images}); err != nil {
		return err
	}
	err = work.Ask(c.Context(), records, k.ID, store.Request{What: what, By: a.by(), At: now, Nodes: some}, os.Environ())
	if errors.Is(err, store.ErrEnded) {
		return reason.New(reason.NotAtWork, k.ID)
	}
	if err != nil {
		return err
	}
	if detach {
		return a.begun(c, k.Plan)
	}
	return a.trail(c, records, k, p, false, from)
}

func (a *app) retry() *cobra.Command {
	o := &rolling{}
	c := o.flags(&cobra.Command{
		Use: "retry TASK [NODERANGE]", Args: cobra.RangeArgs(1, 2),
		Short: "Do a task again for the nodes that have not come through it",
		RunE: func(c *cobra.Command, args []string) error {
			return a.anew(c, o, args, func(q *request, k *store.Task, p *rollout.Plan, r *rollout.Run) (map[string]bool, func(*look.View) map[string]deploy.Goal, error) {
				if k.Alive() {
					return nil, nil, reason.New(reason.NotEnded, k.ID)
				}
				o.want.Kind = k.Kind
				again := deploy.Again(p, r)
				some := map[string]bool{}
				for n := range again {
					some[n] = true
				}
				if !p.Assign {
					return some, nil, nil
				}
				return some, func(*look.View) map[string]deploy.Goal { return again }, nil
			})
		},
	})
	o.waves(c, true)
	o.first(c)
	c.Flags().IntVar(&o.expect, "expect", -1, "switch them off without asking, if there are this many")
	c.Flags().Lookup("expect").Hidden = true // Only for a power off.
	return c
}

func (a *app) rollback() *cobra.Command {
	o := &rolling{}
	c := o.flags(&cobra.Command{
		Use: "rollback TASK [NODERANGE]", Args: cobra.RangeArgs(1, 2),
		Short: "Give nodes back what they ran before a task",
		Long: `It is about the nodes that still are assigned what the task has given them. Those that
somebody has given something else since are left alone. A task that has not ended is
aborted first.`,
		RunE: func(c *cobra.Command, args []string) error {
			return a.anew(c, o, args, func(q *request, k *store.Task, p *rollout.Plan, r *rollout.Run) (map[string]bool, func(*look.View) map[string]deploy.Goal, error) {
				if !p.Assign {
					return nil, nil, reason.New(reason.GaveNone, k.ID)
				}
				o.want.Kind = task.Rollback
				some := map[string]bool{}
				for n, at := range r.Nodes {
					some[n] = at.State != rollout.Waiting && at.State != rollout.Skipped
				}
				return some, func(v *look.View) map[string]deploy.Goal { return deploy.Back(p, r, v, q.s.Packed) }, nil
			})
		},
	})
	o.waves(c, true)
	o.first(c)
	return c
}

// anew begins a task that follows another one. which says which nodes of that one it is
// about, and what they get.
func (a *app) anew(c *cobra.Command, o *rolling, args []string,
	which func(*request, *store.Task, *rollout.Plan, *rollout.Run) (map[string]bool, func(*look.View) map[string]deploy.Goal, error)) error {
	if err := a.check(o); err != nil {
		return err
	}
	q, err := a.request(c, "", o.note, o.dry)
	if err != nil {
		return err
	}
	id := args[0]
	k, p, r, err := rolled(q.records, id)
	if err != nil {
		return err
	}
	if k.Alive() && name(c) == "rollback" && p.Assign && !o.dry { // Or it is shown for how the nodes are now.
		if over, err := a.abandon(q, k, o); err != nil || !over {
			return err
		}
		if k, p, r, err = rolled(q.records, id); err != nil {
			return err
		}
	}
	some, goals, err := which(q, k, p, r)
	if err != nil {
		return err
	}
	if err := a.check(o); err != nil { // Now it is known what kind it is.
		return err
	}
	if len(args) > 1 {
		only, err := q.s.Range(c.Context(), args[1])
		if err != nil {
			return err
		}
		maps.DeleteFunc(some, func(n string, _ bool) bool { return !slices.Contains(only, n) })
	}
	maps.DeleteFunc(some, func(_ string, is bool) bool { return !is })
	if len(some) == 0 {
		if a.json {
			report.NewLines(a.out).Done(name(c), a.exit, "", false, nil)
			return nil
		}
		fmt.Fprintln(a.out, words.T("roll.none"))
		return nil
	}
	// They were taken once, and whoever did that has said so.
	o.want.Unscheduled, o.want.Unseen = true, true
	q.plan.Kind, q.plan.Of = o.want.Kind, k.ID
	return a.rollOn(q, o, look.Options{Names: slices.SortedFunc(maps.Keys(some), nodes.Compare)}, func(_ *request, v *look.View) error {
		if goals != nil {
			o.want.Goals = goals(v)
		}
		return nil
	})
}

// abandon has a task end that is about to be taken back. It reports whether it has.
func (a *app) abandon(q *request, k *store.Task, o *rolling) (bool, error) {
	if !o.yes && a.ask(q.c.Context(), words.T("roll.abort", k.ID)) != "yes" {
		fmt.Fprintln(a.out, words.T("roll.no"))
		return false, nil
	}
	a.more = true
	defer func() { a.more = false }()
	if err := a.tell(q.c, q.records, k, rollout.Abort, nil, false); err != nil {
		return false, err
	}
	now, err := q.records.Task(k.ID)
	if err != nil || now.Alive() { // Somebody has looked away.
		return false, err
	}
	a.exit = exitDone
	return true, nil
}

// trail follows a task with nodes until no process is at it any more. What has happened up
// to the event from is not told again.
func (a *app) trail(c *cobra.Command, records *store.Store, first *store.Task, p *rollout.Plan, output bool, from int) error {
	id, changed := first.ID, name(c) != "attach"
	r := report.NewRolling(a.text(), p)
	live := &screenLine{}
	var v work.View
	if a.json {
		l := report.NewLines(a.out)
		v.Event = func(e task.Event) {
			if r.Event(e); e.Seq > from {
				l.Event(id, e)
			}
		}
	} else {
		a.text().Task(first.Plan)
		v.Event = func(e task.Event) {
			lines := r.Event(e)
			if len(lines) == 0 || e.Seq <= from {
				return
			}
			live.clear(a.out)
			for _, line := range lines {
				fmt.Fprintln(a.out, line)
			}
		}
		switch {
		case output:
			v.Output = a.out
		case a.live > 0:
			v.Tick = func() { live.draw(a.out, ansi.Truncate(r.Line(mark.Going), a.live-1, a.cut())) }
		}
	}
	k, err := work.Follow(c.Context(), records, id, v)
	live.clear(a.out)
	if c.Context().Err() != nil { // Ctrl-C ends the looking, not the work.
		a.exit = exitGoing
		if a.json {
			report.NewLines(a.out).Rolled(name(c), a.exit, id, changed, r.Counts(), nil)
			return nil
		}
		fmt.Fprintln(a.out, words.T("task.goes-on", id))
		return nil
	}
	if err != nil {
		return err
	}
	a.exit = ended(name(c), k, r)
	switch {
	case a.json && a.more: // The last line is still to come.
		return nil
	case a.json:
		report.NewLines(a.out).Rolled(name(c), a.exit, id, changed, r.Counts(), k.Err)
		return nil
	}
	r.Rolled(k)
	return nil
}

// ended is the exit status for how a task with nodes stands when no process is at it.
func ended(command string, k *store.Task, r *report.Rolling) int {
	switch went := report.Went(k); {
	case went == mark.Done:
		return exitDone
	case went == mark.Paused && report.Code(k.Err) == reason.InTask:
		return exitHeld
	case (went == mark.Paused || went == mark.Held) && command == "pause", went == mark.Stopped && command == "abort":
		if r.Failed() > 0 {
			return exitSome
		}
		return exitDone // That is what it was asked for.
	case went == mark.Paused, went == mark.Held:
		return exitGoing
	case went == mark.Failed && report.Code(k.Err) == reason.Refusal: // A hook has not let it begin.
		return exitRefused
	}
	return exitSome
}

func (a *app) locks() *cobra.Command {
	return &cobra.Command{
		Use: "locks", Args: cobra.NoArgs,
		Short: "The nodes that tasks have for themselves",
		RunE: func(c *cobra.Command, _ []string) error {
			_, records, err := a.here(c.Context(), true)
			if err != nil {
				return err
			}
			all, err := records.Holds("")
			if err != nil {
				return err
			}
			if a.json {
				l := report.NewLines(a.out)
				l.Locks(all)
				l.Result(name(c), a.exit, nil, nil)
				return nil
			}
			a.text().Locks(all, time.Now())
			return nil
		},
	}
}

// roller works at a task that does something to nodes.
func (a *app) roller(ctx context.Context, s *site.Site, records *store.Store, r *store.Record, k *store.Task, p *rollout.Plan) error {
	was := map[string]map[string]string{}
	text, err := records.File(k.ID, filesFile)
	if err != nil {
		return err
	}
	if err := json.Unmarshal(text, &was); err != nil {
		return err
	}
	image := ""
	if len(k.Images) == 1 {
		image = k.Images[0]
	}
	why := k.Note
	if why == "" {
		why = k.Kind
	}
	on := &deploy.Site{On: s, Stays: a.maker(s, records, a.out).Stays, Files: was, Output: a.out, Kind: k.Kind, By: k.By, Host: k.Host, Image: image, Task: k.ID,
		Script: func(step string) ([]byte, error) { return records.File(k.ID, stepFile+step) }}
	on.For(p)
	e := &deploy.Engine{Plan: p, Record: r, Cluster: on, Others: r.Others, Hooks: deploy.Hooks(s.Files.Hook, k.Kind), Why: why, Now: time.Now,
		Say: func(text string) { fmt.Fprintln(a.out, text) }}
	return e.Run(ctx)
}
