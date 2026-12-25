// Package demo is a made-up cluster, with a little of everything that
// can be seen on a real one.
package demo

import (
	"context"
	"crypto/sha256"
	"fmt"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/kanggu12/xcat-tower/internal/core/cluster"
	"github.com/kanggu12/xcat-tower/internal/core/fact"
	"github.com/kanggu12/xcat-tower/internal/core/nodes"
	"github.com/kanggu12/xcat-tower/internal/core/queue"
	"github.com/kanggu12/xcat-tower/internal/core/reason"
	"github.com/kanggu12/xcat-tower/internal/core/state"
	"github.com/kanggu12/xcat-tower/internal/engine/look"
	"github.com/kanggu12/xcat-tower/internal/machine/xcat"
)

const (
	compute = "rocky9.6-x86_64-netboot-compute"
	gpu     = "rocky9.6-x86_64-netboot-gpu"
	service = "rocky9.6-x86_64-install-service"
)

// Cluster is the demo. It answers what look asks.
type Cluster struct {
	mu     sync.Mutex // The screen can read again while it still reads.
	now    time.Time
	nodes  []cluster.Node
	images []cluster.Image
	runs   map[string]fact.Of[state.Running]
	off    map[string]bool
	lost   []string // Those that failed in the last deployment that has ended.
	boots  map[string]string

	rolling map[string]*on // The nodes of the deployment that goes on, once there are records.
	clock   func() time.Time
	records *Records
	Names
}

// Names are the images of the demo. A name has the day on which the image was made, so the
// days go along with whoever looks: they would not fit what is said to be a week ago.
type Names struct{ Last, Before, Old, GPU, GPUBefore string }

// The images were made that many days ago.
const lastAge, beforeAge, oldAge, gpuAge, gpuBeforeAge = 7, 35, 77, 3, 24

// firstAge is that of the osimages themselves, which the others were built from.
const firstAge = 160

// Named returns the names as they are at a time.
func Named(now time.Time) Names {
	on := func(days int, number string) string { return now.AddDate(0, 0, -days).Format(".20060102-") + number }
	return Names{Last: compute + on(lastAge, "1"), Before: compute + on(beforeAge, "2"), Old: compute + on(oldAge, "1"),
		GPU: gpu + on(gpuAge, "1"), GPUBefore: gpu + on(gpuBeforeAge, "1")}
}

// made is when an image was made.
func (c *Cluster) made(name string) time.Time {
	days := map[string]int{compute: firstAge, gpu: firstAge, c.Last: lastAge, c.Before: beforeAge, c.Old: oldAge, c.GPU: gpuAge, c.GPUBefore: gpuBeforeAge}[name]
	return c.now.AddDate(0, 0, -days)
}

// New makes a cluster with that many compute nodes, and a tenth as many with GPUs.
func New(now time.Time, size int) *Cluster {
	c := &Cluster{now: now, runs: map[string]fact.Of[state.Running]{}, off: map[string]bool{}, boots: map[string]string{}, Names: Named(now)}
	for _, i := range []struct{ name, profile string }{
		{compute, "compute"}, {c.Last, "compute"}, {c.Before, "compute"}, {c.Old, "compute"},
		{gpu, "gpu"}, {c.GPU, "gpu"}, {c.GPUBefore, "gpu"},
	} {
		c.images = append(c.images, cluster.Image{Name: i.name, Provmethod: "netboot", Profile: i.profile, Arch: "x86_64",
			OS: "rocky9.6", RootImgDir: folder(i.name), KernelArgs: "quiet"})
	}
	c.images = append(c.images, cluster.Image{Name: service, Provmethod: "install", Profile: "service", Arch: "x86_64", OS: "rocky9.6"})

	width := len(fmt.Sprint(size))
	at := func(i int) string { return fmt.Sprintf("c%0*d", max(width, 3), i) }
	for i := 1; i <= size; i++ {
		image := c.Last
		if i > size-size/20 {
			image = c.Before
		}
		c.add(at(i), "compute", image, 26*time.Hour)
	}
	// A few that are not as they should be.
	c.runs[at(17)] = fact.Unknown[state.Running](reason.New(reason.SSH, "Connection timed out"))
	// One that did not come back from the deployment before, and that somebody has switched off.
	c.off[at(23)], c.runs[at(23)] = true, fact.Unknown[state.Running](reason.New(reason.SSH, "No route to host"))
	if size >= 23 {
		c.nodes[22].Status, c.lost = "powering-on", []string{at(23)}
	}
	for i := 30; i < 34 && i <= size; i++ { // They started after the change, and got the image from before.
		c.runs[at(i)] = running(c.Before, now.Add(-20*time.Minute))
	}
	c.boots[at(41)] = c.Before

	for i := 1; i <= max(size/10, 8); i++ {
		c.add(fmt.Sprintf("gpu%02d", i), "gpu", c.GPUBefore, 20*24*time.Hour)
	}
	for i := 5; i <= 8; i++ { // Given a new image, and still at work with the old one.
		n := fmt.Sprintf("gpu%02d", i)
		c.boots[n] = c.GPU
		for j := range c.nodes {
			if c.nodes[j].Name == n {
				c.nodes[j].Assigned = c.GPU
			}
		}
	}
	for i := 1; i <= 2; i++ {
		n := fmt.Sprintf("sn%d", i)
		c.add(n, "service", service, 90*24*time.Hour)
		c.runs[n] = fact.Some(state.Running{BootID: n, Since: now.Add(-90 * 24 * time.Hour), Disk: true})
	}
	return c
}

