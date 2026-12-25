//go:build linux

package report

import (
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/kanggu12/xcat-tower/internal/core/cluster"
	"github.com/kanggu12/xcat-tower/internal/core/fact"
	"github.com/kanggu12/xcat-tower/internal/core/reason"
	"github.com/kanggu12/xcat-tower/internal/core/rollout"
	"github.com/kanggu12/xcat-tower/internal/core/task"
	"github.com/kanggu12/xcat-tower/internal/engine/deploy"
	"github.com/kanggu12/xcat-tower/internal/engine/look"
	"github.com/kanggu12/xcat-tower/internal/machine/store"
)

func same(t *testing.T, got, want string) {
	t.Helper()
	if strings.Trim(got, "\n") != strings.Trim(want, "\n") {
		t.Errorf("got\n%s\nwant\n%s", got, want)
	}
}

func TestAPlan(t *testing.T) {
	p := &deploy.Plan{Kind: task.Deploy, Size: map[string]int64{"new": 1 << 30}, View: &look.View{Nodes: []look.Node{{Node: cluster.Node{Name: "n0"}, Power: fact.Some(false)}}, Images: map[string]look.Image{"old": {Image: cluster.Image{Name: "old"}}}},
		Plan: &rollout.Plan{Assign: true, Drain: true, Boot: true, Canary: 1, Fanout: 25, StopAfter: 2, DrainWait: 24 * time.Hour, Nodes: []rollout.Node{
			{Name: "n0", To: "new", Ran: "old", Had: "old"}, {Name: "n1", To: "new", Ran: "old", Had: "old", Well: true, Busy: true}, {Name: "n2", To: "new", Ran: "old", Had: "old", Well: true, Apart: "broken fan"},
			{Name: "n3", To: "new", Had: "gone"}, {Name: "n4", To: "new", Ran: "new", Had: "old", Well: true, Stay: true},
			{Name: "n5", To: "new", Ran: "old", Well: true, ByHand: true, Outside: true},
		}},
		Left: []deploy.Left{{Name: "n7", Why: reason.New(reason.Already, "")}, {Name: "n8", Why: reason.New(reason.Already, "")}, {Name: "n6", Why: reason.New(reason.Unseen, "")}}}
	var o strings.Builder
	x := Text{W: &o, ASCII: true}
	x.Rollout(p)
	x.Commands([]deploy.Command{{Line: "nodeset n1-n5 osimage=new"}, {Nodes: []string{"n1", "n2"}, Line: "umount /data", Within: true},
		{Nodes: []string{"n1", "n2"}, Line: "mount /data", Within: true, Step: "fs"}, {Nodes: []string{"n1"}, Line: "add n1", Step: "far"}})
	same(t, o.String(), `
deploy  new
  Nodes               6 of 9  n0-n5
  Running             3       old
                      1       new
                      1       unknown
                      1       off
  With jobs           1       will wait up to 24 h for them
  No answer           1       started last
  Not in Slurm        1       it is not known whether they have jobs
  Drained             1       stay out of Slurm afterwards: broken fan
  By hand             1       only assigned. They boot it when someone switches them on
  Running it already  1       only assigned, no reboot
  No way back         2       n3,n4
  Download            4.0G    1.0G each
  Canary              1       then up to 25 at once. Stops after 2 failures
Skipped
  ! n6     it does not answer, and has never been seen running an image. --include-unseen includes it anyway
  # n7,n8  already running it
Commands, run in batches
  nodeset n1-n5 osimage=new
  on n1,n2: umount /data
  on n1,n2, if fs fails: mount /data
  for n1, if far fails: add n1`)
}

