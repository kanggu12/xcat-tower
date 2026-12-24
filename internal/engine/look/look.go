// Package look puts together what xCAT, the boot files, the images and the nodes
// themselves say, and decides what each node is doing.
package look

import (
	"cmp"
	"context"
	"errors"
	"maps"
	"path"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/kanggu12/xcat-tower/internal/core/cluster"
	"github.com/kanggu12/xcat-tower/internal/core/fact"
	"github.com/kanggu12/xcat-tower/internal/core/queue"
	"github.com/kanggu12/xcat-tower/internal/core/reason"
	"github.com/kanggu12/xcat-tower/internal/core/state"
	"github.com/kanggu12/xcat-tower/internal/machine/xcat"
)

// Source is what a view is read from: xCAT, or the demo.
type Source interface {
	Version(ctx context.Context) (string, error)
	Site(ctx context.Context) (map[string]string, error)
	Range(ctx context.Context, noderange string) ([]string, error)
	Nodes(ctx context.Context) ([]cluster.Node, error)
	Images(ctx context.Context) ([]cluster.Image, error)
	Running(ctx context.Context, names []string, heard func(map[string]fact.Of[state.Running])) map[string]fact.Of[state.Running]
	Power(ctx context.Context, nodes []cluster.Node) map[string]fact.Of[bool]
	Queue(ctx context.Context) (Queue, error)
	BootFile(tftp string, n cluster.Node) xcat.Boot
	Packed(i cluster.Image) xcat.Packed
	Loads(tftp string, i cluster.Image, packed time.Time) error // As xcat.Loads.
	Folder(dir string) string                                   // With every link followed, or "" when it leads nowhere.
	Served(ctx context.Context, e xcat.Errand) xcat.Served      // What a service node has for its nodes.
	Here(ctx context.Context, host string) bool                 // The name or address is this machine's.
}

// Queue is what the scheduler says.
type Queue struct {
	Kind  string                // "slurm", or "" where there is none.
	Sure  bool                  // There being none is what the settings say.
	Name  func(string) string   // What it calls a node.
	Nodes map[string]queue.Node // By the names it has for them.
}

// Node is a node with everything that was found out about it.
type Node struct {
	cluster.Node
	State   state.State
	Why     error // For a state that something went wrong to get, or nil.
	Running fact.Of[state.Running]
	Power   fact.Of[bool]
	Boot    xcat.Boot
	Loads   error               // As xcat.Loads, for the image that its boot file names. nil too where that was not asked.
	Servers []string            // The service nodes that it is started and reached by. None: this machine.
	Queue   fact.Of[queue.Node] // None: the scheduler does not have it.
	Runs    string              // The osimage that it runs, or "" where there is none, or it is not known.
	Placed  time.Time           // When it was given what it is assigned, or zero.
	Late    bool                // It has waited for its next boot for long.
	Starts  fact.Of[bool]       // Its next boot gives it what it is assigned.
	Blind   bool                // Its boot file is here and could not be read, so its next boot is not known.
}

// late is how long a node may wait for its next boot before somebody should look.
const late = 24 * time.Hour

// NeedsLook reports whether somebody should look at the node now.
func (n Node) NeedsLook() bool { return n.State.NeedsLook() || n.Late || n.Blind }

// Changed is how the kernel arguments of a node differ from those that its next
// boot gives it: what it lacks, and what it has too much.
func (v *View) Changed(n Node) (missing, extra []string) {
	r, _ := n.Running.Get()
	return state.MissingArgs(r.Args, v.Images[n.Assigned].KernelArgs), state.ExtraArgs(r.Args, n.Boot.Args)
}

// Unread returns the nodes whose boot file was not read.
func (v *View) Unread() []Node {
	var all []Node
	for _, n := range v.Nodes {
		if n.Assigned != "" && !n.Boot.Image.Known() && !errors.Is(n.Boot.Image.Why(), fact.ErrNotAsked) {
			all = append(all, n)
		}
	}
	return all
}

// BootErr is why the next boot of a node is not known, for the first such node, or
// nil when it is known for all of them.
func (v *View) BootErr() error {
	for _, n := range v.Nodes {
		if n.Assigned == "" {
			continue
		}
		if why := n.BootErr(); why != nil {
			return why
		}
	}
	return nil
}

