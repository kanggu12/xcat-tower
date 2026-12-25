//go:build linux

package deploy

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"path"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/kanggu12/xcat-tower/internal/core/cluster"
	"github.com/kanggu12/xcat-tower/internal/core/fact"
	"github.com/kanggu12/xcat-tower/internal/core/image"
	"github.com/kanggu12/xcat-tower/internal/core/reason"
	"github.com/kanggu12/xcat-tower/internal/core/rollout"
	"github.com/kanggu12/xcat-tower/internal/core/settings"
	"github.com/kanggu12/xcat-tower/internal/core/state"
	"github.com/kanggu12/xcat-tower/internal/core/task"
	"github.com/kanggu12/xcat-tower/internal/engine/look"
	"github.com/kanggu12/xcat-tower/internal/machine/xcat"
)

// Want is what somebody asks for.
type Want struct {
	Kind  string          // One of the kinds of tasks.
	Image string          // The osimage, for assign and deploy.
	Goals map[string]Goal // What each node gets, where that is not the same for all of them.

	Again       bool // Also restart nodes that run their image already.
	Unscheduled bool // Take nodes that the scheduler does not have, too.
	Unseen      bool // And those that are silent and have never been seen to run an image.

	Fanout    int      // 0: as it is set.
	Canary    int      // -1: as it is set.
	First     []string // The nodes that go first.
	Later     bool     // It was planned before, and then waited for other tasks.
	StopThere *bool    // nil: as it is set.
	Now       int      // How many nodes have jobs that may be ended. -1: none.
}

// Goal is what one node gets by a task that follows another one.
type Goal struct {
	Image string
	Why   error // Why there is none.
	// What it had before the first of the tasks, where that is known.
	Had, Ran, RanID string
}

// Left is a node that was asked for and is left as it is.
type Left struct {
	Name string
	Why  error
}

// Plan is what is about to be done. Nothing has been changed yet.
type Plan struct {
	*rollout.Plan
	Kind  string
	Left  []Left
	Files map[string]map[string]string // The files of each osimage, as xcat.Stamps has them.
	Size  map[string]int64             // How much each node loads.
	Cargo []Cargo                      // What is copied to service nodes before.
	View  *look.View
}

// Cargo is an osimage that is copied to a service node.
type Cargo struct {
	Server, Image string
	Size          int64
	Nodes         []string // Those that wait for it.
}

// Machine is what a plan is made from besides what was looked at.
type Machine interface {
	Site(ctx context.Context) (map[string]string, error)
	Range(ctx context.Context, noderange string) ([]string, error)
	Members(ctx context.Context) (map[string]string, error)
	far
	Stamps(i cluster.Image) (map[string]string, error)
	Copies(tftp string, i cluster.Image, packed time.Time) error
}

// Planner makes plans.
type Planner struct {
	Machine  Machine
	Settings *settings.Settings
	Host     string // The name of this machine.
	// Stays returns why an osimage must not be used.
	Stays func(ctx context.Context, name string) error
	// Record returns what is written down about an image that was made here, or nil.
	Record func(name string) (*image.Record, error)
	// Seen are the nodes that some task has seen run an image.
	Seen func() (map[string]bool, error)
	// Taken are the nodes that a task has for itself, and which one that is.
	Taken func() (map[string]string, error)
	// Ready reports whether a task that has a node out got it ready. It may be nil.
	Ready func(task, node string) bool
}

// kind is what a kind of task does.
type kind struct {
	images, power, drain bool // It changes what nodes start, or whether they are on, and has them empty for that.
	make                 rollout.Plan
}

var kinds = map[string]kind{
	task.Assign:   {images: true, make: rollout.Plan{Assign: true}},
	task.Deploy:   {images: true, drain: true, make: rollout.Plan{Assign: true, Boot: true, Back: true}},
	task.Rollback: {images: true, drain: true, make: rollout.Plan{Assign: true, Boot: true, Back: true}},
	task.PowerOn:  {power: true, drain: true, make: rollout.Plan{Boot: true, Back: true}},
	task.Reboot:   {power: true, drain: true, make: rollout.Plan{Boot: true, Back: true}},
	task.PowerOff: {power: true, drain: true, make: rollout.Plan{Off: true}},
	task.Ready:    {},
	task.Recover:  {drain: true, make: rollout.Plan{Back: true}},
}