func (c *Cluster) add(name, group, image string, up time.Duration) {
	c.nodes = append(c.nodes, cluster.Node{Name: name, Groups: []string{group, "all"}, Arch: "x86_64", Mgt: "ipmi", Netboot: "xnba",
		Assigned: image, Status: "booted", StatusAt: c.now.Add(-up)})
	c.runs[name] = running(image, c.now.Add(-up))
	c.boots[name] = image
}

// folder is where an image is: that of an osimage itself is where xCAT puts it.
func folder(image string) string {
	if of, profile, ok := strings.Cut(image, "-x86_64-netboot-"); ok && !strings.Contains(profile, ".") {
		return "/install/netboot/" + of + "/x86_64/" + profile
	}
	return "/install/netboot/" + image
}

// id is the number of an image: any that differs between images will do.
func id(image string) string {
	s := sha256.Sum256([]byte(image))
	return fmt.Sprintf("%x-%x-%x-%x-%x", s[:4], s[4:6], s[6:8], s[8:10], s[10:16])
}

func running(image string, since time.Time) fact.Of[state.Running] {
	return fact.Some(state.Running{Image: image, ID: id(image), BootID: since.String(), Since: since, Args: "quiet",
		Root: state.Root{Folder: folder(image)}})
}

// Version is the xCAT that the demo stands for.
func (c *Cluster) Version(context.Context) (string, error) { return "2.20.1", nil }

// Site is the site table. What is not in it is as xCAT has it by default.
func (c *Cluster) Site(context.Context) (map[string]string, error) {
	return map[string]string{"master": "10.0.0.1", "domain": "cluster.example"}, nil
}

// Nodes returns the nodes.
func (c *Cluster) Nodes(context.Context) ([]cluster.Node, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.moves()
	return slices.Clone(c.nodes), nil
}

// Images returns the osimages.
func (c *Cluster) Images(context.Context) ([]cluster.Image, error) {
	return slices.Clone(c.images), nil
}

// Range knows names, groups and ranges of names, "c001-c010", with commas between them, and
// with a - before one those that are to be left out.
func (c *Cluster) Range(_ context.Context, noderange string) ([]string, error) {
	in, out := map[string]bool{}, map[string]bool{}
	for _, item := range strings.Split(noderange, ",") {
		to := in
		name, without := strings.CutPrefix(item, "-")
		if without {
			to = out
		}
		first, last, several := strings.Cut(name, "-")
		if !several {
			last = first
		}
		found := false
		for _, n := range c.nodes {
			between := kind(n.Name) == kind(first) && kind(first) == kind(last) && nodes.Compare(first, n.Name) <= 0 && nodes.Compare(n.Name, last) <= 0
			if between || slices.Contains(n.Groups, name) {
				to[n.Name], found = true, true
			}
		}
		if !found {
			return nil, reason.New(reason.Refused, "Error: Invalid nodes and/or groups in noderange: "+item)
		}
	}
	var names []string
	for _, n := range c.nodes {
		if in[n.Name] && !out[n.Name] {
			names = append(names, n.Name)
		}
	}
	return names, nil
}

// kind is the name of a node without its number.
func kind(name string) string { return strings.TrimRight(name, "0123456789") }

// Running returns what the nodes run.
func (c *Cluster) Running(_ context.Context, names []string, heard func(map[string]fact.Of[state.Running])) map[string]fact.Of[state.Running] {
	all := make(map[string]fact.Of[state.Running], len(names))
	c.mu.Lock()
	for _, n := range names {
		all[n] = c.runs[n]
	}
	c.mu.Unlock()
	if heard != nil {
		heard(all)
	}
	return all
}