// BootErr is why it is not known what the node starts next.
func (n Node) BootErr() error {
	if why := n.Boot.Image.Why(); why != nil {
		return why
	}
	return xcat.Loaded(n.Loads).Why()
}

// Image is an osimage and what is packed under its name.
type Image struct {
	cluster.Image
	Packed xcat.Packed
}

// View is the cluster at one time.
type View struct {
	At        time.Time
	Version   string
	Nodes     []Node           // In the order of xCAT.
	Images    map[string]Image // By name.
	Servers   map[string]error // Every service node that nodes of the view have, and why it says nothing.
	Scheduler string           // Its kind, or "" where there is none.
	QueueErr  error            // Why nothing is known from the scheduler.
}

// Options is how to look.
type Options struct {
	Range string // A noderange that narrows it, or "" for every node.
	// Names narrows it to these nodes, unless it is nil. Those that xCAT does not have are
	// not in the view.
	Names  []string
	Power  bool // Ask for the power of every node, not only of those that are silent.
	Packed bool // Open every image, not only those that nodes are assigned.
	// Heard is given what is known so far, each time that more nodes have answered.
	// It must be quick, and must not change the view.
	Heard func(*View)
}

// Look reads everything. An error means that there is nothing to show. What a
// single node or image did not tell is in the view as not known.
func Look(ctx context.Context, src Source, o Options) (*View, error) {
	r := &reading{src: src, images: map[string]Image{}, running: map[string]fact.Of[state.Running]{},
		own: map[string]bool{}, folders: map[string]string{}}
	if err := r.database(ctx, o); err != nil {
		return nil, err
	}
	// The scheduler answers while the nodes are asked. One that is gone takes long
	// to be given up, and must not hold back what the nodes say.
	type answer struct {
		queue Queue
		err   error
	}
	queued := make(chan answer, 1)
	go func() {
		q, err := src.Queue(ctx)
		queued <- answer{q, err}
	}()

	if o.Heard != nil {
		o.Heard(r.view())
	}
	// Service nodes come before the nodes that are reached by them. xCAT waits half a minute
	// for one that is gone, each time, and what it answers then is known already.
	r.boot(r.serve(ctx))
	names, cut := make([]string, 0, len(r.nodes)), map[string]fact.Of[state.Running]{}
	for i, n := range r.nodes {
		switch why := r.cut(i); {
		case why != nil:
			cut[n.Name] = fact.Unknown[state.Running](why)
		case xcat.Gone(r.servers[n.Name]): // It is one of them, and was asked just now.
			cut[n.Name] = fact.Unknown[state.Running](r.servers[n.Name])
		case !n.Device() || o.Power: // A switch would only use up the time that ssh waits.
			names = append(names, n.Name)
		}
	}
	maps.Copy(r.running, cut)

	var heard func(map[string]fact.Of[state.Running])
	if o.Heard != nil {
		heard = func(got map[string]fact.Of[state.Running]) { // One call at a time.
			maps.Copy(r.running, got)
			o.Heard(r.view())
		}
	}
	r.running = src.Running(ctx, names, heard)
	maps.Copy(r.running, cut)
	// What was stopped half way looks like nodes that do not answer.
	if ctx.Err() != nil {
		return nil, reason.New(reason.Stopped, "")
	}

	// A BMC is slow to answer, and as a rule only a silent node is worth it.
	var ask []cluster.Node
	power := map[string]fact.Of[bool]{}
	for i, n := range r.nodes {
		if why := r.cut(i); why != nil {
			power[n.Name] = fact.Unknown[bool](why)
			continue
		}
		if o.Power || !n.Device() && !r.running[n.Name].Known() {
			ask = append(ask, n)
		}
	}
	maps.Copy(power, src.Power(ctx, ask))
	r.power = power
	q := <-queued
	if ctx.Err() != nil {
		return nil, reason.New(reason.Stopped, "")
	}
	r.queue, r.queueErr = q.queue, q.err
	r.scheduler()
	return r.view(), nil
}

// reading is what has been read so far.
type reading struct {
	src      Source
	version  string
	site     map[string]string
	nodes    []cluster.Node
	known    []string    // Every node of xCAT, by name, also outside of the range.
	boots    []xcat.Boot // Of the nodes, in their order.
	loads    []error     // The same, as xcat.Loads.
	by       [][]string  // The same: the service nodes of each.
	servers  map[string]error
	images   map[string]Image
	running  map[string]fact.Of[state.Running]
	power    map[string]fact.Of[bool]
	queue    Queue
	queueErr error
	all      bool              // Everything has answered, or will not.
	own      map[string]bool   // Servers, and whether they are this machine.
	folders  map[string]string // Folders, and where they really are.
}

