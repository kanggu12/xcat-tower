//go:build linux

package deploy

import (
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/kanggu12/xcat-tower/internal/core/fact"
	"github.com/kanggu12/xcat-tower/internal/core/queue"
	"github.com/kanggu12/xcat-tower/internal/core/reason"
	"github.com/kanggu12/xcat-tower/internal/core/rollout"
	"github.com/kanggu12/xcat-tower/internal/core/settings"
	"github.com/kanggu12/xcat-tower/internal/core/task"
	"github.com/kanggu12/xcat-tower/internal/engine/look"
)

// goals writes them in a line each, in the order of the names.
func goals(all map[string]Goal) []string {
	var lines []string
	for n, g := range all {
		line := n + " " + g.Image
		if g.Why != nil {
			line = n + ": " + g.Why.Error()
		}
		lines = append(lines, strings.TrimSpace(line+" "+g.Had+" "+g.Ran))
	}
	slices.Sort(lines)
	return lines
}

func TestBackAndAgain(t *testing.T) {
	s := newScene()
	for _, n := range []string{"n1", "n2", "n3", "n4", "n5", "n6", "n7", "n8", "n9"} {
		s.add(n, "new", "new", nil)
	}
	s.v.Nodes[3].Assigned = "arm"
	s.v.Nodes[4].Assigned = "old"
	p := &rollout.Plan{Assign: true, Nodes: []rollout.Node{
		{Name: "n1", To: "new", Had: "arm", Ran: "old", RanID: "id-old"}, // What it ran is what it goes back to.
		{Name: "n2", To: "new", Had: "old"},                              // It was off.
		{Name: "n3", To: "new", Had: "old", Ran: "old", RanID: "id-from-before"},
		{Name: "n4", To: "new", Had: "old", Ran: "old", RanID: "id-old"},
		{Name: "n5", To: "new", Had: "old", Ran: "old", RanID: "id-old"},
		{Name: "n6", To: "new"},
		{Name: "n7", To: "new", Had: "old", Ran: "new", RanID: "id-new", Stay: true},
		{Name: "n8", To: "new", Had: "old", Ran: "old", RanID: "id-old"},
		{Name: "n9", To: "new", Had: "old", Ran: "old", RanID: "id-old"},
		{Name: "gone", To: "new", Had: "old", Ran: "old", RanID: "id-old"},
	}}
	r := rollout.Fold(p, []task.Event{
		{What: task.Goes, To: "ready", Nodes: []string{"n1", "n2", "n3", "n4", "n5", "n6", "n7", "gone"}},
		{What: task.Goes, To: "skipped", Nodes: []string{"n8"}},
	})
	is(t, goals(Back(p, r, s.v, s.g.Packed)), "n1 old", "n2 old", "n3: no-way-back: new", "n4: assigned-other: arm", "n5 old", "n6: no-way-back: new", "n7 old")
	r.Add(task.Event{What: task.Goes, To: "failed", Nodes: []string{"n1"}})
	is(t, goals(Again(p, r)), "n1 new arm old", "n8 new old old")
}

// A node that has failed and was left out is not said to be as it should.
func TestANodeThatWasLeftOut(t *testing.T) {
	s := newScene()
	out := func(why string) func(n *look.Node) {
		return func(n *look.Node) {
			n.Queue = fact.Some(queue.Node{State: "IDLE+DRAIN", Reason: why, Jobs: fact.Some(0)})
		}
	}
	s.add("n1", "new", "new", out("xcat-tower t3: deploy [root@now]"))
	s.add("n2", "new", "new", out("bad fan [ann@now]"))
	_, got, err := s.make(t, want(task.Deploy, "new"))
	if err != nil {
		t.Fatal(err)
	}
	is(t, got, "n1 to=new again", "n2: already")
}

func TestWhatIsLeftOutMeans(t *testing.T) {
	left := func(codes ...string) (all []Left) {
		for _, c := range codes {
			all = append(all, Left{"n", reason.New(c, "")})
		}
		return all
	}
	for _, c := range []struct {
		kind  string
		left  []Left
		worst Weight
		fine  bool
	}{
		{task.Deploy, nil, Fine, false},
		{task.Deploy, left(reason.Already, reason.Protected), Kept, true},
		{task.Deploy, left(reason.Protected, reason.NodeArch), Missed, false},
		{task.Deploy, left(reason.Already, reason.SameName), Unread, true},
		{task.PowerOff, left(reason.IsOff), Fine, true},
		{task.Ready, left(reason.IsOff), Missed, false},
		{task.Ready, []Left{{"n", fmt.Errorf("no such file")}}, Unread, false},
	} {
		p := &Plan{Kind: c.kind, Left: c.left}
		if worst, fine := p.Worst(); worst != c.worst || fine != c.fine {
			t.Errorf("%s %v: got %d, %v", c.kind, c.left, worst, fine)
		}
	}
}

