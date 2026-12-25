//go:build linux

package deploy

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/kanggu12/xcat-tower/internal/core/cluster"
	"github.com/kanggu12/xcat-tower/internal/core/fact"
	"github.com/kanggu12/xcat-tower/internal/core/image"
	"github.com/kanggu12/xcat-tower/internal/core/queue"
	"github.com/kanggu12/xcat-tower/internal/core/reason"
	"github.com/kanggu12/xcat-tower/internal/core/rollout"
	"github.com/kanggu12/xcat-tower/internal/core/settings"
	"github.com/kanggu12/xcat-tower/internal/core/state"
	"github.com/kanggu12/xcat-tower/internal/core/task"
	"github.com/kanggu12/xcat-tower/internal/engine/look"
	"github.com/kanggu12/xcat-tower/internal/machine/xcat"
)

// ground is a management node that does not exist.
type ground struct {
	site    map[string]string
	ranges  map[string][]string
	members map[string]string
	stale   map[string]error // Of images that were not packed again.
	lacks   map[string]error // Of service nodes, about "new".
	asked   []xcat.Errand
	mu      sync.Mutex
}

func (g *ground) Served(_ context.Context, e xcat.Errand) xcat.Served {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.asked = append(g.asked, e)
	all := xcat.Served{Loads: map[xcat.LoadedBy]error{}}
	for _, i := range e.Images {
		all.Loads[xcat.LoadedBy{TFTP: i.TFTP, Image: i.Name}] = g.lacks[e.Server]
	}
	return all
}

func (g *ground) Site(context.Context) (map[string]string, error) { return g.site, nil }
func (g *ground) Range(_ context.Context, r string) ([]string, error) {
	if some, ok := g.ranges[r]; ok {
		return some, nil
	}
	return nil, fmt.Errorf("no such range: %s", r)
}
func (g *ground) Members(context.Context) (map[string]string, error) { return g.members, nil }
func (g *ground) Packed(i cluster.Image) xcat.Packed {
	if i.Name == "bare" {
		return xcat.Packed{ID: fact.None[string]()}
	}
	return xcat.Packed{ID: fact.Some("id-" + i.Name), Size: 1 << 30}
}
func (g *ground) Copies(_ string, i cluster.Image, _ time.Time) error { return g.stale[i.Name] }
func (g *ground) Stamps(i cluster.Image) (map[string]string, error) {
	return map[string]string{"kernel": "of " + i.Name}, nil
}

// scene is a view of a cluster, and what is known besides.
type scene struct {
	v    *look.View
	p    *Planner
	g    *ground
	bad  map[string]error // Of images that must not be used.
	made map[string]*image.Record
	seen map[string]bool
	has  map[string]string
}

func newScene() *scene {
	s := &scene{bad: map[string]error{}, made: map[string]*image.Record{}, seen: map[string]bool{}, has: map[string]string{},
		g: &ground{site: map[string]string{"tftpdir": "/tftpboot"}, ranges: map[string][]string{}, members: map[string]string{}}}
	s.v = &look.View{Scheduler: "slurm", Images: map[string]look.Image{}}
	for name, prov := range map[string]string{"old": "netboot", "new": "netboot", "disk": "install", "arm": "netboot"} {
		i := look.Image{Image: cluster.Image{Name: name, Provmethod: prov, Arch: "x86_64"}}
		if name == "arm" {
			i.Arch = "aarch64"
		}
		if i.Packs() {
			i.Packed.ID = fact.Some("id-" + name)
		}
		s.v.Images[name] = i
	}
	set := settings.Default()
	set.Fill()
	s.p = &Planner{Machine: s.g, Settings: set, Host: "mn.cluster",
		Stays:  func(_ context.Context, name string) error { return s.bad[name] },
		Record: func(name string) (*image.Record, error) { return s.made[name], nil },
		Seen:   func() (map[string]bool, error) { return s.seen, nil },
		Taken:  func() (map[string]string, error) { return s.has, nil },
	}
	return s
}