// database reads what the management node knows by itself.
func (r *reading) database(ctx context.Context, o Options) error {
	var (
		wg     sync.WaitGroup
		images []cluster.Image
		only   []string
		errs   [4]error
	)
	for _, read := range []func(){
		func() { r.site, errs[0] = r.src.Site(ctx) },
		func() { r.nodes, errs[1] = r.src.Nodes(ctx) },
		func() { images, errs[2] = r.src.Images(ctx) },
		func() {
			if only = o.Names; o.Range != "" {
				only, errs[3] = r.src.Range(ctx, o.Range)
			}
		},
		func() { r.version, _ = r.src.Version(ctx) }, // Shown, and nothing depends on it.
	} {
		wg.Add(1)
		go func() { defer wg.Done(); read() }()
	}
	wg.Wait()
	// The first one is enough to say: with a dead daemon all of them fail alike.
	for _, err := range errs {
		if err != nil {
			return err
		}
	}
	for _, n := range r.nodes { // All of them: two names can be one in the scheduler, whichever is looked at.
		if !n.Device() {
			r.known = append(r.known, n.Name)
		}
	}
	if o.Range != "" || o.Names != nil {
		wanted := make(map[string]bool, len(only))
		for _, n := range only {
			wanted[n] = true
		}
		r.nodes = slices.DeleteFunc(r.nodes, func(n cluster.Node) bool { return !wanted[n.Name] })
	}

	assigned := map[string]bool{}
	for _, n := range r.nodes {
		assigned[n.Assigned] = true
	}
	for _, i := range images {
		image := Image{Image: i}
		if i.Packs() && (o.Packed || assigned[i.Name]) {
			image.Packed = r.src.Packed(i)
		}
		r.images[i.Name] = image
	}
	loads := map[xcat.LoadedBy]error{}
	for _, n := range r.nodes {
		// The node's server can be the management node itself, by one of its addresses.
		servers := xcat.Servers(n, r.site, func(s string) bool { return r.here(ctx, s) })
		r.by = append(r.by, servers)
		var boot xcat.Boot
		switch {
		case n.Assigned == "":
		case len(servers) > 0 && !xcat.SharedTFTP(r.site):
			if !slices.ContainsFunc(servers, r.asks) {
				boot.Image = fact.Unknown[string](reason.New(reason.OnServiceN, strings.Join(servers, ", ")))
			}
		default:
			boot = r.src.BootFile(r.tftp(n), n)
		}
		r.boots = append(r.boots, boot)
		// The kernel only matters where the boot file has the right image load it.
		if !fact.Is(boot.Image, n.Assigned) || !r.images[n.Assigned].loaded() {
			r.loads = append(r.loads, nil)
			continue
		}
		key := xcat.LoadedBy{TFTP: r.tftp(n), Image: n.Assigned}
		if _, ok := loads[key]; !ok {
			image := r.images[n.Assigned]
			loads[key] = r.src.Loads(key.TFTP, image.Image, image.Packed.At)
		}
		r.loads = append(r.loads, loads[key])
	}
	return nil
}

// loaded reports whether nodes load a kernel for the image, and do not start from a disk.
func (i Image) loaded() bool { return i.Diskless() || i.Statelite() }

// tftp is the folder that a node loads from.
func (r *reading) tftp(n cluster.Node) string {
	return cmp.Or(n.TFTPDir, r.site["tftpdir"], "/tftpboot")
}

// asks reports whether a service node can be asked. One that xCAT does not have as a node
// cannot.
func (r *reading) asks(server string) bool { return slices.Contains(r.known, server) }

// servings is how many service nodes are asked side by side.
const servings = 16