func TestCommands(t *testing.T) {
	set := settings.Default()
	set.Profile = map[string]settings.Profile{
		"gpu": {Leave: []string{"fs-off"}, Steps: []string{"fs", "far"}},
		"pdu": {Power: settings.Power{On: []string{"pdu", "on", "{nodes}"}, Off: []string{"pdu", "off", "{nodes}"}}},
		"own": {Power: settings.Power{Reboot: []string{"cycle", "{nodes}"}}},
	}
	set.Step = map[string]settings.Step{"fs-off": {Run: "umount /data"}, "fs": {Check: "mountpoint /data", Script: "/etc/fs.sh"}, "far": {Here: []string{"add", "{nodes}"}}}
	some := []rollout.Node{
		{Name: "n1", To: "a", Mgt: "ipmi", Well: true, Profile: "gpu"}, {Name: "n2", To: "a", Mgt: "ipmi", Well: true, UEFI: true, Profile: "gpu"},
		{Name: "n3", To: "a", Mgt: "openbmc", Profile: "gpu"}, {Name: "n4", To: "b", Mgt: "kvm", Well: true, Outside: true},
		{Name: "n5", To: "b", Stay: true, Well: true, Mgt: "ipmi"}, {Name: "n6", To: "b", ByHand: true, Well: true}, {Name: "n7", To: "b", Mgt: "hmc", Well: true, Apart: "bad fan"},
		{Name: "n8", To: "b", Mgt: "pdu", Profile: "pdu"}, {Name: "n9", To: "b", Mgt: "pdu", Profile: "pdu", Well: true},
	}
	lines := func(p rollout.Plan, kind string, some ...rollout.Node) (all []string) {
		p.Nodes = some
		for _, c := range (&Plan{Plan: &p, Kind: kind}).Commands(set, func(n string) string { return "x" + n }, "") {
			line := c.Line
			if c.Within {
				line = strings.Join(c.Nodes, ",") + "$ " + line
			}
			if c.Step != "" {
				line = c.Step + ": " + line
			}
			all = append(all, line)
		}
		return all
	}
	// Slurm shows the note, so the plan does as well.
	if all := (&Plan{Plan: &rollout.Plan{Drain: true, Nodes: some[:1]}, Kind: task.Deploy}).Commands(set, func(n string) string { return n }, "new driver"); !strings.HasSuffix(all[0].Line, `Reason="xcat-tower tN: new driver"`) {
		t.Errorf("got %q", all[0].Line)
	}
	is(t, lines(rollout.Plan{Drain: true, Assign: true, Boot: true, Back: true}, task.Deploy, some...),
		`scontrol update NodeName=xn[1-3],xn8,xn9 State=DRAIN Reason="xcat-tower tN: deploy"`,
		"nodeset n1-n3 osimage=a", "nodeset n4-n9 osimage=b", "fs-off: n1,n2$ umount /data", "rsetboot n1,n3 net", "rsetboot n2 net -u", "rpower n1-n4 boot", "rnetboot n7",
		"rpower n9 boot", "pdu on n8", "fs: n1,n2,n3$ /etc/fs.sh", "far: add n1-n3", "scontrol update NodeName=xn[1-3],xn8,xn9 State=RESUME")
	is(t, lines(rollout.Plan{Assign: true}, task.Assign, some[3:]...), "nodeset n4-n9 osimage=b")
	is(t, lines(rollout.Plan{Off: true}, task.PowerOff, some[0], some[2], some[7]), "fs-off: n1$ umount /data", "n1$ systemctl poweroff", "rpower n3 off", "pdu off n8")
	is(t, lines(rollout.Plan{Boot: true}, task.PowerOn, rollout.Node{Name: "n1", Mgt: "ipmi", Disk: true}, rollout.Node{Name: "n2", Mgt: "fsp", Disk: true}), "rpower n1,n2 boot")
	is(t, lines(rollout.Plan{Boot: true}, task.Reboot, rollout.Node{Name: "n1", Mgt: "ipmi", Well: true, Profile: "own"}), "rsetboot n1 net", "cycle n1")
}