// add puts a node there that runs an image and is assigned one. It is off when it runs none.
func (s *scene) add(name, runs, assigned string, change func(n *look.Node)) {
	n := look.Node{Node: cluster.Node{Name: name, Arch: "x86_64", Mgt: "ipmi", Assigned: assigned}, Runs: runs, Starts: fact.Some(true), State: state.Reboot,
		Boot: xcat.Boot{Image: fact.Some(assigned)}, Queue: fact.Some(queue.Node{State: "IDLE", Jobs: fact.Some(0)})}
	if runs == "" {
		n.Running, n.State = fact.Unknown[state.Running](reason.New(reason.Silent, "")), state.Off
		n.Power = fact.Some(false)
	} else {
		n.Running = fact.Some(state.Running{Image: runs, ID: "id-" + runs, BootID: "b-" + name})
		if runs == assigned {
			n.State = state.Same
		}
	}
	if change != nil {
		change(&n)
	}
	s.v.Nodes = append(s.v.Nodes, n)
}

// make is the plan in a line for each node: "n1 to=new", "n2: protected: login node".
func (s *scene) make(t *testing.T, w Want) (*Plan, []string, error) {
	t.Helper()
	p, err := s.p.Make(t.Context(), s.v, w)
	if err != nil {
		return nil, nil, err
	}
	var all []string
	for _, n := range p.Nodes {
		line := n.Name + " to=" + n.To
		for _, x := range []struct {
			word string
			is   bool
		}{{"by-hand", n.ByHand}, {"stay", n.Stay}, {"disk", n.Disk}, {"outside", n.Outside}, {"again", n.Again}, {"cut", n.Cut}, {"first", n.First}} {
			if x.is {
				line += " " + x.word
			}
		}
		all = append(all, line)
	}
	for _, l := range p.Left {
		all = append(all, l.Name+": "+l.Why.Error())
	}
	return p, all, nil
}

func is(t *testing.T, got []string, want ...string) {
	t.Helper()
	if !slices.Equal(got, want) {
		t.Errorf("got\n  %s\nwant\n  %s", strings.Join(got, "\n  "), strings.Join(want, "\n  "))
	}
}

// Nodes behind a service node need one that answers, and it has to have the image, or get it.
func TestAPlanWithServiceNodes(t *testing.T) {
	lacks := map[string]error{"sn2": reason.New(reason.ServerLacks, "sn2"), "sn3": reason.New(reason.NoKernel, "new")}
	made := func(site map[string]string) *scene {
		s := newScene()
		s.g.site, s.g.lacks = site, lacks
		s.v.Servers = map[string]error{"sn1": nil, "sn2": nil, "sn3": nil, "sn4": reason.New(reason.SSH, "timed out")}
		for name, servers := range map[string][]string{"n1": {"sn1"}, "n2": {"sn2"}, "n3": {"sn2", "sn4"}, "n4": {"sn4"}, "n5": {"10.1.1.1"}, "n6": nil, "n7": {"sn3"}} {
			s.add(name, "old", "old", func(n *look.Node) { n.Servers = servers })
		}
		slices.SortFunc(s.v.Nodes, func(a, b look.Node) int { return strings.Compare(a.Name, b.Name) })
		return s
	}
	cargo := func(p *Plan) (all []string) {
		for _, c := range p.Cargo {
			all = append(all, c.Image+" to "+c.Server+" for "+strings.Join(c.Nodes, ","))
		}
		return all
	}

	s := made(map[string]string{"sharedtftp": "0"})
	s.p.Settings.Rollout.ServerFanout = 7
	p, got, err := s.make(t, want(task.Deploy, "new"))
	if err != nil {
		t.Fatal(err)
	}
	is(t, got, "n1 to=new", "n2 to=new", "n3 to=new", "n5 to=new", "n6 to=new", "n7 to=new", "n4: server-silent: sn4")
	is(t, cargo(p), "new to sn2 for n2,n3", "new to sn3 for n7")
	if !p.Copies || p.ServerFanout != 7 || !slices.Equal(p.Nodes[2].Servers, []string{"sn2", "sn4"}) || len(p.Nodes[3].Servers) > 0 {
		t.Errorf("got %+v", p.Plan)
	}
	if len(s.g.asked) != 3 || s.g.asked[0].Images[0].TFTP != "/tftpboot" {
		t.Errorf("asked %+v", s.g.asked)
	}
	if w := p.Weight(p.Left[0]); w != Missed {
		t.Errorf("weight %d", w)
	}

	// The kernel was made again and the image not packed: that is not copied.
	s = made(map[string]string{"sharedtftp": "0"})
	s.g.stale = map[string]error{"new": reason.New(reason.NewKernel, "new")}
	if _, got, err = s.make(t, want(task.Deploy, "new")); err != nil {
		t.Fatal(err)
	}
	is(t, got, "n1 to=new", "n2: new-kernel: new", "n3: new-kernel: new", "n4: server-silent: sn4", "n5: new-kernel: new", "n6: new-kernel: new", "n7: new-kernel: new")

	// All have one folder: then nothing is copied, and one that has not mounted it is left out.
	s = made(map[string]string{"installloc": "/install"})
	s.g.lacks = map[string]error{"sn2": lacks["sn2"]} // The kernels are here, and are not looked at there.
	if p, got, err = s.make(t, want(task.Deploy, "new")); err != nil {
		t.Fatal(err)
	}
	is(t, got, "n1 to=new", "n5 to=new", "n6 to=new", "n7 to=new", "n2: server-lacks: sn2", "n3: server-lacks: sn2", "n4: server-silent: sn4")
	if p.Copies || len(p.Cargo) > 0 || s.g.asked[0].Images[0].TFTP != "" {
		t.Errorf("copies %v %v, asked %+v", p.Copies, p.Cargo, s.g.asked[0])
	}

	// Only the kernels are copied where each has a folder of its own for them.
	s = made(map[string]string{"installloc": "/install", "sharedtftp": "0"})
	s.g.lacks = map[string]error{"sn3": lacks["sn3"]}
	if p, _, err = s.make(t, want(task.Deploy, "new")); err != nil || !p.Copies {
		t.Error(err, p.Copies)
	}
	is(t, cargo(p), "new to sn3 for n7")

	// Without an image, too, a node starts only by one that answers.
	s = made(nil)
	if p, got, err = s.make(t, want(task.Reboot, "")); err != nil || len(s.g.asked) > 0 {
		t.Fatal(err, s.g.asked)
	}
	is(t, got[len(got)-1:], "n4: server-silent: sn4")
	if p.Copies {
		t.Error("it copies")
	}
}