// serve asks the service nodes what they have for the nodes that load from them.
func (r *reading) serve(ctx context.Context) map[string]xcat.Served {
	errands := map[string]*xcat.Errand{}
	with := map[string]map[xcat.LoadedBy]bool{} // The images that each is asked for.
	for i, n := range r.nodes {
		if n.Device() {
			continue
		}
		for _, s := range r.by[i] {
			if !r.asks(s) {
				continue
			}
			e := errands[s]
			if e == nil {
				e = &xcat.Errand{Server: s, TFTP: map[string][]cluster.Node{}}
				errands[s], with[s] = e, map[xcat.LoadedBy]bool{}
			}
			if n.Assigned == "" { // That it answers is worth to know all the same.
				continue
			}
			by := xcat.LoadedBy{TFTP: r.tftp(n), Image: n.Assigned}
			if !xcat.SharedTFTP(r.site) {
				e.TFTP[by.TFTP] = append(e.TFTP[by.TFTP], n)
			}
			if image := r.images[n.Assigned]; image.loaded() && !with[s][by] {
				with[s][by] = true
				e.Images = append(e.Images, xcat.Load{Image: image.Image, Packed: image.Packed, TFTP: by.TFTP})
			}
		}
	}
	all := map[string]xcat.Served{}
	var mu sync.Mutex
	var wg sync.WaitGroup
	slots := make(chan struct{}, servings)
	for s, e := range errands {
		wg.Go(func() {
			slots <- struct{}{}
			defer func() { <-slots }()
			got := r.src.Served(ctx, *e)
			mu.Lock()
			defer mu.Unlock()
			all[s] = got
		})
	}
	wg.Wait()
	return all
}

// cut returns why a node cannot be reached at all, or nil: all of its service nodes are gone.
func (r *reading) cut(i int) error {
	for _, s := range r.by[i] {
		if why, asked := r.servers[s]; !asked || !xcat.Gone(why) {
			return nil
		}
	}
	if len(r.by[i]) == 0 {
		return nil
	}
	return reason.New(reason.ServerSilent, strings.Join(r.by[i], ", "))
}

// boot goes by what the service nodes have said.
func (r *reading) boot(served map[string]xcat.Served) {
	r.servers = make(map[string]error, len(served)) // Another one: views that were shown have the old.
	for s, got := range served {
		r.servers[s] = got.Why
	}
	for i, n := range r.nodes {
		var all []xcat.Served
		var servers []string
		for _, s := range r.by[i] {
			if got, ok := served[s]; ok {
				all, servers = append(all, got), append(servers, s)
			}
		}
		if len(all) == 0 {
			continue
		}
		by := xcat.LoadedBy{TFTP: r.tftp(n), Image: n.Assigned}
		boot, loads, why := xcat.Best(n.Name, n.Assigned, by, all, servers)
		switch {
		case why != nil: // Whatever is here, nobody gives it to the node.
			r.boots[i], r.loads[i] = xcat.Boot{Image: fact.Unknown[string](why)}, nil
		case !xcat.SharedTFTP(r.site):
			if r.boots[i], r.loads[i] = boot, nil; fact.Is(boot.Image, n.Assigned) {
				r.loads[i] = loads
			}
		case r.loads[i] == nil && fact.Is(r.boots[i].Image, n.Assigned):
			r.loads[i] = loads
		}
	}
}

// here reports whether a server of nodes is this machine. Each name is looked up
// once, however many nodes have it.
func (r *reading) here(ctx context.Context, server string) bool {
	if is, ok := r.own[server]; ok {
		return is
	}
	is := server == r.site["master"] || r.src.Here(ctx, server)
	r.own[server] = is
	return is
}

// scheduler judges whether what the scheduler said can be believed.
func (r *reading) scheduler() {
	r.all = true
	if r.queueErr != nil {
		return
	}
	answered, silent, slurmd, unheard := false, false, false, false
	for _, n := range r.nodes {
		live, ok := r.running[n.Name].Get()
		answered, slurmd = answered || ok, slurmd || live.Slurmd
		silent = silent || !ok && !n.Device() && !fact.Is(r.power[n.Name], false)
		unheard = unheard || !ok && !n.Device()
	}
	if r.queue.Kind == "" {
		// Not finding Slurm's commands is no proof that there is no Slurm. Taken for
		// one, it would have nodes with jobs restarted.
		switch {
		case r.queue.Sure:
		case slurmd:
			r.queueErr = reason.New(reason.NoSlurm, "")
		case silent && !answered:
			r.queueErr = reason.New(reason.NoSlurmSeen, "")
		}
		return
	}
	// Not one node in common: it has other names for them, or it is another cluster.
	for _, name := range r.known {
		if _, ok := r.queue.Nodes[r.queue.Name(name)]; ok {
			return
		}
	}
	// Only nodes that run its daemon should be there. When all have said that they do
	// not, it has nothing to do with them.
	if slurmd || unheard {
		other := ""
		if len(r.queue.Nodes) > 0 {
			other = slices.Min(slices.Collect(maps.Keys(r.queue.Nodes)))
		}
		r.queueErr = reason.New(reason.QueueNames, other)
	}
}