// Make decides what is to be done to the nodes of a view. An error is about all of them.
// One node that cannot take part is only left out.
func (p *Planner) Make(ctx context.Context, v *look.View, w Want) (*Plan, error) {
	k, ok := kinds[w.Kind]
	if !ok {
		return nil, fmt.Errorf("no kind of task: %s", w.Kind)
	}
	if k.drain && v.QueueErr != nil {
		return nil, v.QueueErr // Whether nodes have jobs is not known.
	}
	site, err := p.Machine.Site(ctx)
	if err != nil {
		return nil, err
	}
	of, err := p.Machine.Members(ctx)
	if err != nil {
		return nil, err
	}
	m := &making{p: p, v: v, w: w, k: k, of: of, site: site, tftp: xcat.TFTPDir(site), serves: map[string]map[string]Serves{}, keeps: map[string]string{}, ids: map[string]string{}, copied: map[[2]string]error{},
		plan: &Plan{Kind: w.Kind, View: v, Files: map[string]map[string]string{}, Size: map[string]int64{}}}
	set := p.Settings
	r := k.make
	r.Drain, r.Back = k.drain && v.Scheduler != "", r.Back && *set.Scheduler.Resume
	r.Fanout, r.DrainAhead = set.Rollout.Fanout, set.Scheduler.DrainFanout
	if w.Fanout > 0 {
		r.Fanout, r.DrainAhead = w.Fanout, 2*w.Fanout
	}
	r.ServerFanout = set.Rollout.ServerFanout
	r.PerCall, r.DrainWait, r.BootTimeout, r.PostTimeout = set.XCAT.NodesPerCall, set.Scheduler.DrainWait.Duration, set.Rollout.BootTimeout.Duration, set.Rollout.PostTimeout.Duration
	r.AnyPosts, r.Roots = set.Rollout.AnyPostscripts, map[string]string{}
	r.NoStatus = strings.HasPrefix(strings.ToLower(site["nodestatus"]), "n") || site["nodestatus"] == "0"
	m.plan.Plan = &r

	for _, x := range set.Protect {
		if !slices.Contains(x.Block, "image") && k.images || !slices.Contains(x.Block, "power") && k.power || !k.images && !k.power {
			continue
		}
		names, err := p.Machine.Range(ctx, x.Nodes)
		if err != nil {
			return nil, err
		}
		for _, n := range names {
			m.keeps[n] = x.Reason
		}
	}
	if m.seen, err = p.Seen(); err != nil {
		return nil, err
	}
	if m.taken, err = p.Taken(); err != nil {
		return nil, err
	}
	if w.Image != "" { // One that nobody can have is no matter of the nodes.
		if err := m.image(ctx, w.Image); err != nil {
			return nil, err
		}
	}
	for _, n := range v.Nodes {
		node, why := m.node(ctx, n)
		if why != nil {
			m.plan.Left = append(m.plan.Left, Left{n.Name, why})
			continue
		}
		r.Nodes = append(r.Nodes, *node)
		m.load(node)
	}
	return m.plan, m.order()
}

// making is a plan on its way.
type making struct {
	p      *Planner
	v      *look.View
	w      Want
	k      kind
	of     map[string]string // The profile of each node.
	keeps  map[string]string // Why the settings keep a node as it is.
	seen   map[string]bool
	taken  map[string]string
	site   map[string]string
	tftp   string
	serves map[string]map[string]Serves // What the service nodes have, by osimage and then by service node.
	ids    map[string]string            // The build of each osimage that was looked at.
	copied map[[2]string]error          // Why nodes that load from a folder cannot start an osimage.
	plan   *Plan
}

// image makes sure that nodes can be given an osimage, and keeps what its files are like.
func (m *making) image(ctx context.Context, name string) error {
	if _, ok := m.ids[name]; ok {
		return nil
	}
	i, ok := m.v.Images[name]
	if !ok {
		return reason.New(reason.Undefined, name)
	}
	if !i.Diskless() && !i.Statelite() {
		return reason.New(reason.NotLoaded, i.Provmethod)
	}
	if err := m.p.Stays(ctx, name); err != nil {
		return err
	}
	switch r, err := m.p.Record(name); {
	case err != nil:
		return err
	case r == nil: // Made by other means.
	case r.Rejected != "":
		return reason.New(reason.Rejected, r.Rejected)
	case !r.Fit():
		return reason.New(reason.Unfinished, name)
	}
	files, err := m.p.Machine.Stamps(i.Image)
	if err != nil {
		return err
	}
	id := ""
	if i.Packs() {
		is := m.p.Machine.Packed(i.Image)
		if id, ok = is.ID.Get(); !ok {
			return cmp.Or(is.ID.Why(), reason.New(reason.NotPacked, name))
		}
		m.plan.Size[name] = is.Size
	}
	m.ids[name], m.plan.Files[name] = id, files
	return nil
}

