package look_test

import (
	"context"
	"errors"
	"maps"
	"slices"
	"testing"
	"time"

	"github.com/kanggu12/xcat-tower/internal/core/cluster"
	"github.com/kanggu12/xcat-tower/internal/core/fact"
	"github.com/kanggu12/xcat-tower/internal/core/queue"
	"github.com/kanggu12/xcat-tower/internal/core/reason"
	"github.com/kanggu12/xcat-tower/internal/core/state"
	"github.com/kanggu12/xcat-tower/internal/engine/demo"
	"github.com/kanggu12/xcat-tower/internal/engine/look"
	"github.com/kanggu12/xcat-tower/internal/machine/xcat"
)

// odd is the demo with some of its answers changed.
type odd struct {
	*demo.Cluster
	queue  func() (look.Queue, error)
	slurmd bool
	parts  [][]string // What Running reports by.

	site   map[string]string
	node   func(*cluster.Node)
	image  func(*cluster.Image)
	live   func(name string, r *state.Running) // Changes what a node that answers says.
	boot   func(name string, b *xcat.Boot)
	packed func(cluster.Image) xcat.Packed
	loads  error
	real   map[string]string // Where the links of these folders lead.
	here   string
	served func(xcat.Errand) xcat.Served
	asked  *[]string // The nodes that were asked.
	power  *[]string // The nodes whose BMC was asked.
	tftp   *[]string // Where boot files were looked for.
}

func (o odd) Site(ctx context.Context) (map[string]string, error) {
	all, err := o.Cluster.Site(ctx)
	all = maps.Clone(all)
	maps.Copy(all, o.site)
	return all, err
}

func (o odd) Nodes(ctx context.Context) ([]cluster.Node, error) {
	all, err := o.Cluster.Nodes(ctx)
	all = slices.Clone(all)
	for i := range all {
		if o.node != nil {
			o.node(&all[i])
		}
	}
	return all, err
}

func (o odd) Images(ctx context.Context) ([]cluster.Image, error) {
	all, err := o.Cluster.Images(ctx)
	all = slices.Clone(all)
	for i := range all {
		if o.image != nil {
			o.image(&all[i])
		}
	}
	return all, err
}

func (o odd) BootFile(tftp string, n cluster.Node) xcat.Boot {
	if o.tftp != nil {
		*o.tftp = append(*o.tftp, tftp)
	}
	b := o.Cluster.BootFile(tftp, n)
	if o.boot != nil {
		o.boot(n.Name, &b)
	}
	return b
}

func (o odd) Packed(i cluster.Image) xcat.Packed {
	if o.packed != nil {
		return o.packed(i)
	}
	return o.Cluster.Packed(i)
}

func (o odd) Loads(string, cluster.Image, time.Time) error { return o.loads }

func (o odd) Folder(dir string) string {
	if to, ok := o.real[dir]; ok {
		return to
	}
	return dir
}

func (o odd) Served(ctx context.Context, e xcat.Errand) xcat.Served {
	if o.served != nil {
		return o.served(e)
	}
	return o.Cluster.Served(ctx, e)
}

func (o odd) Here(_ context.Context, host string) bool { return host == o.here }

func (o odd) Power(ctx context.Context, nodes []cluster.Node) map[string]fact.Of[bool] {
	if o.power != nil {
		for _, n := range nodes {
			*o.power = append(*o.power, n.Name)
		}
	}
	return o.Cluster.Power(ctx, nodes)
}

func (o odd) Queue(ctx context.Context) (look.Queue, error) {
	if o.queue == nil {
		return o.Cluster.Queue(ctx)
	}
	return o.queue()
}