// view puts together what is known now.
func (r *reading) view() *View {
	v := &View{At: time.Now(), Version: r.version, Images: r.images, Servers: r.servers, Scheduler: r.queue.Kind, QueueErr: r.queueErr}
	v.Nodes = make([]Node, 0, len(r.nodes))
	shared := map[string]int{} // How many nodes have each name in the scheduler.
	if r.queue.Kind != "" && r.queueErr == nil {
		for _, name := range r.known {
			shared[r.queue.Name(name)]++
		}
	}
	for i, n := range r.nodes {
		node := Node{Node: n, Running: r.running[n.Name], Power: r.power[n.Name], Boot: r.boots[i], Loads: r.loads[i], Servers: r.by[i]}
		switch {
		case r.queueErr != nil:
			node.Queue = fact.Unknown[queue.Node](r.queueErr)
		case r.queue.Kind != "":
			node.Queue = r.queued(n.Name, shared)
		case r.all && !r.queue.Sure && !node.Running.Known() && !n.Device() && !fact.Is(node.Power, false):
			// The nodes that answered run no slurmd. This one has not said so.
			node.Queue = fact.Unknown[queue.Node](reason.New(reason.NoSlurmSeen, ""))
		}
		v.judge(&node, r.same(node, r.images[n.Assigned]))
		if node.State == state.NoAnswer && !r.all {
			// Its BMC is asked last. Until then it could be one that is switched off.
			node.State, node.Why = state.Unread, nil
		}
		v.Nodes = append(v.Nodes, node)
	}
	return v
}

// queued is what the scheduler says about one node.
func (r *reading) queued(node string, shared map[string]int) fact.Of[queue.Node] {
	name := r.queue.Name(node)
	if shared[name] > 1 { // n1.a and n1.b are both n1 there, and one of them has the jobs.
		return fact.Unknown[queue.Node](reason.New(reason.SameName, name))
	}
	if q, ok := r.queue.Nodes[name]; ok {
		return fact.Some(q)
	}
	if live, _ := r.running[node].Get(); live.Slurmd {
		return fact.Unknown[queue.Node](reason.New(reason.NotListed, ""))
	}
	return fact.None[queue.Node]()
}

// same reports whether a node was started from the folder of an image.
func (r *reading) same(n Node, i Image) fact.Of[bool] {
	live, _ := n.Running.Get()
	from := live.Root.Folder
	if from == "" || i.RootImgDir == "" {
		return fact.Unknown[bool](nil)
	}
	// The boot file has the folder as the node gets it, which need not be the way that
	// leads there on this machine: an NFS server can have it elsewhere.
	if from == path.Clean(i.RootImgDir) || fact.Is(n.Boot.Image, i.Name) && from == state.RootOf(n.Boot.Args).Folder {
		return fact.Some(true)
	}
	a, b := r.folder(from), r.folder(i.RootImgDir)
	if a == "" || b == "" {
		return fact.Unknown[bool](nil) // One of them is not here to be looked at.
	}
	return fact.Some(a == b)
}

// folder follows the links in a path, once for each.
func (r *reading) folder(dir string) string {
	real, ok := r.folders[dir]
	if !ok {
		real = r.src.Folder(dir)
		r.folders[dir] = real
	}
	return real
}