// copies returns why nodes that load their kernels from a folder could not start an osimage.
func (m *making) copies(tftp, name string) error {
	k := [2]string{tftp, name}
	if _, ok := m.copied[k]; !ok {
		i := m.v.Images[name].Image
		m.copied[k] = m.p.Machine.Copies(tftp, i, m.p.Machine.Packed(i).At)
	}
	return m.copied[k]
}

// behind are the service nodes of a node that can be asked.
func (m *making) behind(n look.Node) []string {
	return slices.DeleteFunc(slices.Clone(n.Servers), func(s string) bool { _, asked := m.v.Servers[s]; return !asked })
}

// silent returns that not one of the service nodes of a node answers, or nil.
func (m *making) silent(r *rollout.Node) error {
	if len(r.Servers) == 0 || slices.ContainsFunc(r.Servers, func(s string) bool { return m.v.Servers[s] == nil }) {
		return nil
	}
	return reason.New(reason.ServerSilent, strings.Join(r.Servers, ", "))
}

// served returns why the service nodes of a node cannot give it its osimage, even after
// that is copied to them.
func (m *making) served(ctx context.Context, r *rollout.Node) error {
	if len(r.Servers) == 0 {
		return nil
	}
	if m.serves[r.To] == nil {
		var all, tftp []string
		for s, why := range m.v.Servers {
			if why == nil {
				all = append(all, s)
			}
		}
		if !xcat.SharedTFTP(m.site) {
			for _, n := range m.v.Nodes {
				if dir := cmp.Or(n.TFTPDir, m.tftp); !slices.Contains(tftp, dir) {
					tftp = append(tftp, dir)
				}
			}
		}
		m.serves[r.To] = serving(ctx, m.p.Machine, all, []cluster.Image{m.v.Images[r.To].Image}, tftp)
	}
	for _, s := range r.Servers {
		is, answers := m.serves[r.To][s]
		if !answers || is.Why != nil || is.Has[r.To] == nil {
			continue
		}
		var why *reason.Reason
		switch {
		case !errors.As(is.Has[r.To], &why):
			return is.Has[r.To]
		case xcat.SharedInstall(m.site) && why.Code == reason.ServerLacks:
			return why // It has not the folder that it is said to have.
		}
		// What was made again after the image was packed is not copied.
		if why := m.copies("", r.To); why != nil {
			return why
		}
	}
	return nil
}

// load notes what is copied to the service nodes of a node.
func (m *making) load(r *rollout.Node) {
	if !m.plan.Assign || len(r.Servers) == 0 {
		return
	}
	m.plan.Copies = !xcat.SharedInstall(m.site) || !xcat.SharedTFTP(m.site)
	for _, s := range r.Servers {
		if is := m.serves[r.To][s]; is.Why != nil || is.Has[r.To] == nil {
			continue
		}
		at := slices.IndexFunc(m.plan.Cargo, func(c Cargo) bool { return c.Server == s && c.Image == r.To })
		if at < 0 {
			i := m.v.Images[r.To].Image
			c := xcat.Cargo{Image: i, Packed: m.p.Machine.Packed(i), Install: !xcat.SharedInstall(m.site)}
			if !xcat.SharedTFTP(m.site) {
				c.TFTP = []string{r.TFTP}
			}
			at = len(m.plan.Cargo)
			m.plan.Cargo = append(m.plan.Cargo, Cargo{Server: s, Image: r.To, Size: c.Size()})
		}
		m.plan.Cargo[at].Nodes = append(m.plan.Cargo[at].Nodes, r.Name)
	}
}