func want(kind, image string) Want { return Want{Kind: kind, Image: image, Canary: -1, Now: -1} }

func TestWhoIsDeployed(t *testing.T) {
	s := newScene()
	s.p.Settings.Protect = []settings.Protect{{Nodes: "login", Block: []string{"image"}, Reason: "people are on it"}}
	s.p.Settings.Profile = map[string]settings.Profile{"hand": {Boot: "by-hand"}}
	s.g.ranges["login"], s.g.members["n04"] = []string{"n10"}, "hand"
	s.seen["n13"] = true
	s.add("n01", "old", "old", nil)
	s.add("n02", "new", "new", nil)
	s.add("n03", "new", "old", nil)
	s.add("n04", "old", "old", nil)
	s.add("n05", "old", "old", func(n *look.Node) { n.Mgt = "pdu2" })
	s.add("n06", "new", "new", func(n *look.Node) { n.State = state.Settings })
	s.add("n07", "old", "old", func(n *look.Node) { n.Queue = fact.None[queue.Node]() })
	s.add("n08", "old", "old", func(n *look.Node) { n.Queue = fact.Unknown[queue.Node](reason.New(reason.SameName, "n08")) })
	s.add("n09", "x", "old", func(n *look.Node) { n.Running = fact.Some(state.Running{Disk: true}) })
	s.add("n10", "old", "old", nil)
	s.add("n11", "old", "disk", nil)
	s.add("n12", "", "old", nil)
	s.add("n13", "", "old", nil)
	s.add("n14", "old", "old", func(n *look.Node) { n.Arch = "ppc64le" })
	s.add("n15", "old", "old", func(n *look.Node) { n.Boot.Image = fact.Unknown[string](reason.New(reason.OnServiceN, "sn1")) })
	s.add("mn", "old", "old", nil)
	s.add("sn1", "old", "old", func(n *look.Node) { n.Groups = []string{"all", "service"} })
	s.add("sw1", "", "", func(n *look.Node) { n.Mgt = "switch" })
	p, got, err := s.make(t, want(task.Deploy, "new"))
	if err != nil {
		t.Fatal(err)
	}
	is(t, got, "n01 to=new", "n03 to=new stay", "n04 to=new by-hand", "n05 to=new by-hand", "n06 to=new again", "n13 to=new",
		"n02: already", "n07: unscheduled", "n08: same-name: n08", "n09: on-disk", "n10: protected: people are on it", "n11: installs: disk", "n12: unseen",
		"n14: node-arch: ppc64le", "n15: on-service-node: sn1", "mn: management-node", "sn1: service-node", "sw1: device")
	if !p.Drain || !p.Assign || !p.Boot || !p.Back || p.Canary != 1 || p.StopAfter != 1 || p.Fanout != 25 || p.DrainAhead != 50 {
		t.Errorf("got %+v", p.Plan)
	}
	if n := p.Nodes[0]; n.Had != "old" || n.Ran != "old" || n.RanID != "id-old" || n.ToID != "id-new" || n.Boot != "b-n01" || !n.Well || n.TFTP != "/tftpboot" {
		t.Errorf("got %+v", n)
	}
	if p.Files["new"]["kernel"] != "of new" || p.Size["new"] != 1<<30 {
		t.Errorf("got %v, %v", p.Files, p.Size)
	}
	w := want(task.Deploy, "new")
	w.Again, w.Unscheduled, w.Unseen = true, true, true
	_, got, _ = s.make(t, w)
	is(t, got[:10], "n01 to=new again", "n02 to=new again", "n03 to=new again", "n04 to=new by-hand again", "n05 to=new by-hand again", "n06 to=new again",
		"n07 to=new outside again", "n12 to=new again", "n13 to=new again", "n08: same-name: n08")

	// Only the name in the database is of interest to one that assigns.
	_, got, _ = s.make(t, want(task.Assign, "new"))
	is(t, got[:6], "n01 to=new outside", "n03 to=new outside", "n04 to=new by-hand outside", "n05 to=new by-hand outside", "n07 to=new outside", "n08 to=new outside")
	is(t, got[7:9], "n02: already", "n06: already")
	// One that a task has left out runs the right image and does not work. Where nodes stay
	// out until the site gives them back, that is another matter.
	s = newScene()
	marked := func(n *look.Node) {
		n.Queue = fact.Some(queue.Node{State: "IDLE+DRAIN", Reason: "xcat-tower t3: deploy [root@now]", Jobs: fact.Some(0)})
	}
	s.add("n01", "new", "new", marked)
	s.add("n02", "new", "new", marked)
	s.add("n03", "old", "new", nil)
	s.p.Ready = func(task, node string) bool { return task == "t3" && node == "n02" }
	_, got, _ = s.make(t, want(task.Deploy, "new"))
	is(t, got, "n01 to=new again", "n03 to=new", "n02: already")
	_, got, _ = s.make(t, want(task.Assign, "new"))
	is(t, got, "n01: already", "n02: already", "n03: has-it")
}

