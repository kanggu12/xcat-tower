//go:build linux

package deploy

import (
	"context"
	"errors"
	"io"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"time"

	"github.com/kanggu12/xcat-tower/internal/core/cluster"
	"github.com/kanggu12/xcat-tower/internal/core/fact"
	"github.com/kanggu12/xcat-tower/internal/core/queue"
	"github.com/kanggu12/xcat-tower/internal/core/reason"
	"github.com/kanggu12/xcat-tower/internal/core/rollout"
	"github.com/kanggu12/xcat-tower/internal/core/settings"
	"github.com/kanggu12/xcat-tower/internal/core/state"
	"github.com/kanggu12/xcat-tower/internal/engine/diagnose"
	"github.com/kanggu12/xcat-tower/internal/engine/hook"
	"github.com/kanggu12/xcat-tower/internal/engine/ready"
	"github.com/kanggu12/xcat-tower/internal/engine/site"
	"github.com/kanggu12/xcat-tower/internal/machine/xcat"
)

// Site is the cluster of this machine's xCAT, for one task.
type Site struct {
	On *site.Site
	// Stays returns why an osimage must not be used: somebody deletes it, for one.
	Stays func(ctx context.Context, name string) error
	Files map[string]map[string]string // The files of the osimages that nodes get, as they were when the task began.
	// Script has the script of a step as it was then.
	Script func(step string) ([]byte, error)
	Output io.Writer // Gets what the programs say.
	// What hooks are told.
	Kind, By, Host, Image, Task string

	crew  *ready.Crew
	tftp  []string // The folders that nodes load from.
	once  sync.Once
	table map[string]string // xCAT's site table.
	bad   error
}

// For has it know the nodes of the task.
func (s *Site) For(p *rollout.Plan) {
	of := make(map[string][]string, len(p.Nodes))
	for i := range p.Nodes {
		n := &p.Nodes[i]
		if of[n.Name] = n.Servers; !slices.Contains(s.tftp, n.TFTP) {
			s.tftp = append(s.tftp, n.TFTP)
		}
	}
	s.On.XCAT.Of = func(node string) []string { return of[node] }
}

// own returns the folders with kernels that service nodes have for themselves, and whether
// they have osimages, too.
func (s *Site) own(table map[string]string) (tftp []string, install bool) {
	if !xcat.SharedTFTP(table) {
		tftp = s.tftp
	}
	return tftp, !xcat.SharedInstall(table)
}

// Serving asks service nodes what they have of some osimages.
func (s *Site) Serving(ctx context.Context, servers, images []string) (map[string]Serves, error) {
	table, err := s.site(ctx)
	if err != nil {
		return nil, err
	}
	known, err := s.images(ctx)
	if err != nil {
		return nil, err
	}
	var some []cluster.Image
	for _, name := range images {
		if i, ok := known[name]; ok { // Of one that is gone Places says so.
			some = append(some, i)
		}
	}
	tftp, _ := s.own(table)
	return serving(ctx, s.On, servers, some, tftp), nil
}

// Carry copies an osimage to a service node, when that is still the one that it was.
func (s *Site) Carry(ctx context.Context, server, image string) error {
	table, err := s.site(ctx)
	if err != nil {
		return err
	}
	known, err := s.images(ctx)
	if err == nil {
		err = s.check(ctx, known, image)
	}
	if err != nil {
		return err
	}
	c := xcat.Cargo{Image: known[image], Packed: s.On.Packed(known[image])}
	if c.TFTP, c.Install = s.own(table); c.Install {
		c.Scripts = filepath.Join(xcat.InstallDir(table), "postscripts")
	}
	return s.On.Carry(ctx, server, c)
}

func names(nodes []*rollout.Node) []string {
	all := make([]string, len(nodes))
	for i, n := range nodes {
		all[i] = n.Name
	}
	return all
}

// Keep has a file stay open in the commands that change nodes.
func (s *Site) Keep(f *os.File) {
	s.On.XCAT.Keep, s.On.XCAT.Also = f, s.Output
	if s.On.Slurm != nil {
		s.On.Slurm.Keep = f
	}
	s.steps().Keep = f
}

// Left reports whether xCAT still changes some nodes.
func (s *Site) Left(nodes []*rollout.Node) bool { return s.On.XCAT.Left(names(nodes)) }