// judge decides what to say about a node.
func (v *View) judge(node *Node, same fact.Of[bool]) {
	n, running := node.Node, node.Running
	image, defined := v.Images[n.Assigned]
	id := image.Packed.ID
	if n.Assigned != "" && !defined {
		id = fact.None[string]() // The definition is gone; the name is left behind.
	}
	// Whichever came last is when the node was given what it should run now.
	node.Placed = later(node.Boot.At, image.Packed.At)
	placed := fact.Unknown[time.Time](nil)
	if !node.Placed.IsZero() {
		placed = fact.Some(node.Placed)
	}
	facts := state.Facts{
		Assigned: n.Assigned, Installs: defined && image.Provmethod == "install", Statelite: image.Statelite(), Mounted: image.Mounted(),
		AssignedID: id, SameFolder: same, BootFile: node.Boot.Image, BootArgs: node.Boot.Args, Loads: xcat.Loaded(node.Loads),
		Placed: placed, KernelArgs: image.KernelArgs, Running: running, Power: node.Power,
		Status: n.Status, StatusAt: n.StatusAt, Now: v.At,
	}
	node.State, node.Starts = state.Judge(facts), state.Starts(facts)
	r, _ := running.Get()
	if node.Runs = v.runs(r); node.State == state.Same || node.State == state.Settings {
		node.Runs = n.Assigned
	}
	switch node.State {
	case state.NoAnswer:
		node.Why = running.Why()
	case state.Unknown:
		node.Why = unread(id, running, node.Boot.Image)
	case state.Reboot, state.Different:
		switch {
		case node.Runs == n.Assigned:
			node.Why = reason.New(reason.PackedAgain, "")
		case node.State == state.Different:
			node.Why = reason.New(reason.Runs, cmp.Or(node.Runs, r.Root.Folder))
		}
		node.Late = node.State == state.Reboot && !node.Placed.IsZero() && v.At.Sub(node.Placed) > late
	case state.Settings:
		missing, extra := v.Changed(*node)
		unwritten := state.MissingArgs(node.Boot.Args, image.KernelArgs)
		switch {
		case len(unwritten) > 0 && node.Boot.Args != "": // A restart alone does not change it.
			node.Why = reason.New(reason.NoArgsYet, strings.Join(unwritten, " "))
		case len(missing) > 0:
			node.Why = reason.New(reason.WithoutArgs, strings.Join(missing, " "))
		default:
			node.Why = reason.New(reason.WithArgs, strings.Join(extra, " "))
		}
		// The time of the boot file is that of the change only when the file has it.
		if len(unwritten) == 0 && !node.Boot.At.IsZero() {
			node.Late = v.At.Sub(node.Boot.At) > late
		}
	case state.Misplaced:
		node.Why = misplaced(*node, defined, image)
	}
	// What is on a machine that cannot be asked is said once for all of them, and is no
	// fault of the node. One that has not answered yet says nothing at all.
	var on *reason.Reason
	why := node.BootErr()
	if n.Assigned != "" && why != nil && !errors.Is(why, fact.ErrNotAsked) && !(errors.As(why, &on) && on.Code == reason.OnServiceN) {
		if node.Blind = true; node.Why == nil {
			node.Why = why
		}
	}
}

// runs is the osimage that a node was started from, or "" when that is not known.
func (v *View) runs(r state.Running) string {
	i, ok := v.Images[r.Image]
	if r.Image != "" && (!ok || r.Args == "" || i.Statelite() == r.Root.Statelite) || r.Root.Folder == "" {
		return r.Image
	}
	// Two osimages can have one folder, as those that copycds makes do. The name in
	// the files is that of the one that was packed last. How the node was started tells
	// them apart. Files without a name are known by their folder as well.
	found := ""
	for name, i := range v.Images {
		if i.Statelite() == r.Root.Statelite && path.Clean(i.RootImgDir) == r.Root.Folder {
			if found != "" {
				return ""
			}
			found = name
		}
	}
	return found
}

// unread is why it cannot be told whether a node runs its image.
func unread(id fact.Of[string], running fact.Of[state.Running], boot fact.Of[string]) error {
	if !running.Known() {
		return running.Why()
	}
	if !id.Known() {
		return id.Why()
	}
	if r, _ := running.Get(); r.ID == "" {
		return reason.New(reason.NoBuild, "")
	}
	return boot.Why()
}

// misplaced is what the next boot of a node would give it instead.
func misplaced(n Node, defined bool, image Image) error {
	name, has := n.Boot.Image.Get()
	switch {
	case !defined:
		return reason.New(reason.Undefined, n.Assigned)
	case image.Packs() && image.Packed.ID.IsNone():
		return reason.New(reason.NotPacked, n.Assigned)
	case has && name != n.Assigned:
		return reason.New(reason.BootsOther, name)
	case has: // The right image, with a kernel that is not its own.
		return n.Loads
	}
	return reason.New(reason.BootsNothing, "")
}

func later(a, b time.Time) time.Time {
	if a.After(b) {
		return a
	}
	return b
}
