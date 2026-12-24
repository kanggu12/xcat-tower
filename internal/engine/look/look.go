// Package look puts together what xCAT, the boot files, the images and the nodes
// themselves say, and decides what each node is doing.
package look

import (
	"cmp"
	"context"
	"maps"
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
	Queue   fact.Of[queue.Node] // None: the scheduler does not have it.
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
	Scheduler string           // Its kind, or "" where there is none.
	QueueErr  error            // Why nothing is known from the scheduler.
}

// Options is how to look.
type Options struct {
	Range  string // A noderange that narrows it, or "" for every node.
	Power  bool   // Ask for the power of every node, not only of those that are silent.
	Packed bool   // Open every image, not only those that nodes are assigned.
	// Heard is given what is known so far, each time that more nodes have answered.
	// It must be quick, and must not change the view.
	Heard func(*View)
}

// Look reads everything. An error means that there is nothing to show. What a
// single node or image did not tell is in the view as not known.
func Look(ctx context.Context, src Source, o Options) (*View, error) {
	r := &reading{src: src, images: map[string]Image{}, running: map[string]fact.Of[state.Running]{}}
	if err := r.database(ctx, o); err != nil {
		return nil, err
	}
	names := make([]string, len(r.nodes))
	for i, n := range r.nodes {
		names[i] = n.Name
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

	var heard func(map[string]fact.Of[state.Running])
	if o.Heard != nil {
		o.Heard(r.view())
		heard = func(got map[string]fact.Of[state.Running]) { // One call at a time.
			maps.Copy(r.running, got)
			o.Heard(r.view())
		}
	}
	r.running = src.Running(ctx, names, heard)

	// A BMC is slow to answer, and as a rule only a silent node is worth it.
	var ask []cluster.Node
	for _, n := range r.nodes {
		if o.Power || !r.running[n.Name].Known() {
			ask = append(ask, n)
		}
	}
	r.power = src.Power(ctx, ask)
	q := <-queued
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
	boots    []xcat.Boot // Of the nodes, in their order.
	images   map[string]Image
	running  map[string]fact.Of[state.Running]
	power    map[string]fact.Of[bool]
	queue    Queue
	queueErr error
	all      bool // Everything has answered, or will not.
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
			if o.Range != "" {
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
	if o.Range != "" {
		wanted := make(map[string]bool, len(only))
		for _, n := range only {
			wanted[n] = true
		}
		r.nodes = slices.DeleteFunc(r.nodes, func(n cluster.Node) bool { return !wanted[n.Name] })
	}

	assigned := map[string]bool{}
	for _, n := range r.nodes {
		assigned[n.Assigned] = true
		r.boots = append(r.boots, r.boot(n))
	}
	for _, i := range images {
		image := Image{Image: i}
		if i.Diskless() && (o.Packed || assigned[i.Name]) {
			image.Packed = r.src.Packed(i)
		}
		r.images[i.Name] = image
	}
	return nil
}

// boot reads the boot file of a node that is assigned something.
func (r *reading) boot(n cluster.Node) xcat.Boot {
	switch {
	case n.Assigned == "":
		return xcat.Boot{}
	case n.ServiceNode != "" && off(r.site["sharedtftp"]):
		return xcat.Boot{Image: fact.Unknown[string](reason.New(reason.OnServiceN, n.ServiceNode))}
	}
	return r.src.BootFile(cmp.Or(r.site["tftpdir"], "/tftpboot"), n)
}

// scheduler judges whether what the scheduler said can be believed.
func (r *reading) scheduler() {
	r.all = true
	if r.queueErr != nil {
		return
	}
	if r.queue.Kind == "" {
		// Not finding Slurm's commands is no proof that there is no Slurm. Taken for
		// one, it would have nodes with jobs restarted.
		if !r.queue.Sure && slices.ContainsFunc(r.nodes, func(n cluster.Node) bool {
			live, _ := r.running[n.Name].Get()
			return live.Slurmd
		}) {
			r.queueErr = reason.New(reason.NoSlurm, "")
		}
		return
	}
	// Not one node in common: it has other names for them, or it is another cluster.
	for _, n := range r.nodes {
		if _, ok := r.queue.Nodes[r.queue.Name(n.Name)]; ok {
			return
		}
	}
	for name := range r.queue.Nodes {
		// Only nodes that run its daemon should be there. Without any, these are nodes
		// that it has nothing to do with.
		if slices.ContainsFunc(r.nodes, func(n cluster.Node) bool { live, _ := r.running[n.Name].Get(); return live.Slurmd }) {
			r.queueErr = reason.New(reason.QueueNames, name)
		}
		return
	}
}

// view puts together what is known now.
func (r *reading) view() *View {
	v := &View{At: time.Now(), Version: r.version, Images: r.images, Scheduler: r.queue.Kind, QueueErr: r.queueErr}
	v.Nodes = make([]Node, 0, len(r.nodes))
	for i, n := range r.nodes {
		node := Node{Node: n, Running: r.running[n.Name], Power: r.power[n.Name], Boot: r.boots[i]}
		if r.queueErr != nil {
			node.Queue = fact.Unknown[queue.Node](r.queueErr)
		} else if r.queue.Kind != "" {
			if q, ok := r.queue.Nodes[r.queue.Name(n.Name)]; ok {
				node.Queue = fact.Some(q)
			} else {
				node.Queue = fact.None[queue.Node]()
			}
		}
		v.judge(&node)
		if node.State == state.NoAnswer && !r.all {
			// Its BMC is asked last. Until then it could be one that is switched off.
			node.State, node.Why = state.Unread, nil
		}
		v.Nodes = append(v.Nodes, node)
	}
	return v
}

// judge decides what to say about a node.
func (v *View) judge(node *Node) {
	n, running := node.Node, node.Running
	image, defined := v.Images[n.Assigned]
	id := image.Packed.ID
	if n.Assigned != "" && !defined {
		id = fact.None[string]() // The definition is gone; the name is left behind.
	}
	// Whichever came last is when the node was given what it should run now.
	placed := fact.Unknown[time.Time](nil)
	if at := later(node.Boot.At, image.Packed.At); !at.IsZero() {
		placed = fact.Some(at)
	}
	node.State = state.Judge(state.Facts{
		Assigned: n.Assigned, Installs: defined && image.Provmethod == "install", AssignedID: id,
		BootFile: node.Boot.Image, Placed: placed, KernelArgs: image.KernelArgs, Running: running, Power: node.Power,
		Status: n.Status, StatusAt: n.StatusAt, Now: v.At,
	})
	switch node.State {
	case state.NoAnswer:
		node.Why = running.Why()
	case state.Unknown:
		node.Why = unread(id, running, node.Boot.Image)
	case state.Reboot, state.Different:
		r, _ := running.Get()
		switch {
		case r.Image == n.Assigned:
			node.Why = reason.New(reason.PackedAgain, "")
		case node.State == state.Different:
			node.Why = reason.New(reason.Runs, r.Image)
		}
	case state.Settings:
		r, _ := running.Get()
		node.Why = reason.New(reason.WithoutArgs, strings.Join(state.MissingArgs(r.Args, image.KernelArgs), " "))
	case state.Misplaced:
		node.Why = misplaced(n, defined, image, node.Boot.Image)
	}
}

// unread is why it cannot be told whether a node runs its image.
func unread(id fact.Of[string], running fact.Of[state.Running], boot fact.Of[string]) error {
	if !id.Known() {
		return id.Why()
	}
	if r, _ := running.Get(); r.ID == "" {
		return reason.New(reason.NoBuild, "")
	}
	return boot.Why()
}

// misplaced is what the next boot of a node would give it instead.
func misplaced(n cluster.Node, defined bool, image Image, boot fact.Of[string]) error {
	name, has := boot.Get()
	switch {
	case !defined:
		return reason.New(reason.Undefined, n.Assigned)
	case image.Packed.ID.IsNone():
		return reason.New(reason.NotPacked, n.Assigned)
	case has:
		return reason.New(reason.BootsOther, name)
	}
	return reason.New(reason.BootsNothing, "")
}

func later(a, b time.Time) time.Time {
	if a.After(b) {
		return a
	}
	return b
}

// off reads a switch of the site table. What is not set is on.
func off(value string) bool {
	switch strings.ToLower(value) {
	case "0", "no", "n", "off":
		return true
	}
	return false
}