// steps are those that take nodes through what the site has set for them.
func (s *Site) steps() *ready.Crew {
	if s.crew == nil {
		s.crew = &ready.Crew{Nodes: s.On.XCAT, Here: s.On.Run, Env: s.On.Env, SSH: s.On.SSHOptions, Steps: s.On.Files.Step, Script: s.Script, Log: s.Output}
	}
	return s.crew
}

// Queue asks the scheduler about nodes that it should have.
func (s *Site) Queue(ctx context.Context, nodes []*rollout.Node) (map[string]fact.Of[queue.Node], error) {
	q, err := s.On.Queue(ctx)
	if err != nil {
		return nil, err
	}
	if q.Kind == "" {
		return nil, reason.New(reason.NoSlurm, "")
	}
	all := make(map[string]fact.Of[queue.Node], len(nodes))
	for _, n := range nodes {
		all[n.Name] = fact.Unknown[queue.Node](reason.New(reason.NotListed, ""))
		if is, ok := q.Nodes[q.Name(n.Name)]; ok {
			all[n.Name] = fact.Some(is)
		}
	}
	return all, nil
}

// Life asks nodes what they run, and xCAT what it has heard from them.
func (s *Site) Life(ctx context.Context, nodes []*rollout.Node) (map[string]Life, error) {
	own := names(nodes)
	var heard map[string]xcat.Heard
	var err error
	var wg sync.WaitGroup
	wg.Go(func() { heard, err = s.On.Heard(ctx, own...) })
	live := s.On.Running(ctx, own, nil)
	wg.Wait()
	if err != nil {
		return nil, err
	}
	all := make(map[string]Life, len(nodes))
	for _, n := range own {
		all[n] = Life{live[n], heard[n].Status, heard[n].StatusAt}
	}
	return all, unasked(live)
}

// unasked returns why xdsh has asked not one node, or nil. One that had to be stopped has: it
// waited for nodes that take the connection and then hang, and xCAT answers.
func unasked(live map[string]fact.Of[state.Running]) error {
	var bad error
	for _, l := range live {
		var why *reason.Reason
		var hung *xcat.Hung
		if !errors.As(l.Why(), &why) || why.Code != reason.AskFailed || errors.As(l.Why(), &hung) {
			return nil
		}
		bad = why
	}
	return bad
}

// Lost finds out why nodes have not come back: from their BMCs, the logs and the consoles.
func (s *Site) Lost(ctx context.Context, nodes []*rollout.Node, since time.Time) map[string]error {
	rules, _ := s.On.Files.Rules() // A mistake in them is told where they are asked for.
	d := diagnose.Doctor{On: s.On, Set: s.On.Files.Settings, Rules: rules, Now: s.On.Clock}
	var found map[string]error
	var wg sync.WaitGroup
	servers := map[string][]string{}
	for _, n := range nodes {
		servers[n.Name] = n.Servers
	}
	wg.Go(func() { found = d.Lost(ctx, names(nodes), func(n string) []string { return servers[n] }, since) })
	power := s.Power(ctx, nodes)
	wg.Wait()
	for n, on := range power {
		var why *reason.Reason
		switch {
		case fact.Is(on, false): // Whatever it did before, nothing comes from it now.
			found[n] = reason.New(reason.StaysOff, "")
		case errors.As(on.Why(), &why) && why.Code == reason.ServerSilent && found[n] == nil:
			found[n] = why
		}
	}
	return found
}

// site is xCAT's site table, which is read once.
func (s *Site) site(ctx context.Context) (map[string]string, error) {
	s.once.Do(func() { s.table, s.bad = s.On.Site(ctx) })
	return s.table, s.bad
}

// images are the osimages as they are defined now, each with the folder that it has.
func (s *Site) images(ctx context.Context) (map[string]cluster.Image, error) {
	table, err := s.site(ctx)
	if err != nil {
		return nil, err
	}
	found, err := s.On.Images(ctx)
	if err != nil {
		return nil, err
	}
	all := make(map[string]cluster.Image, len(found))
	for _, i := range found {
		i.RootImgDir = xcat.ImageDir(i, table)
		all[i.Name] = i
	}
	return all, nil
}