func TestImagesThatCannotBeUsed(t *testing.T) {
	s := newScene()
	s.add("n1", "old", "old", nil)
	s.bad["old"] = reason.New(reason.BeingDeleted, "old")
	s.made["arm"] = &image.Record{Rejected: "no driver"}
	s.v.Images["half"] = look.Image{Image: cluster.Image{Name: "half", Provmethod: "netboot"}}
	s.made["half"] = &image.Record{}
	s.v.Images["bare"] = look.Image{Image: cluster.Image{Name: "bare", Provmethod: "netboot", RootImgDir: "/install/bare"}}
	for name, want1 := range map[string]string{"none": "undefined: none", "disk": "not-loaded: install", "old": "being-deleted: old", "arm": "rejected: no driver", "half": "unfinished: half",
		"bare": "not-packed: bare"} {
		if _, _, err := s.make(t, want(task.Deploy, name)); err == nil || err.Error() != want1 {
			t.Errorf("%s: got %v", name, err)
		}
	}
	// It could be copied to where nodes load it, and would not belong to what is packed.
	s.g.stale = map[string]error{"new": reason.New(reason.NewKernel, "new")}
	if p, got, err := s.make(t, want(task.Deploy, "new")); err != nil || len(p.Nodes) != 0 || len(got) != 1 || got[0] != "n1: new-kernel: new" {
		t.Errorf("got %q, %v", got, err)
	}
	s.g.stale = nil
	// Without the scheduler nobody knows whether there are jobs. To assign ends none.
	s.v.QueueErr = reason.New(reason.NoSlurm, "")
	if _, _, err := s.make(t, want(task.Deploy, "new")); !errors.Is(err, s.v.QueueErr) {
		t.Errorf("got %v", err)
	}
	if _, got, err := s.make(t, want(task.Assign, "new")); err != nil || len(got) != 1 {
		t.Errorf("got %q, %v", got, err)
	}
}