func (o odd) Running(ctx context.Context, names []string, heard func(map[string]fact.Of[state.Running])) map[string]fact.Of[state.Running] {
	if o.asked != nil {
		*o.asked = append(*o.asked, names...)
	}
	all := o.Cluster.Running(ctx, names, nil)
	for n, r := range all {
		if live, ok := r.Get(); ok {
			live.Slurmd = o.slurmd
			if o.live != nil {
				o.live(n, &live)
			}
			all[n] = fact.Some(live)
		}
	}
	for _, part := range o.parts {
		got := map[string]fact.Of[state.Running]{}
		for _, n := range part {
			got[n] = all[n]
		}
		heard(got)
	}
	return all
}

func count(v *look.View) map[state.State]int {
	c := map[state.State]int{}
	for _, n := range v.Nodes {
		c[n.State]++
	}
	return c
}

func TestTheViewFillsAsNodesAnswer(t *testing.T) {
	// c017 is silent and c023 is off. What they are is known when their BMCs answer.
	src := odd{Cluster: demo.New(time.Now(), 40), parts: [][]string{{"c001", "c002"}, {"c017", "c023"}}}
	var seen []map[state.State]int
	v, err := look.Look(t.Context(), src, look.Options{Heard: func(v *look.View) { seen = append(seen, count(v)) }})
	if err != nil {
		t.Fatal(err)
	}
	all := len(v.Nodes)
	if len(seen) != 3 || seen[0][state.Unread] != all || seen[1][state.Unread] != all-2 || seen[2][state.Unread] != all-2 || seen[2][state.Same] != 2 {
		t.Errorf("got %v of %d", seen, all)
	}
	if c := count(v); c[state.Unread] != 0 || c[state.NoAnswer] != 1 || c[state.Off] != 1 {
		t.Errorf("at the end %v", c)
	}
}

func TestTheScheduler(t *testing.T) {
	names := func(n string) string { return n }
	for _, c := range []struct {
		what   string
		queue  func() (look.Queue, error)
		slurmd bool
		kind   string
		wrong  bool
	}{
		{"it answers", nil, true, "slurm", false},
		{"it does not answer", func() (look.Queue, error) { return look.Queue{Kind: "slurm"}, errors.New("no controller") }, true, "slurm", true},
		{"there is none", func() (look.Queue, error) { return look.Queue{}, nil }, false, "", false},
		{"the nodes run its daemon", func() (look.Queue, error) { return look.Queue{}, nil }, true, "", true},
		{"the settings say none", func() (look.Queue, error) { return look.Queue{Sure: true}, nil }, true, "", false},
		{"other names", func() (look.Queue, error) {
			return look.Queue{Kind: "slurm", Name: names, Nodes: map[string]queue.Node{"x1": {State: "IDLE"}}}, nil
		}, true, "slurm", true},
	} {
		v, err := look.Look(t.Context(), odd{Cluster: demo.New(time.Now(), 40), queue: c.queue, slurmd: c.slurmd}, look.Options{Range: "c001"})
		if err != nil {
			t.Fatal(err)
		}
		if v.Scheduler != c.kind || (v.QueueErr != nil) != c.wrong {
			t.Errorf("%s: %q, %v", c.what, v.Scheduler, v.QueueErr)
		}
		// Whatever went wrong, a node must not look as if it had no jobs.
		if q, ok := v.Nodes[0].Queue.Get(); c.wrong && (ok || v.Nodes[0].Queue.IsNone()) {
			t.Errorf("%s: %+v", c.what, q)
		}
	}
}