// check returns why an osimage must not be assigned.
func (s *Site) check(ctx context.Context, images map[string]cluster.Image, name string) error {
	i, ok := images[name]
	if !ok {
		return reason.New(reason.Undefined, name)
	}
	if !i.Diskless() && !i.Statelite() { // One that installs would write over the disks.
		return reason.New(reason.NotDiskless, i.Provmethod)
	}
	if err := s.Stays(ctx, name); err != nil {
		return err
	}
	if was := s.Files[name]; was != nil {
		now, err := s.On.Stamps(i)
		if err != nil {
			return err
		}
		if !maps.Equal(was, now) {
			return reason.New(reason.Changed, name)
		}
	}
	return nil
}

// Places finds out what nodes get at their next boot.
func (s *Site) Places(ctx context.Context, nodes []*rollout.Node) (*Places, error) {
	heard, err := s.On.Heard(ctx, names(nodes)...)
	if err != nil {
		return nil, err
	}
	images, err := s.images(ctx)
	if err != nil {
		return nil, err
	}
	p := &Places{Nodes: map[string]rollout.Placed{}, Wrong: map[string]error{}, Fine: map[string]bool{}, Loading: map[string]bool{}}
	type copied struct{ tftp, image string }
	known := map[copied]fact.Of[bool]{}
	loads := func(tftp, image string) fact.Of[bool] {
		k := copied{tftp, image}
		if _, ok := known[k]; !ok {
			known[k] = fact.Some(false)
			if i, ok := images[image]; ok && (i.Diskless() || i.Statelite()) {
				known[k] = xcat.Loaded(s.On.Loads(tftp, i, s.On.Packed(i).At))
			}
		}
		return known[k]
	}
	far, err := s.far(ctx, nodes, heard, images)
	if err != nil {
		return nil, err
	}
	for _, n := range nodes {
		h, ok := heard[n.Name]
		if !ok {
			gone := reason.New(reason.NoNode, "")
			p.Nodes[n.Name] = rollout.Placed{Assigned: fact.Unknown[string](gone), Boots: fact.Unknown[string](gone), Loads: fact.Unknown[bool](gone)}
			continue
		}
		var at rollout.Placed
		if far != nil && len(n.Servers) > 0 {
			at = placedFar(n, h, far)
		} else {
			boot := s.On.BootFile(n.TFTP, cluster.Node{Name: n.Name, Netboot: h.Netboot})
			at = rollout.Placed{Assigned: fact.Some(h.Assigned), Boots: boot.Image, Loads: fact.Some(false)}
			if image, ok := boot.Image.Get(); ok {
				at.Loads = loads(n.TFTP, image)
			}
			if n.To != "" {
				at.Has = loads(n.TFTP, n.To)
			}
		}
		if n.To != "" {
			p.Loading[n.To] = p.Loading[n.To] || !fact.Is(at.Has, true)
		}
		p.Nodes[n.Name] = at
		for _, image := range []string{n.To, n.Had} {
			if image == "" || p.Fine[image] || p.Wrong[image] != nil {
				continue
			}
			if err := s.check(ctx, images, image); err != nil {
				p.Wrong[image] = err
			} else {
				p.Fine[image] = true
			}
		}
	}
	if !slices.Contains(slices.Collect(maps.Values(p.Loading)), true) {
		return p, nil
	}
	// The kernel of an image is to be written over. Whoever loads it just now would get half
	// of the one and half of the other.
	everyone, err := s.On.Heard(ctx)
	if err != nil {
		return nil, err
	}
	now := time.Now()
	for image, missing := range p.Loading {
		p.Loading[image] = missing && slices.ContainsFunc(slices.Collect(maps.Values(everyone)), func(h xcat.Heard) bool {
			return h.Assigned == image && s.On.Loading(h, now)
		})
	}
	return p, nil
}

