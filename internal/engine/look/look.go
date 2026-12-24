// Package look puts together what xCAT, the boot files, the images and the nodes
// themselves say, and decides what each node is doing.
package look

import (
	"context"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/kanggu12/xcat-tower/internal/core/cluster"
	"github.com/kanggu12/xcat-tower/internal/core/fact"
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
	Power(ctx context.Context, names []string) map[string]fact.Of[bool]
	BootFile(tftp string, n cluster.Node) xcat.Boot
	Packed(i cluster.Image) xcat.Packed
}

// Node is a node with everything that was found out about it.
type Node struct {
	cluster.Node
	State   state.State
	Why     error // For a state that something went wrong to get, or nil.
	Running fact.Of[state.Running]
	Power   fact.Of[bool]
	Boot    xcat.Boot
}

// Image is an osimage and what is packed under its name.
type Image struct {
	cluster.Image
	Packed xcat.Packed
}

// View is the cluster at one time.
type View struct {
	At      time.Time
	Version string
	Nodes   []Node           // In the order of xCAT.
	Images  map[string]Image // By name.
}

// Look reads everything. noderange narrows it to some nodes; "" is all of them.
// An error means that there is nothing to show. What a single node or image did
// not tell is in the view as not known.
func Look(ctx context.Context, src Source, noderange string) (*View, error) {
	var (
		wg     sync.WaitGroup
		v      = &View{Images: map[string]Image{}}
		site   map[string]string
		nodes  []cluster.Node
		images []cluster.Image
		only   []string
		errs   [4]error
	)
	for _, read := range []func(){
		func() { site, errs[0] = src.Site(ctx) },
		func() { nodes, errs[1] = src.Nodes(ctx) },
		func() { images, errs[2] = src.Images(ctx) },
		func() {
			if noderange != "" {
				only, errs[3] = src.Range(ctx, noderange)
			}
		},
		func() { v.Version, _ = src.Version(ctx) }, // Shown, and nothing depends on it.
	} {
		wg.Add(1)
		go func() { defer wg.Done(); read() }()
	}
	wg.Wait()
	// The first one is enough to say: with a dead daemon all of them fail alike.
	for _, err := range errs {
		if err != nil {
			return nil, err
		}
	}
	if noderange != "" {
		wanted := make(map[string]bool, len(only))
		for _, n := range only {
			wanted[n] = true
		}
		nodes = slices.DeleteFunc(nodes, func(n cluster.Node) bool { return !wanted[n.Name] })
	}

	// Only images that nodes are given are opened. The others are listed as they are.
	assigned := map[string]bool{}
	for _, n := range nodes {
		assigned[n.Assigned] = true
	}
	for _, i := range images {
		image := Image{Image: i}
		if i.Diskless() && assigned[i.Name] {
			image.Packed = src.Packed(i)
		}
		v.Images[i.Name] = image
	}

	names := make([]string, len(nodes))
	for i, n := range nodes {
		names[i] = n.Name
	}
	running := src.Running(ctx, names, nil)
	// A BMC is slow to answer, and only a silent node is worth the question.
	var silent []string
	for _, n := range nodes {
		if !running[n.Name].Known() && n.Mgt != "" {
			silent = append(silent, n.Name)
		}
	}
	power := src.Power(ctx, silent)

	v.At = time.Now()
	for _, n := range nodes {
		v.Nodes = append(v.Nodes, v.judge(src, site, n, running[n.Name], power[n.Name]))
	}
	return v, nil
}

// judge puts together the facts about one node.
func (v *View) judge(src Source, site map[string]string, n cluster.Node, running fact.Of[state.Running], power fact.Of[bool]) Node {
	image, defined := v.Images[n.Assigned]
	node := Node{Node: n, Running: running, Power: power}
	switch {
	case n.Assigned == "":
	case n.ServiceNode != "" && off(site["sharedtftp"]):
		node.Boot.Image = fact.Unknown[string](reason.New(reason.OnServiceN, n.ServiceNode))
	default:
		tftp := site["tftpdir"]
		if tftp == "" {
			tftp = "/tftpboot"
		}
		node.Boot = src.BootFile(tftp, n)
	}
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
		BootFile: node.Boot.Image, Placed: placed, KernelArgs: image.KernelArgs, Running: running, Power: power,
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
	return node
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