// c001 of the demo runs what it is assigned. Each case changes one thing about it.
func TestOneNode(t *testing.T) {
	now := time.Now()
	errRead := errors.New("permission denied")
	type want struct {
		state state.State
		why   string
		look  bool // Somebody should look at it.
	}
	for _, c := range []struct {
		what string
		src  odd
		want want
	}{
		{"nothing", odd{}, want{state.Same, "", false}},
		{"its osimage has no definition", odd{node: func(n *cluster.Node) { n.Assigned = "gone" }},
			want{state.Misplaced, "undefined: gone", true}},
		{"its boot file is on its server", odd{site: map[string]string{"sharedtftp": "0"}, node: func(n *cluster.Node) { n.ServiceNode = "sn1" }},
			want{state.Same, "", false}},
		{"its server is this machine", odd{site: map[string]string{"sharedtftp": "0"}, here: "mn1", loads: reason.New(reason.OldKernel, "i"),
			node: func(n *cluster.Node) { n.ServiceNode = "mn1" }}, want{state.Misplaced, "old-kernel: i", true}},
		{"its server is the master", odd{site: map[string]string{"sharedtftp": "no", "master": "192.0.2.1"}, loads: reason.New(reason.NoKernel, "i"),
			node: func(n *cluster.Node) { n.ServiceNode = "192.0.2.1" }}, want{state.Misplaced, "no-kernel: i", true}},
		{"its boot file cannot be read", odd{boot: func(_ string, b *xcat.Boot) { b.Image = fact.Unknown[string](errRead) }},
			want{state.Same, "permission denied", true}},
		{"its kernel cannot be read", odd{loads: errRead}, want{state.Same, "permission denied", true}},
		{"its kernel is newer than its files", odd{loads: reason.New(reason.NewKernel, "i")}, want{state.Misplaced, "new-kernel: i", true}},
		{"its image is being packed", odd{packed: func(cluster.Image) xcat.Packed {
			return xcat.Packed{ID: fact.Unknown[string](reason.New(reason.Packing, "")), At: now.Add(-time.Hour)}
		}}, want{state.Unknown, "packing", true}},
		{"nothing is packed", odd{packed: func(cluster.Image) xcat.Packed { return xcat.Packed{ID: fact.None[string]()} }},
			want{state.Misplaced, "not-packed: ", true}},
		{"it was started with an argument that is gone", odd{live: func(_ string, r *state.Running) { r.Args = "quiet mitigations=off" }},
			want{state.Settings, "with-args: mitigations=off", false}},
		{"it was started without one that is set", odd{image: func(i *cluster.Image) { i.KernelArgs = "hugepages=16" }},
			want{state.Settings, "no-args-yet: hugepages=16", false}},
		{"the same, and it is not known how to read its boot file", odd{image: func(i *cluster.Image) { i.KernelArgs = "hugepages=16" },
			boot: func(_ string, b *xcat.Boot) { b.Args = "" }}, want{state.Settings, "without-args: hugepages=16", false}},
		{"the same, and its boot file has had it for days", odd{image: func(i *cluster.Image) { i.KernelArgs = "hugepages=16" },
			boot: func(_ string, b *xcat.Boot) { b.Args, b.At = "quiet hugepages=16", now.Add(-50*time.Hour) }},
			want{state.Settings, "without-args: hugepages=16", true}},
		{"it runs another image, and was given this one an hour ago", odd{live: func(_ string, r *state.Running) { r.Image, r.ID = "old", "0" },
			boot: func(_ string, b *xcat.Boot) { b.At = now.Add(-time.Hour) }}, want{state.Reboot, "", false}},
		{"the same, days ago", odd{live: func(_ string, r *state.Running) { r.Image, r.ID, r.Since = "old", "0", now.Add(-90*time.Hour) },
			boot: func(_ string, b *xcat.Boot) { b.At = now.Add(-50 * time.Hour) }}, want{state.Reboot, "", true}},
	} {
		src := c.src
		src.Cluster = demo.New(now, 40)
		if src.packed == nil && c.want.state == state.Reboot { // Packed before all of it.
			src.packed = func(i cluster.Image) xcat.Packed {
				p := src.Cluster.Packed(i)
				p.At = now.Add(-100 * time.Hour)
				return p
			}
		}
		v, err := look.Look(t.Context(), src, look.Options{Range: "c001"})
		if err != nil || len(v.Nodes) != 1 {
			t.Fatalf("%s: %v", c.what, err)
		}
		n, why := v.Nodes[0], ""
		if n.Why != nil {
			why = n.Why.Error()
		}
		if c.want.why == "not-packed: " {
			c.want.why += n.Assigned
		}
		if got := (want{n.State, why, n.NeedsLook()}); got != c.want {
			t.Errorf("%s: got %+v, want %+v", c.what, got, c.want)
		}
	}
}