// far asks the service nodes of some nodes what these get at their next boot. It is nil when
// all boot files are on this machine.
func (s *Site) far(ctx context.Context, nodes []*rollout.Node, heard map[string]xcat.Heard, images map[string]cluster.Image) (map[string]xcat.Served, error) {
	table, err := s.site(ctx)
	if err != nil || xcat.SharedTFTP(table) {
		return nil, err
	}
	errands := map[string]*xcat.Errand{}
	with := map[string]map[xcat.LoadedBy]bool{}
	for _, n := range nodes {
		h, ok := heard[n.Name]
		if !ok {
			continue
		}
		for _, server := range n.Servers {
			e := errands[server]
			if e == nil {
				e = &xcat.Errand{Server: server, TFTP: map[string][]cluster.Node{}}
				errands[server], with[server] = e, map[xcat.LoadedBy]bool{}
			}
			e.TFTP[n.TFTP] = append(e.TFTP[n.TFTP], cluster.Node{Name: n.Name, Netboot: h.Netboot})
			by := xcat.LoadedBy{TFTP: n.TFTP, Image: h.Assigned}
			if i, ok := images[h.Assigned]; ok && !with[server][by] && (i.Diskless() || i.Statelite()) {
				with[server][by] = true
				e.Images = append(e.Images, xcat.Load{Image: i, Packed: s.On.Packed(i), TFTP: n.TFTP})
			}
		}
	}
	all := make(map[string]xcat.Served, len(errands))
	var mu sync.Mutex
	var wg sync.WaitGroup
	slots := make(chan struct{}, servings)
	for server, e := range errands {
		wg.Go(func() {
			slots <- struct{}{}
			got := s.On.Served(ctx, *e)
			<-slots
			mu.Lock()
			defer mu.Unlock()
			all[server] = got
		})
	}
	wg.Wait()
	return all, nil
}

// placedFar is what a node gets from its service nodes. Has is true whatever they have:
// their kernels are not for nodeset to copy, which would write over one that a node loads.
func placedFar(n *rollout.Node, h xcat.Heard, far map[string]xcat.Served) rollout.Placed {
	all := make([]xcat.Served, len(n.Servers))
	for i, server := range n.Servers {
		all[i] = far[server]
	}
	at := rollout.Placed{Assigned: fact.Some(h.Assigned), Has: fact.Some(true)}
	by := xcat.LoadedBy{TFTP: n.TFTP, Image: h.Assigned}
	boot, loads, why := xcat.Best(n.Name, h.Assigned, by, all, n.Servers)
	switch at.Boots = boot.Image; {
	case why != nil:
		at.Boots, at.Loads, at.Has = fact.Unknown[string](why), fact.Unknown[bool](why), fact.Unknown[bool](why)
	case !fact.Is(boot.Image, h.Assigned):
		at.Loads = fact.Some(false) // It is not what it is assigned, whatever it is.
	default:
		at.Loads = xcat.Loaded(loads)
	}
	return at
}

// Power asks the BMCs.
func (s *Site) Power(ctx context.Context, nodes []*rollout.Node) map[string]fact.Of[bool] {
	some, of := make([]cluster.Node, len(nodes)), map[string]string{}
	for i, n := range nodes {
		some[i], of[n.Name] = cluster.Node{Name: n.Name, Mgt: n.Mgt}, n.Profile
	}
	return s.On.PowerOf(ctx, some, of)
}

// renamed calls the scheduler with the names that it has for nodes, and returns what it
// says by those of xCAT.
func (s *Site) renamed(nodes []*rollout.Node, call func(names []string) map[string]error) map[string]error {
	of, all := map[string]string{}, make([]string, len(nodes))
	for i, n := range nodes {
		all[i] = s.On.QueueName(n.Name)
		of[all[i]] = n.Name
	}
	failed := map[string]error{}
	if len(all) > 0 {
		for n, err := range call(all) {
			failed[of[n]] = err
		}
	}
	return failed
}

// Out takes nodes out of the scheduler.
func (s *Site) Out(ctx context.Context, nodes []*rollout.Node, words string) map[string]error {
	return s.renamed(nodes, func(all []string) map[string]error { return s.On.Slurm.Out(ctx, all, words) })
}

// Back gives them back.
func (s *Site) Back(ctx context.Context, nodes []*rollout.Node) map[string]error {
	return s.renamed(nodes, func(all []string) map[string]error { return s.On.Slurm.Back(ctx, all) })
}

// Restore has them out again as they were.
func (s *Site) Restore(ctx context.Context, nodes []*rollout.Node, words string) map[string]error {
	return s.renamed(nodes, func(all []string) map[string]error { return s.On.Slurm.Restore(ctx, all, words) })
}