// node decides about one node. An error says why it is left as it is.
func (m *making) node(ctx context.Context, n look.Node) (*rollout.Node, error) {
	live, up := n.Running.Get()
	profile := m.p.Settings.Profile[m.of[n.Name]]
	r := &rollout.Node{Name: n.Name, TFTP: cmp.Or(n.TFTPDir, m.tftp), Servers: m.behind(n), Profile: m.of[n.Name], Mgt: n.Mgt, UEFI: live.UEFI,
		Leave: len(profile.Leave) > 0, LeaveMust: profile.LeaveMustPass, InNode: profile.WhenBMCSilent != "",
		Well: up, Had: n.Assigned, Ran: n.Runs, RanID: live.ID, Boot: live.BootID}
	if !n.StatusAt.IsZero() {
		r.StatusAt = n.StatusAt.Format(xcat.Stamp)
	}
	if why := m.keep(n); why != nil {
		return nil, why
	}
	if why := m.scheduled(n, r); why != nil {
		return nil, why
	}
	if m.k.images || m.k.power {
		if why := m.silent(r); why != nil {
			return nil, why
		}
	}
	var why error
	switch {
	case m.k.images:
		why = m.given(ctx, n, r, profile)
	case m.w.Kind == task.PowerOff:
		if !up && fact.Is(n.Power, false) {
			why = reason.New(reason.IsOff, "")
		}
	case m.k.power:
		why = m.started(n, r, profile)
	default:
		why = m.fit(n, r, profile)
	}
	return r, why
}

// keep returns why a node must not be touched, whatever is asked for.
func (m *making) keep(n look.Node) error {
	if n.Device() {
		return reason.New(reason.NoServer, "")
	}
	if !m.k.images && !m.k.power { // Nothing goes down, and nothing is taken away.
		return nil
	}
	if why, ok := m.keeps[n.Name]; ok {
		return reason.New(reason.Protected, why)
	}
	is := func(word string) bool {
		return slices.Contains(strings.FieldsFunc(n.NodeType, func(r rune) bool { return r == ',' || r == ' ' }), word)
	}
	short, _, _ := strings.Cut(n.Name, ".")
	host, _, _ := strings.Cut(m.p.Host, ".")
	if is("mn") || slices.Contains(n.Groups, "__mgmtnode") || short == host {
		return reason.New(reason.Manages, "")
	}
	if is("service") || slices.Contains(n.Groups, "service") || slices.Contains(n.Groups, "__Service") {
		return reason.New(reason.Serves, "")
	}
	return nil
}

// scheduled finds out what the scheduler has to do with a node.
func (m *making) scheduled(n look.Node, r *rollout.Node) error {
	if !m.k.drain || m.v.Scheduler == "" {
		r.Outside = true
		return nil
	}
	q, ok := n.Queue.Get()
	var why *reason.Reason
	switch {
	case ok:
		jobs, _ := q.Jobs.Get()
		r.Busy = jobs > 0
		if q.Drain() && q.Marked() == "" {
			r.Apart = cmp.Or(q.Words(), q.State)
		}
	case n.Queue.IsNone(), errors.As(n.Queue.Why(), &why) && why.Code == reason.NotListed:
		switch r.Outside = true; {
		case m.w.Kind == task.Recover && why != nil: // There is nothing to return it to, and no option for that.
			return why
		case m.w.Kind == task.Recover:
			return reason.New(reason.Outside, "")
		case !m.w.Unscheduled:
			return reason.New(reason.Unscheduled, "")
		}
	default:
		return n.Queue.Why()
	}
	return nil
}