// An image that is not packed is the folder that it is in, whatever the way there.
func TestAMountedImageIsItsFolder(t *testing.T) {
	const dir = "/install/netboot/i"
	for _, c := range []struct {
		what, from string
		real       map[string]string
		args       string // Of the boot file.
		want       state.State
	}{
		{"the folder itself", dir, nil, "", state.Same},
		{"by a link", "/install/current", map[string]string{"/install/current": dir}, "", state.Same},
		{"as the server of the files has it", "/export/i", map[string]string{"/export/i": ""},
			"root=nfs:192.0.2.1:/export/i/rootimg:ro,nolock STATEMNT= quiet", state.Same},
		{"another folder", "/install/netboot/j", nil, "", state.Reboot},
		{"one that is not on this machine", "/export/j", map[string]string{"/export/j": ""}, "", state.Unknown},
	} {
		src := odd{Cluster: demo.New(time.Now(), 40), real: c.real,
			image: func(i *cluster.Image) { i.Provmethod, i.RootFS, i.RootImgDir = "statelite", "nfs", dir },
			live: func(_ string, r *state.Running) {
				r.Image = "the-files-say-another" // They are those of two osimages.
				r.Root, r.Since = state.Root{Folder: c.from, Statelite: true}, time.Now().Add(-30*24*time.Hour)
				r.Args = "root=nfs:192.0.2.1:" + c.from + "/rootimg:ro,nolock STATEMNT= quiet"
			},
			boot: func(_ string, b *xcat.Boot) { b.Args = c.args },
		}
		v, err := look.Look(t.Context(), src, look.Options{Range: "c001"})
		if err != nil {
			t.Fatal(err)
		}
		if n := v.Nodes[0]; n.State != c.want || (n.Runs == n.Assigned) != (c.want == state.Same) {
			t.Errorf("%s: %s, %v, runs %s", c.what, n.State, n.Why, n.Runs)
		}
	}
}

func TestTheSchedulerAndOneNode(t *testing.T) {
	first := func(n string) string { return n[:1] } // Every node that begins with c is one there.
	itself := func(n string) string { return n }
	idle := queue.Node{State: "IDLE", Jobs: fact.Some(0)}
	for _, c := range []struct {
		what   string
		name   func(string) string
		nodes  map[string]queue.Node
		slurmd bool
		why    string
	}{
		{"it is there", itself, map[string]queue.Node{"c001": idle}, true, ""},
		{"it is not there, and runs its daemon", itself, map[string]queue.Node{"c001": idle, "x": idle}, true, "not-listed"},
		{"two nodes have one name, and one of them is looked at", first, map[string]queue.Node{"c": idle}, true, "same-name: c"},
	} {
		who := "c001"
		if c.why == "not-listed" {
			who = "c001,c002"
		}
		src := odd{Cluster: demo.New(time.Now(), 40), slurmd: c.slurmd,
			queue: func() (look.Queue, error) { return look.Queue{Kind: "slurm", Name: c.name, Nodes: c.nodes}, nil }}
		v, err := look.Look(t.Context(), src, look.Options{Range: who})
		if err != nil {
			t.Fatal(err)
		}
		n, got := v.Nodes[len(v.Nodes)-1], ""
		if why := n.Queue.Why(); why != nil {
			got = why.Error()
		}
		if got != c.why || n.Queue.IsNone() {
			t.Errorf("%s: got %q, %+v", c.what, got, n.Queue)
		}
	}
}