func TestWhoIsSwitched(t *testing.T) {
	s := newScene()
	s.p.Settings.Protect = []settings.Protect{{Nodes: "login", Block: []string{"image"}, Reason: "a"}, {Nodes: "store", Block: []string{"image", "power"}, Reason: "it has the files"}}
	s.g.ranges["login"], s.g.ranges["store"] = []string{"n1"}, []string{"n2"}
	s.seen["n4"] = true
	s.add("n1", "old", "old", nil)
	s.add("n2", "old", "old", nil)
	s.add("n3", "", "old", nil)
	s.add("n4", "", "old", func(n *look.Node) { n.Boot.Image = fact.Some("new") })
	s.add("n5", "", "old", func(n *look.Node) { n.Power = fact.Some(true) })
	s.add("n6", "x", "disk", func(n *look.Node) { n.Running = fact.Some(state.Running{Disk: true, BootID: "b"}) })
	s.add("n7", "", "old", func(n *look.Node) { n.Mgt = "" })
	s.add("n8", "", "old", func(n *look.Node) { n.Power = fact.Unknown[bool](reason.New(reason.Refused, "timeout")) })
	p, got, err := s.make(t, want(task.PowerOn, ""))
	if err != nil {
		t.Fatal(err)
	}
	is(t, got, "n3 to= disk again", "n4 to=new again", "n8 to= disk again", "n1: is-on", "n2: protected: it has the files", "n5: is-on", "n6: is-on", "n7: no-start")
	if p.Assign || !p.Boot || !p.Drain || !p.Back || p.Off || p.Canary != 0 {
		t.Errorf("got %+v", p.Plan)
	}
	_, got, _ = s.make(t, want(task.Reboot, ""))
	is(t, got, "n1 to=old again", "n3 to= disk again", "n4 to=new again", "n5 to= disk again", "n6 to= disk again", "n8 to= disk again", "n2: protected: it has the files", "n7: no-start")
	p, got, _ = s.make(t, want(task.PowerOff, ""))
	is(t, got, "n1 to=", "n5 to=", "n6 to=", "n8 to=", "n2: protected: it has the files", "n3: is-off", "n4: is-off", "n7: is-off")
	if p.Boot || !p.Off || p.Back || !p.Drain {
		t.Errorf("got %+v", p.Plan)
	}
}

// Who restarts nodes has to see that some of them get no jobs afterwards either.
func TestWhoIsKeptOut(t *testing.T) {
	s := newScene()
	for name, why := range map[string]string{"n1": "bad fan [ann@now]", "n2": "xcat-tower t3: power off [root@now]", "n3": ""} {
		s.add(name, "old", "old", func(n *look.Node) {
			n.Queue = fact.Some(queue.Node{State: "IDLE+DRAIN", Reason: why, Jobs: fact.Some(0)})
		})
	}
	s.add("n4", "old", "old", nil)
	p, _, err := s.make(t, want(task.Reboot, ""))
	if err != nil {
		t.Fatal(err)
	}
	for _, n := range p.Nodes {
		if want := map[string]string{"n1": "bad fan", "n3": "IDLE+DRAIN"}[n.Name]; n.Apart != want {
			t.Errorf("%s: got %q", n.Name, n.Apart)
		}
	}
}