// What people are told while a rollout runs, and how it stands in the end.
func TestARollout(t *testing.T) {
	p := &rollout.Plan{Assign: true, Boot: true, Canary: 1}
	for _, n := range []string{"n1", "n2", "n3", "n4", "n5", "n6"} {
		p.Nodes = append(p.Nodes, rollout.Node{Name: n, Well: true})
	}
	var o strings.Builder
	r := NewRolling(Text{W: &o, ASCII: true}, p)
	goes := func(to rollout.State, code, about string, nodes ...string) task.Event {
		return task.Event{What: task.Goes, To: string(to), Nodes: nodes, Code: code, About: about}
	}
	for _, e := range []task.Event{
		{What: task.Started, Owner: 1}, goes(rollout.Booting, "", "", "n1"), goes(rollout.Ready, "", "", "n1"),
		{What: task.Turns, To: string(rollout.Window)}, goes(rollout.Checking, "", "", "n2", "n3", "n4", "n5"),
		goes(rollout.Ready, "", "", "n2", "n3", "n4"), goes(rollout.Failed, reason.NotReady, "fs: not mounted", "n5"),
		{What: task.Hooked, On: rollout.NodeFailed, Code: reason.Refusal, About: "mail: no route"},
		{What: task.Turns, To: string(rollout.Stopping), Code: reason.TooMany, About: "1"},
	} {
		for _, l := range r.Event(e) {
			o.WriteString(l + "\n")
		}
	}
	if got := NewRolling(Text{ASCII: true}, &rollout.Plan{Off: true}).Event(goes(rollout.Ready, "", "", "n1")); len(got) != 1 || got[0] != "  # n1  off" {
		t.Errorf("got %q", got)
	}
	k := &store.Task{Plan: task.Plan{ID: "t7", Kind: task.Deploy}}
	k.Phase, k.Err = string(rollout.Paused), reason.New(reason.TooMany, "1")
	r.Rolled(k)
	for _, l := range r.Event(task.Event{What: task.Asked, About: rollout.Abort, By: "kim"}) {
		o.WriteString(l + "\n")
	}
	if r.Failed() != 0 {
		t.Error("a failure from before counts")
	}
	r.Event(goes(rollout.Skipped, reason.Aborted, "kim", "n6"))
	k.Phase, k.Result, k.Err = "", task.Broke, nil
	k.Began, k.Ended = noon, noon.Add(63*time.Second)
	r.Rolled(k)
	same(t, o.String(), `
  # n1  ready
  The canary nodes are ready. Continuing with the rest.
  # n2-n4  ready
  ! n5  failed  not ready: fs: not mounted
  ! hook node.failed: mail: no route
  No new nodes are started: too many nodes failed: 1
o paused  4 of 6 ready, 1 failed, 1 waiting
  too many nodes failed: 1
  xcat-tower resume t7 continues, and xcat-tower abort t7 ends it
  kim asked it to abort.
! failed  1 min 3 s  4 of 6 ready, 1 failed, 1 skipped
  xcat-tower retry t7 tries those again, and xcat-tower rollback t7 returns all nodes to what they ran before`)
}

func TestWhoHasNodes(t *testing.T) {
	a, b := doing("", true), stopped(rollout.Paused, false)
	a.ID, a.Kind, b.ID, b.Kind = "t9", task.Deploy, "t10", task.PowerOff
	all := map[string]store.Hold{"n1": {Task: a}, "n2": {Task: a}, "n3": {Task: a}, "n7": {Task: b}}
	var o strings.Builder
	Text{W: &o, ASCII: true}.Locks(all, noon.Add(time.Hour))
	same(t, o.String(), `
  TASK  ACTION     NODES  STATE    STARTED  BY
+ t9    deploy     n1-n3  running  1 h ago  me
o t10   power off  n7     paused   1 h ago  me`)
	if got := Holders(all).Error(); got != "taken: t9 (me): n1-n3; t10 (me): n7" {
		t.Errorf("got %s", got)
	}
}

// Whoever has it stop after the canary is not told that the others follow.
func TestWhenTheCanaryIsReady(t *testing.T) {
	for stops, want := range map[bool]string{false: "  The canary nodes are ready. Continuing with the rest.", true: "  The canary nodes are ready."} {
		got := NewRolling(Text{ASCII: true}, &rollout.Plan{Assign: true, Canary: 1, StopThere: stops, Nodes: []rollout.Node{{Name: "n1"}, {Name: "n2"}}}).
			Event(task.Event{What: task.Turns, To: string(rollout.Window)})
		if !slices.Equal(got, []string{want}) {
			t.Errorf("stops %v: got %q", stops, got)
		}
	}
}

// The notes stand below each other, also below a long name.
func TestRows(t *testing.T) {
	var o strings.Builder
	Text{W: &o}.Rows([]Row{{"Assigned", "rocky9.6-x86_64-netboot-compute.20261218-1", "its boot file matches"}, {"Power", "on", ""}, {"Status", "booted", "2 h ago"}, {"Jobs", "3", "of two"}})
	same(t, o.String(), `
  Assigned  rocky9.6-x86_64-netboot-compute.20261218-1  its boot file matches
  Power     on
  Status    booted  2 h ago
  Jobs      3       of two`)
}

// A note can have several lines. A table has one for it.
func TestANoteOfSeveralLines(t *testing.T) {
	var o strings.Builder
	table(&o, "", []column{{"BY", false}, {"NOTE", false}}, [][]string{{"me", "one\ntwo"}, {"you", "x"}})
	same(t, o.String(), "BY   NOTE\nme   one two\nyou  x")
}