// given decides about a node that is to get an osimage.
func (m *making) given(ctx context.Context, n look.Node, r *rollout.Node, profile settings.Profile) error {
	live, up := n.Running.Get()
	had, defined := m.v.Images[n.Assigned]
	switch {
	case up && live.Disk:
		return reason.New(reason.OnDisk, "")
	case defined && !had.Diskless() && !had.Statelite():
		return reason.New(reason.Installs, n.Assigned)
	case !up && !m.w.Unseen && !m.seen[n.Name]:
		return reason.New(reason.Unseen, "")
	}
	if !defined { // There is nothing that nodeset could give it back.
		r.Had = ""
	}
	r.To = m.w.Image
	if m.w.Goals != nil {
		goal, ok := m.w.Goals[n.Name]
		if !ok || goal.Why != nil {
			return cmp.Or(goal.Why, reason.New(reason.NoWayBack, n.Assigned))
		}
		r.To = goal.Image
		// What it runs now can come from the task before, which did not know what it ran then.
		if goal.Had != "" || goal.Ran != "" {
			r.Had, r.Ran, r.RanID = cmp.Or(goal.Had, r.Had), goal.Ran, goal.RanID
		}
	}
	if err := m.image(ctx, r.To); err != nil {
		return err
	}
	r.ToID = m.ids[r.To]
	m.root(r.To)
	if len(r.Servers) > 0 && !xcat.SharedTFTP(m.site) {
		if err := m.served(ctx, r); err != nil {
			return err
		}
	} else if err := cmp.Or(m.copies(r.TFTP, r.To), m.served(ctx, r)); err != nil {
		return err
	}
	if arch := m.v.Images[r.To].Arch; arch != "" && n.Arch != "" && arch != n.Arch {
		return reason.New(reason.NodeArch, n.Arch)
	}
	// Nobody could tell whether nodeset has worked: xCAT does not have that machine as a node.
	var on *reason.Reason
	if errors.As(n.Boot.Image.Why(), &on) && on.Code == reason.OnServiceN {
		return on
	}
	r.ByHand = profile.Boot == "by-hand" || !Startable(profile.Power, n.Mgt)
	set := n.Assigned == r.To && fact.Is(n.Starts, true)
	runs := up && (r.ToID != "" && live.ID == r.ToID || r.ToID == "" && n.Runs == r.To)
	if m.w.Kind == task.Assign || !m.k.make.Boot {
		switch {
		case set && runs:
			return reason.New(reason.Already, "")
		case set: // It runs something else, or nobody knows what.
			return reason.New(reason.HasIt, "")
		}
		return nil
	}
	q, _ := n.Queue.Get()
	switch {
	// Another task has given up on one that it has left out of the scheduler. What it runs
	// is right, and it still does not work.
	case m.w.Again, n.State == state.Settings, runs && set && q.Marked() != "" && (m.p.Ready == nil || !m.p.Ready(q.Marked(), n.Name)):
		r.Again = true // It has to restart although the build is the same.
	case runs && set:
		return reason.New(reason.Already, "")
	case runs:
		r.Stay = true
	}
	return nil
}

// started decides about a node that is to be started with what it has.
func (m *making) started(n look.Node, r *rollout.Node, profile settings.Profile) error {
	live, up := n.Running.Get()
	switch {
	case m.w.Kind == task.PowerOn && (up || fact.Is(n.Power, true)):
		return reason.New(reason.IsOn, "")
	case profile.Boot == "by-hand":
		return reason.New(reason.HandStart, "")
	case !Startable(profile.Power, n.Mgt):
		return reason.New(reason.NoStart, n.Mgt)
	}
	// What its boot file has is what it gets, whatever it is assigned.
	image, _ := n.Boot.Image.Get()
	i := m.v.Images[cmp.Or(image, n.Assigned)]
	loads := m.loads(cmp.Or(image, n.Assigned))
	// One that has never been seen to load its image may have it assigned and still start
	// from its disk. It is only switched on, as somebody would do it who stands before it.
	r.Disk = !loads || up && live.Disk || !up && !m.seen[n.Name]
	r.Again = true
	if !r.Disk {
		m.root(i.Name)
		if r.To = i.Name; i.Packs() {
			is := m.p.Machine.Packed(i.Image)
			r.ToID, _ = is.ID.Get()
			m.plan.Size[i.Name] = is.Size
		}
	}
	return nil
}

// root notes where nodes have an osimage from.
func (m *making) root(name string) {
	if folder := m.v.Images[name].RootImgDir; folder != "" {
		m.plan.Roots[name] = path.Clean(folder)
	}
}

// fit decides about a node that is only to be made ready to work.
func (m *making) fit(n look.Node, r *rollout.Node, profile settings.Profile) error {
	live, up := n.Running.Get()
	if !up {
		if fact.Is(n.Power, false) {
			return reason.New(reason.IsOff, "")
		}
		return cmp.Or(n.Running.Why(), reason.New(reason.Silent, ""))
	}
	r.To, r.ToID = n.Runs, live.ID
	if m.w.Kind == task.Ready || m.v.Scheduler == "" {
		if len(profile.Steps) == 0 {
			return reason.New(reason.NoSteps, "")
		}
		return nil
	}
	q, ok := n.Queue.Get()
	switch id, held := m.taken[n.Name]; {
	case held: // That one takes care of it, or waits for somebody.
		return reason.New(reason.InTask, id)
	case !ok:
		return cmp.Or(n.Queue.Why(), error(reason.New(reason.Outside, "")))
	case q.Marked() != "", q.Down() && !q.Drain() && !q.ByHand():
		return m.strange(n, live, q.Marked() != "")
	case q.Drain(), q.Down():
		return reason.New(reason.KeptOut, cmp.Or(q.Words(), q.State))
	}
	return reason.New(reason.Works, "")
}