// Assign gives nodes an osimage, when that is still the one that it was.
func (s *Site) Assign(ctx context.Context, nodes []*rollout.Node, image string, fresh bool) map[string]error {
	images, err := s.images(ctx)
	if err == nil {
		err = s.check(ctx, images, image)
	}
	if err != nil {
		return each(nodes, err)
	}
	table, err := s.site(ctx)
	if err != nil {
		return each(nodes, err)
	}
	if i := images[image]; !fresh && !xcat.SharedTFTP(table) && (i.Diskless() || i.Statelite()) {
		packed := s.On.Packed(i).At
		for _, n := range nodes {
			if len(n.Servers) == 0 {
				continue
			}
			if err := s.On.Place(ctx, i, n.TFTP, packed); err != nil {
				return each(nodes, err)
			}
		}
	}
	return s.On.Assign(ctx, names(nodes), image, fresh)
}

// ways are the commands that a site has in place of xCAT's, for nodes of one profile.
func (s *Site) ways(profile string) settings.Power { return s.On.Files.Profile[profile].Power }

// down is how a node is told to go down by itself. It answers before that, and does it a
// moment later.
func down(line string) string {
	return "nohup sh -c " + xcat.Quote("sleep 3; "+line) + " >/dev/null 2>&1 &"
}

// tell runs a line on nodes after which they do not answer any more.
func (s *Site) tell(ctx context.Context, nodes []string, line string) map[string]error {
	failed := map[string]error{}
	for n, a := range s.On.Shell(ctx, nodes, down(line), time.Minute) {
		if is, ok := a.Get(); !ok {
			failed[n] = reason.New(reason.TooSlow, "ssh") // It may have been told.
		} else if is.Exit != 0 {
			failed[n] = reason.New(reason.Refused, is.Last())
		}
	}
	return failed
}

// Halt has nodes switch themselves off, or their BMCs do it.
func (s *Site) Halt(ctx context.Context, nodes []Start) map[string]error {
	var within, plain []string
	of := map[string][]string{} // By the profile whose command it is.
	for _, n := range nodes {
		switch {
		case n.Within:
			within = append(within, n.Name)
		case len(s.ways(n.Profile).Off) > 0:
			of[n.Profile] = append(of[n.Profile], n.Name)
		default:
			plain = append(plain, n.Name)
		}
	}
	failed := map[string]error{}
	var mu sync.Mutex
	var wg sync.WaitGroup
	do := func(some []string, how func() map[string]error) {
		if len(some) == 0 {
			return
		}
		wg.Go(func() {
			got := how()
			mu.Lock()
			defer mu.Unlock()
			maps.Copy(failed, got)
		})
	}
	do(within, func() map[string]error { return s.tell(ctx, within, "systemctl poweroff || shutdown -h now") })
	do(plain, func() map[string]error { return s.On.Turn(ctx, plain, false) })
	for profile, some := range of {
		do(some, func() map[string]error { return s.On.Order(ctx, some, s.ways(profile).Off) })
	}
	wg.Wait()
	return failed
}

// Startable reports whether a node can be started from here.
func Startable(p settings.Power, mgt string) bool {
	return len(p.Reboot) > 0 || len(p.On) > 0 || xcat.Starts(mgt)
}

// Start has nodes boot from the network, or from their disks.
func (s *Site) Start(ctx context.Context, nodes []Start) map[string]error {
	failed := map[string]error{}
	of := map[string][]Start{} // By their profile.
	within := map[string][]string{}
	for _, n := range nodes {
		if n.Within {
			within[n.Profile] = append(within[n.Profile], n.Name)
			continue
		}
		of[n.Profile] = append(of[n.Profile], n)
	}
	var mu sync.Mutex
	var wg sync.WaitGroup
	add := func(some map[string]error) {
		mu.Lock()
		defer mu.Unlock()
		maps.Copy(failed, some)
	}
	for profile, some := range within {
		wg.Go(func() { add(s.tell(ctx, some, s.On.Files.Profile[profile].WhenBMCSilent)) })
	}
	var plain []xcat.Target
	for profile, some := range of {
		if p := s.ways(profile); len(p.Reboot)+len(p.On)+len(p.Netboot) > 0 {
			wg.Go(func() { add(s.custom(ctx, some, p)) })
			continue
		}
		for _, n := range some {
			plain = append(plain, xcat.Target{Name: n.Name, Mgt: n.Mgt, UEFI: n.UEFI, Disk: n.Disk})
		}
	}
	if len(plain) > 0 {
		wg.Go(func() { add(s.On.XCAT.Start(ctx, plain)) })
	}
	wg.Wait()
	return failed
}