// Boot files are where the node's own server has them, then where the site says.
func TestWhereBootFilesAre(t *testing.T) {
	for want, src := range map[string]odd{
		"/tftpboot": {site: map[string]string{"tftpdir": ""}},
		"/site":     {site: map[string]string{"tftpdir": "/site"}},
		"/node": {site: map[string]string{"tftpdir": "/site"}, node: func(n *cluster.Node) {
			n.TFTPDir = "/node"
		}},
	} {
		var asked []string
		src.Cluster, src.tftp = demo.New(time.Now(), 40), &asked
		if _, err := look.Look(t.Context(), src, look.Options{Range: "c001"}); err != nil {
			t.Fatal(err)
		}
		if !slices.Equal(asked, []string{want}) {
			t.Errorf("looked in %v, want %s", asked, want)
		}
	}
}

// The file of a node on another server is not on this machine. One that is here under
// its name is an old one, and says nothing.
func TestTheBootFileOfAServiceNodeIsNotReadHere(t *testing.T) {
	served := func(loads error) func(xcat.Errand) xcat.Served {
		return func(e xcat.Errand) xcat.Served {
			all := xcat.Served{Boots: map[string]xcat.Boot{}, Loads: map[xcat.LoadedBy]error{}}
			for _, nodes := range e.TFTP {
				for _, n := range nodes {
					all.Boots[n.Name] = xcat.Boot{Image: fact.Some(n.Assigned), Args: "quiet"}
				}
			}
			for _, i := range e.Images {
				all.Loads[xcat.LoadedBy{TFTP: i.TFTP, Image: i.Name}] = loads
			}
			return all
		}
	}
	gone := reason.New(reason.SSH, "No route to host")
	for _, c := range []struct {
		what, server, shared string
		served               func(xcat.Errand) xcat.Served
		boot                 string
		state                state.State
		blind                bool
		here                 int // How many boot files were read here.
	}{
		{"it has the right files", "sn1", "0", served(nil), "", state.Same, false, 0},
		{"it has them on a folder that all share", "sn1", "1", served(nil), "", state.Same, false, 1},
		{"it lacks the image", "sn1", "0", served(reason.New(reason.ServerLacks, "sn1")), "", state.Misplaced, false, 0},
		{"it lacks the image, with a shared folder for the boot files", "sn1", "1", served(reason.New(reason.ServerLacks, "sn1")), "", state.Misplaced, false, 1},
		{"it is gone", "sn1", "0", func(xcat.Errand) xcat.Served { return xcat.Served{Why: gone} }, "server-silent: sn1", state.NoAnswer, true, 0},
		{"it is gone, and all share a folder", "sn1", "1", func(xcat.Errand) xcat.Served { return xcat.Served{Why: gone} }, "server-silent: sn1", state.NoAnswer, true, 1},
		{"xCAT has no such node", "10.1.1.1", "0", nil, "on-service-node: 10.1.1.1", state.Same, false, 0},
	} {
		var asked []string
		src := odd{Cluster: demo.New(time.Now(), 40), tftp: &asked, site: map[string]string{"sharedtftp": c.shared},
			node: func(n *cluster.Node) { n.ServiceNode = c.server }, served: c.served}
		v, err := look.Look(t.Context(), src, look.Options{Range: "c001"})
		if err != nil {
			t.Fatal(err)
		}
		boot := ""
		if why := v.BootErr(); why != nil {
			boot = why.Error()
		}
		if n := v.Nodes[0]; boot != c.boot || n.State != c.state || n.Blind != c.blind || len(asked) != c.here || !slices.Equal(n.Servers, []string{c.server}) {
			t.Errorf("%s: %s (%v), blind %v, %q, looked in %v", c.what, n.State, n.Why, n.Blind, boot, asked)
		}
	}
}