// strange returns why jobs must not come to a node as it is, or nil. It can have come up with
// something else than it is assigned, and then it needs a restart and no steps.
func (m *making) strange(n look.Node, live state.Running, left bool) error {
	switch n.State {
	case state.Same, state.Settings, state.Unassigned:
		return nil
	case state.Disk:
		if m.loads(n.Assigned) {
			return reason.New(reason.OnDisk, "")
		}
		return nil // It is where it belongs.
	case state.Misplaced: // It may be only its next start that would give it something else.
		i := m.v.Images[n.Assigned]
		if live.ID != "" && fact.Is(i.Packed.ID, live.ID) || !i.Packs() && n.Runs == n.Assigned {
			return nil
		}
	case state.Reboot: // It was assigned another image since it started, as many that are at work.
		if !left {
			return nil
		}
	case state.Unknown: // The numbers of the builds cannot be compared, and the names say enough.
		if n.Runs == n.Assigned {
			return nil
		}
	}
	return cmp.Or(n.Why, error(reason.New(reason.Runs, n.Runs)))
}

// loads reports whether nodes start from an osimage without a disk.
func (m *making) loads(name string) bool {
	i, ok := m.v.Images[name]
	return ok && (i.Diskless() || i.Statelite())
}

// done reports whether a node was left out because it has what the others are to get.
func (m *making) done(name string) bool {
	return slices.ContainsFunc(m.plan.Left, func(l Left) bool {
		var why *reason.Reason
		return l.Name == name && errors.As(l.Why, &why) && (why.Code == reason.Already || why.Code == reason.HasIt)
	})
}

// order decides who goes first, and when it is too much that goes wrong.
func (m *making) order() error {
	r, set := m.plan.Plan, m.p.Settings.Rollout
	all := len(r.Nodes)
	if r.StopAfter = set.StopAfterFailures; r.StopAfter == 0 {
		r.StopAfter = min(5, max(1, all/10))
	}
	if m.w.Kind == task.Deploy {
		r.Canary, r.StopThere = set.Canary, set.AfterCanary == "stop"
	}
	if m.w.Canary >= 0 {
		r.Canary = m.w.Canary
	}
	first := 0
	for _, name := range m.w.First {
		i := slices.IndexFunc(r.Nodes, func(n rollout.Node) bool { return n.Name == name })
		switch {
		case i >= 0:
			r.Nodes[i].First = true
			first++
		case m.w.Later && m.done(name): // The task that it has waited for has seen to it.
		default:
			return reason.New(reason.NotFirst, name)
		}
	}
	if first > 0 && m.w.Canary < 0 { // All of them, or the others would follow the first one.
		r.Canary = first
	}
	if m.w.StopThere != nil {
		r.StopThere = *m.w.StopThere
	}
	// Nodes that somebody switches on are all assigned at once, unless it is asked for
	// that some go first: nobody knows when that will be.
	if m.w.Canary < 0 && len(m.w.First) == 0 && all > 0 && !slices.ContainsFunc(r.Nodes, func(n rollout.Node) bool { return !n.Stay && !n.ByHand }) {
		r.Canary = 0
	}
	if m.w.Now < 0 {
		return nil
	}
	busy := 0
	for i := range r.Nodes {
		if n := &r.Nodes[i]; n.Busy && !n.Stay && (!n.ByHand || r.Off) {
			n.Cut = true
			busy++
		}
	}
	if busy != m.w.Now {
		return reason.New(reason.Count, strconv.Itoa(busy))
	}
	return nil
}

// Busy counts the nodes that go down and have jobs now.
func (p *Plan) Busy() int {
	n := 0
	for i := range p.Nodes {
		if at := &p.Nodes[i]; at.Busy && !at.Stay && (!at.ByHand || p.Off) {
			n++
		}
	}
	return n
}