// custom starts nodes with the commands of the site. Where it has none, it is xCAT's.
func (s *Site) custom(ctx context.Context, nodes []Start, p settings.Power) map[string]error {
	failed := map[string]error{}
	boot := []string{s.On.Root + "/bin/rpower", "{nodes}", "boot"}
	order := func(command []string, which func(n Start) bool) {
		var some []string
		for _, n := range nodes {
			if failed[n.Name] == nil && which(n) {
				some = append(some, n.Name)
			}
		}
		if len(some) == 0 {
			return
		}
		if len(command) == 0 {
			command = boot
		}
		maps.Copy(failed, s.On.Order(ctx, some, command))
	}
	if len(p.Netboot) > 0 {
		order(p.Netboot, func(n Start) bool { return !n.Disk })
		for n, err := range failed { // They were not told to restart, for certain.
			failed[n] = reason.New(reason.Refused, err.Error())
		}
	} else {
		var some []xcat.Target
		for _, n := range nodes {
			if !n.Disk && xcat.Told(n.Mgt) {
				some = append(some, xcat.Target{Name: n.Name, Mgt: n.Mgt, UEFI: n.UEFI})
			}
		}
		maps.Copy(failed, s.On.XCAT.FromNet(ctx, some))
	}
	order(p.Reboot, func(n Start) bool { return fact.Is(n.On, true) })
	order(p.On, func(n Start) bool { return !fact.Is(n.On, true) })
	return failed
}

// Leave makes nodes ready to go down.
func (s *Site) Leave(ctx context.Context, nodes []*rollout.Node, came func([]string, error)) {
	s.walk(ctx, nodes, func(p settings.Profile) []string { return p.Leave }, came)
}

// Prepare makes nodes ready to work.
func (s *Site) Prepare(ctx context.Context, nodes []*rollout.Node, came func([]string, error)) {
	s.walk(ctx, nodes, func(p settings.Profile) []string { return p.Steps }, came)
}

func (s *Site) walk(ctx context.Context, nodes []*rollout.Node, steps func(settings.Profile) []string, came func([]string, error)) {
	of := map[string][]string{}
	for _, n := range nodes {
		of[n.Profile] = append(of[n.Profile], n.Name)
	}
	crew := s.steps()
	var wg sync.WaitGroup
	for profile, some := range of {
		wg.Go(func() { crew.Do(ctx, some, steps(s.On.Files.Profile[profile]), came) })
	}
	wg.Wait()
}

// Hook runs the hooks for a time. An error is one that has to be known: where a hook
// decides, that it has not passed.
func (s *Site) Hook(ctx context.Context, c Call) error {
	var last error
	call := hook.Call{ID: c.ID, On: c.On, Host: s.Host, Task: s.Task, Kind: s.Kind, By: s.By, Image: s.Image, Nodes: c.Nodes, Result: c.Result, Code: c.Why.Code, About: c.Why.About}
	err := hook.Run(ctx, s.On.Run, s.On.Env, hook.Set(s.On.Files.Hook, c.On, s.Kind), call, s.Output, func(text string) error {
		last = reason.New(reason.Refusal, text)
		return nil
	})
	if err == nil && c.On != rollout.Before && c.On != rollout.CanaryDone {
		return last // It decides nothing, and is only written down.
	}
	return err
}

// Hooks are the times that a site has hooks for.
func Hooks(all []settings.Hook, kind string) map[string]bool {
	at := map[string]bool{}
	for _, on := range []string{rollout.Before, rollout.CanaryDone, rollout.NodeFailed, rollout.Done, rollout.Stopped} {
		at[on] = len(hook.Set(all, on, kind)) > 0
	}
	return at
}

var _ Cluster = (*Site)(nil)