// xCAT waits long for a service node that is gone, each time that something is asked by way of
// it. So that is not done, and the other nodes are asked as ever.
func TestNobodyIsAskedByWayOfAServiceNodeThatIsGone(t *testing.T) {
	for _, c := range []struct {
		what         string
		why          error
		asked, power []string
	}{
		{"it is gone", reason.New(reason.SSH, "Connection timed out"), []string{"c002"}, []string{"sn2"}},
		{"it does not let us in", reason.New(reason.HostKey, ""), []string{"c001", "c002", "sn2"}, nil},
		{"sshd does not run", reason.New(reason.SSH, "Connection refused"), []string{"c001", "c002", "sn2"}, nil},
	} {
		var asked, power []string
		src := odd{Cluster: demo.New(time.Now(), 40), asked: &asked, power: &power, node: func(n *cluster.Node) {
			switch n.Name {
			case "c001":
				n.ServiceNode, n.Assigned = "sn2", "" // It has nothing to load, and is behind it all the same.
			case "c002":
				n.ServiceNode = "sn2,sn1" // The other one is there.
			}
		}, served: func(e xcat.Errand) xcat.Served {
			if e.Server == "sn2" {
				return xcat.Served{Why: c.why}
			}
			return demo.New(time.Now(), 40).Served(t.Context(), e)
		}}
		v, err := look.Look(t.Context(), src, look.Options{Range: "c001,c002,sn2"})
		if err != nil {
			t.Fatal(err)
		}
		if slices.Sort(asked); !slices.Equal(asked, c.asked) || !slices.Equal(power, c.power) {
			t.Errorf("%s: asked %v, and the BMCs of %v", c.what, asked, power)
		}
		if len(v.Servers) != 2 || v.Servers["sn1"] != nil || v.Servers["sn2"] == nil {
			t.Errorf("%s: %v", c.what, v.Servers)
		}
	}
}

// With no name in common, a node that says nothing could be one with jobs.
func TestNoNameInCommonIsNotKnown(t *testing.T) {
	other := func() (look.Queue, error) {
		return look.Queue{Kind: "slurm", Name: func(n string) string { return n + "-ib" }, Nodes: map[string]queue.Node{"c001": {State: "IDLE"}}}, nil
	}
	for who, unknown := range map[string]bool{"c017": true, "c023": true, "c002": false} { // Silent, off, well and without slurmd.
		v, err := look.Look(t.Context(), odd{Cluster: demo.New(time.Now(), 40), queue: other}, look.Options{Range: who})
		if err != nil {
			t.Fatal(err)
		}
		if (v.QueueErr != nil) != unknown || v.Nodes[0].Queue.Known() == unknown {
			t.Errorf("%s: %v, %+v", who, v.QueueErr, v.Nodes[0].Queue)
		}
	}
	// One node is there by its name: the names are right, whichever node is looked at.
	src := odd{Cluster: demo.New(time.Now(), 40), queue: func() (look.Queue, error) {
		return look.Queue{Kind: "slurm", Name: func(n string) string { return n }, Nodes: map[string]queue.Node{"c001": {State: "IDLE"}}}, nil
	}}
	if v, err := look.Look(t.Context(), src, look.Options{Range: "c017"}); err != nil || v.QueueErr != nil || !v.Nodes[0].Queue.IsNone() {
		t.Errorf("a silent node that is not there: %+v, %v", v, err)
	}
}

// Without Slurm's commands here, only a node can tell that there is a Slurm.
func TestNobodyKnowsOfASlurm(t *testing.T) {
	none := func() (look.Queue, error) { return look.Queue{}, nil }
	for who, unknown := range map[string]bool{"c017": true, "c023": false, "c017,c001": false} { // Silent, off, silent and well.
		v, err := look.Look(t.Context(), odd{Cluster: demo.New(time.Now(), 40), queue: none}, look.Options{Range: who})
		if err != nil {
			t.Fatal(err)
		}
		if (v.QueueErr != nil) != unknown {
			t.Errorf("%s: %v", who, v.QueueErr)
		}
		// Whatever the others say, a node that is silent has not said that it has no jobs.
		for _, n := range v.Nodes {
			if n.Name == "c017" && (n.Queue.Known() || n.Queue.Why() == fact.ErrNotAsked) {
				t.Errorf("%s: %+v", who, n.Queue)
			}
		}
	}
}