func TestWhoIsRecovered(t *testing.T) {
	s := newScene()
	in := func(state, why string) func(n *look.Node) {
		return func(n *look.Node) {
			n.Queue = fact.Some(queue.Node{State: state, Reason: why, Jobs: fact.Some(0)})
		}
	}
	s.has["n6"] = "t9"
	s.add("n1", "old", "old", nil)
	s.add("n2", "old", "old", in("DOWN", "Node unexpectedly rebooted [slurm@now]"))
	s.add("n3", "old", "old", in("IDLE+DRAIN", "xcat-tower t3: power off [root@now]"))
	s.add("n4", "old", "old", in("IDLE+DRAIN", "bad fan [ann@now]"))
	s.add("n5", "old", "old", in("DOWN", "bad fan [ann@now]"))
	s.add("n6", "old", "old", in("IDLE+DRAIN", "xcat-tower t9: deploy [root@now]"))
	s.add("n7", "", "old", in("DOWN", "Not responding"))
	s.add("out", "old", "old", func(n *look.Node) { n.Queue = fact.None[queue.Node]() })
	s.add("odd", "old", "old", func(n *look.Node) { n.Queue = fact.Unknown[queue.Node](reason.New(reason.NotListed, "")) })
	s.add("n8", "old", "new", func(n *look.Node) { // Steps do not make it run its image.
		in("IDLE+DRAIN", "xcat-tower t3: deploy [root@now]")(n)
		n.State, n.Why = state.Different, reason.New(reason.Runs, "old")
	})
	left := func(state state.State) func(n *look.Node) {
		return func(n *look.Node) {
			in("DOWN+DRAIN", "xcat-tower t3: deploy [root@now]")(n)
			n.State = state
		}
	}
	s.add("n9", "old", "new", left(state.Reboot)) // It has started right after it was assigned the other one.
	s.add("n10", "", "new", func(n *look.Node) {
		left(state.Disk)(n) // It should have loaded its image.
		n.Running = fact.Some(state.Running{BootID: "b2", Disk: true})
	})
	s.add("n11", "", "disk", func(n *look.Node) {
		left(state.Disk)(n) // It is where it belongs.
		n.Running = fact.Some(state.Running{BootID: "b2", Disk: true})
	})
	s.add("n12", "old", "old", left(state.Settings))
	// Only its next start would give it something else.
	s.add("n13", "old", "old", left(state.Misplaced))
	s.add("n14", "arm", "old", left(state.Misplaced))
	// A power cut has restarted them, and no task has to do with it. What they came up with counts all the same.
	onDisk := fact.Some(state.Running{BootID: "b2", Disk: true})
	cut := func(state state.State, disk bool) func(n *look.Node) {
		return func(n *look.Node) {
			in("DOWN", "Node unexpectedly rebooted [slurm@now]")(n)
			if n.State = state; disk {
				n.Running = onDisk
			}
		}
	}
	s.add("n15", "", "new", cut(state.Disk, true))
	s.add("n16", "", "disk", cut(state.Disk, true))
	s.add("n17", "old", "new", cut(state.Different, false))
	s.add("n18", "old", "new", cut(state.Reboot, false)) // It was assigned the other one after that.
	s.add("n19", "old", "old", cut(state.Unknown, false))
	s.add("n20", "old", "new", cut(state.Unknown, false))
	p, got, err := s.make(t, want(task.Recover, ""))
	if err != nil {
		t.Fatal(err)
	}
	is(t, got, "n2 to=old", "n3 to=old", "n11 to=", "n12 to=old", "n13 to=old", "n16 to=", "n18 to=old", "n19 to=old",
		"n1: works", "n4: kept-out: bad fan", "n5: kept-out: bad fan", "n6: in-task: t9", "n7: is-off", "out: outside", "odd: not-listed", "n8: runs: old", "n9: runs: old", "n10: on-disk",
		"n14: runs: arm", "n15: on-disk", "n17: runs: old", "n20: runs: old")
	if p.Assign || p.Boot || p.Off || !p.Drain || !p.Back {
		t.Errorf("got %+v", p.Plan)
	}
	s.p.Settings.Profile = map[string]settings.Profile{"c": {Steps: []string{"fs"}}}
	s.g.members["n1"] = "c"
	p, got, _ = s.make(t, want(task.Ready, ""))
	is(t, got[:2], "n1 to=old outside", "n2: no-steps")
	if p.Drain || p.Back {
		t.Errorf("got %+v", p.Plan)
	}
}