// Power returns which nodes are on.
func (c *Cluster) Power(_ context.Context, nodes []cluster.Node) map[string]fact.Of[bool] {
	all := make(map[string]fact.Of[bool], len(nodes))
	for _, n := range nodes {
		all[n.Name] = fact.Some(!c.off[n.Name])
	}
	return all
}

// Queue returns what the demo's scheduler says.
func (c *Cluster) Queue(context.Context) (look.Queue, error) {
	nodes := map[string]queue.Node{}
	c.mu.Lock()
	defer c.mu.Unlock()
	for i, n := range c.nodes {
		w := c.rolling[n.Name]
		switch {
		case !strings.HasPrefix(n.Name, "c") && !strings.HasPrefix(n.Name, "gpu"):
			continue
		case w != nil && !c.clock().Before(w.drains) && (w.fails || c.clock().Before(w.ends)):
			nodes[n.Name] = queue.Node{State: "DRAINED", Jobs: fact.Some(0), Reason: "xcat-tower t47: deploy [root@" + w.drains.Format("2006-01-02T15:04:05") + "]"}
		case slices.Contains(c.lost, n.Name):
			nodes[n.Name] = queue.Node{State: "DOWN+DRAIN+NOT_RESPONDING", Jobs: fact.Some(0), Reason: "xcat-tower t44: deploy [root@" + c.now.Add(-26*time.Hour).Format("2006-01-02T15:04:05") + "]"}
		case !c.runs[n.Name].Known():
			nodes[n.Name] = queue.Node{State: "DOWN+NOT_RESPONDING", Jobs: fact.Some(0), Reason: "Not responding [slurm@" + c.now.Add(-2*time.Hour).Format("2006-01-02T15:04:05") + "]"}
		case i%5 == 0:
			nodes[n.Name] = queue.Node{State: "IDLE", Jobs: fact.Some(0)}
		default:
			nodes[n.Name] = queue.Node{State: "ALLOCATED", Jobs: fact.Some(1 + i%3)}
		}
	}
	return look.Queue{Kind: "slurm", Nodes: nodes, Name: func(n string) string { return n }}, nil
}

// BootFile returns what a node gets at its next boot.
func (c *Cluster) BootFile(_ string, n cluster.Node) xcat.Boot {
	c.mu.Lock()
	defer c.mu.Unlock()
	at := c.now.Add(-20 * time.Hour)
	if n.Name == "gpu08" { // The first one, two days ago. Nobody has restarted it since.
		at = c.now.Add(-48 * time.Hour)
	}
	return xcat.Boot{Image: fact.Some(c.boots[n.Name]), At: at, Args: "quiet"}
}

// Loads finds every kernel to be that of its image.
func (c *Cluster) Loads(string, cluster.Image, time.Time) error { return nil }

// Served is what a service node has. No node of the demo is behind one, but a test can have
// them be: it is the same as here.
func (c *Cluster) Served(_ context.Context, e xcat.Errand) xcat.Served {
	all := xcat.Served{Boots: map[string]xcat.Boot{}, Loads: map[xcat.LoadedBy]error{}}
	for tftp, nodes := range e.TFTP {
		for _, n := range nodes {
			all.Boots[n.Name] = c.BootFile(tftp, n)
		}
	}
	return all
}

// Folder has no links to follow.
func (c *Cluster) Folder(dir string) string { return dir }

// Here is for the servers of nodes, of which the demo has none.
func (c *Cluster) Here(context.Context, string) bool { return false }

// Packed returns what is packed under an osimage's name.
func (c *Cluster) Packed(i cluster.Image) xcat.Packed {
	return xcat.Packed{ID: fact.Some(id(i.Name)), At: c.made(i.Name), Size: 1_640_000_000}
}

// Settings are the files of the demo: none.
func (c *Cluster) Settings() []string { return nil }

// Missing are the commands that are not there: the demo needs none.
func (c *Cluster) Missing() []string { return nil }

// Kept is where the records would be.
func (c *Cluster) Kept(context.Context) (string, error) { return "/etc/xcat/xcat-tower", nil }

// Free is the room for images.
func (c *Cluster) Free(string) (int64, error) { return 412 << 30, nil }

// Profiles has nothing wrong.
func (c *Cluster) Profiles(context.Context) error { return nil }