func TestDevicesAreNotAsked(t *testing.T) {
	for _, power := range []bool{false, true} {
		var asked, bmcs []string
		src := odd{Cluster: demo.New(time.Now(), 40), asked: &asked, power: &bmcs, node: func(n *cluster.Node) {
			if n.Name == "c001" {
				n.NodeType, n.Assigned = "switch", ""
			}
		}}
		v, err := look.Look(t.Context(), src, look.Options{Range: "c001,c002", Power: power})
		if err != nil {
			t.Fatal(err)
		}
		if slices.Contains(asked, "c001") != power || slices.Contains(bmcs, "c001") != power || !slices.Contains(asked, "c002") {
			t.Errorf("power %v: asked %v, BMCs %v", power, asked, bmcs)
		}
		if n := v.Nodes[0]; n.State != state.Unassigned || n.NeedsLook() {
			t.Errorf("power %v: %s", power, n.State)
		}
	}
}

// What was stopped half way must not look like a cluster whose nodes are silent.
func TestStoppedIsAnError(t *testing.T) {
	ctx, stop := context.WithCancel(t.Context())
	src := odd{Cluster: demo.New(time.Now(), 40), parts: [][]string{{"c001"}}}
	v, err := look.Look(ctx, src, look.Options{Heard: func(v *look.View) { stop() }})
	var r *reason.Reason
	if v != nil || !errors.As(err, &r) || r.Code != reason.Stopped {
		t.Errorf("got %v, %v", v, err)
	}
}

// One folder, and two osimages that start nodes from it in different ways. The files
// have the name of only one of them.
func TestTheNameOfWhatRuns(t *testing.T) {
	const dir = "/install/netboot/shared"
	for _, c := range []struct {
		what      string
		statelite bool // The node was started so.
		third     bool // Another statelite osimage has the folder too.
		runs, why string
	}{
		{"it was started the other way", true, false, "the-statelite", ""},
		{"nobody can tell which one", true, true, "", ""},
		{"it was started the way that is assigned", false, false, "rocky9.6-x86_64-netboot-compute.20261218-1", "packed-again"},
		{"its files have no name", false, false, "rocky9.6-x86_64-netboot-compute.20261218-1", "packed-again"},
	} {
		src := odd{Cluster: demo.New(time.Now(), 40),
			image: func(i *cluster.Image) {
				switch i.Name {
				case "rocky9.6-x86_64-netboot-compute.20261218-1":
					i.RootImgDir = dir
				case "rocky9.6-x86_64-netboot-gpu.20261201-1":
					i.Name, i.Provmethod, i.RootFS, i.RootImgDir = "the-statelite", "statelite", "ramdisk", dir
				case "rocky9.6-x86_64-netboot-gpu.20261222-1":
					if c.third {
						i.Name, i.Provmethod, i.RootImgDir = "a-third", "statelite", dir
					}
				}
			},
			live: func(_ string, r *state.Running) {
				if c.what == "its files have no name" {
					r.Image = ""
				}
				r.ID, r.Root, r.Since = "older", state.Root{Folder: dir, Statelite: c.statelite}, time.Now().Add(-90*24*time.Hour)
			},
		}
		v, err := look.Look(t.Context(), src, look.Options{Range: "c001"})
		if err != nil {
			t.Fatal(err)
		}
		n, why := v.Nodes[0], ""
		if n.Why != nil {
			why = n.Why.Error()
		}
		if n.State != state.Reboot || n.Runs != c.runs || why != c.why {
			t.Errorf("%s: %s, runs %q, %s", c.what, n.State, n.Runs, why)
		}
	}
}