// What another task has done is taken back, or done again, node by node.
func TestGoals(t *testing.T) {
	s := newScene()
	s.add("n1", "new", "new", nil)
	s.add("n2", "old", "new", nil)
	s.add("n3", "new", "new", nil)
	w := want(task.Rollback, "")
	w.Goals = map[string]Goal{"n1": {Image: "old", Had: "arm", Ran: "arm", RanID: "id-arm"}, "n2": {Image: "old"}, "n3": {Why: reason.New(reason.NoWayBack, "new")}}
	p, got, err := s.make(t, w)
	if err != nil {
		t.Fatal(err)
	}
	is(t, got, "n1 to=old", "n2 to=old stay", "n3: no-way-back: new")
	if n := p.Nodes[0]; n.Had != "arm" || n.Ran != "arm" || n.RanID != "id-arm" || p.Canary != 0 {
		t.Errorf("got %+v", n)
	}
}

// A node did not answer when it got its new image, and has failed with it. It is tried again,
// and then somebody wants it back as it was before either.
func TestBackAfterATry(t *testing.T) {
	s := newScene()
	s.add("n1", "new", "new", func(n *look.Node) {
		n.Queue = fact.Some(queue.Node{State: "IDLE+DRAIN", Reason: "xcat-tower t1: deploy [root@now]", Jobs: fact.Some(0)})
	})
	first := &rollout.Plan{Assign: true, Nodes: []rollout.Node{{Name: "n1", To: "new", ToID: "id-new", Had: "old"}}}
	w := want(task.Deploy, "")
	w.Goals = Again(first, rollout.Fold(first, []task.Event{{What: task.Goes, To: "failed", Nodes: []string{"n1"}}}))
	p, _, err := s.make(t, w)
	if err != nil {
		t.Fatal(err)
	}
	r := rollout.Fold(p.Plan, []task.Event{{What: task.Goes, To: "ready", Nodes: []string{"n1"}}})
	s.v.Nodes[0].Queue = fact.Some(queue.Node{State: "IDLE", Jobs: fact.Some(0)})
	is(t, goals(Back(p.Plan, r, s.v, s.g.Packed)), "n1 old")
}

func TestWhoGoesFirst(t *testing.T) {
	s := newScene()
	for i := range 80 {
		s.add(fmt.Sprintf("n%02d", i), "old", "old", func(n *look.Node) {
			if i < 3 {
				n.Queue = fact.Some(queue.Node{State: "MIXED", Jobs: fact.Some(2)})
			}
			n.StatusAt = time.Date(2026, 12, 24, 13, 45, 16, 0, time.UTC)
		})
	}
	w := want(task.Deploy, "new")
	w.First, w.Now, w.Fanout = []string{"n05", "n07"}, 3, 40
	p, got, err := s.make(t, w)
	if err != nil || p.Canary != 2 || p.StopAfter != 5 || p.Fanout != 40 || p.DrainAhead != 80 || p.Busy() != 3 || p.Nodes[0].StatusAt != "12-24-2026 13:45:16" {
		t.Fatalf("got %+v, %v", p, err)
	}
	is(t, got[:6], "n00 to=new cut", "n01 to=new cut", "n02 to=new cut", "n03 to=new", "n04 to=new", "n05 to=new first")
	w.Now = 4
	if _, _, err := s.make(t, w); err == nil || err.Error() != "count: 3" {
		t.Errorf("got %v", err)
	}
	w.Now, w.First = -1, []string{"n99"}
	if _, _, err := s.make(t, w); err == nil || err.Error() != "not-first: n99" {
		t.Errorf("got %v", err)
	}
	// Another task was waited for, and has given one of them the image.
	s.add("n80", "new", "new", nil)
	w.First = []string{"n05", "n80"}
	if _, _, err := s.make(t, w); err == nil || err.Error() != "not-first: n80" {
		t.Errorf("got %v", err)
	}
	w.Later = true
	if p, _, err := s.make(t, w); err != nil || p.Canary != 1 || !p.Nodes[5].First {
		t.Errorf("got %+v, %v", p, err)
	}
	w.First = []string{"n80"} // Then it is as if nobody was named.
	if p, _, err := s.make(t, w); err != nil || p.Canary != 1 || slices.ContainsFunc(p.Nodes, func(n rollout.Node) bool { return n.First }) {
		t.Errorf("got %+v, %v", p, err)
	}
}
