package rollout

import (
	"cmp"
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/kanggu12/xcat-tower/internal/core/fact"
	"github.com/kanggu12/xcat-tower/internal/core/reason"
	"github.com/kanggu12/xcat-tower/internal/core/state"
	"github.com/kanggu12/xcat-tower/internal/core/task"
)

// want looks at how a task has ended.
func (w *world) want(result string, phase Phase, counts map[State]int) {
	w.t.Helper()
	w.rest()
	c := w.count()
	same := len(c) == len(counts)
	for s, n := range counts {
		same = same && c[s] == n
	}
	if w.run.Result != result || w.run.Phase != phase || !same {
		w.fail("got %q, %s, %v", w.run.Result, w.run.Phase, c)
	}
}

func TestAllGoesWell(t *testing.T) {
	w := newWorld(t, 1, plan(200))
	began := w.now
	w.start("")
	w.till(24 * time.Hour)
	w.want(task.OK, Window, map[State]int{Ready: 200})
	if w.most != 25 {
		t.Errorf("at most %d nodes were on their way", w.most)
	}
	if took := w.now.Sub(began); took > 100*time.Minute {
		t.Errorf("it took %s", took)
	}
	for n, c := range w.restarts {
		if c != 1 {
			t.Errorf("%s was restarted %d times", n, c)
		}
	}
	if len(w.events) > 1500 {
		t.Errorf("%d events for 200 nodes", len(w.events))
	}
}

// What is said about a node that nodeset has not given its image.
func TestWhatIsLacking(t *testing.T) {
	some, no := fact.Some[string], fact.Unknown[string](errors.New("x"))
	for _, c := range []struct {
		p    Placed
		want task.Why
	}{
		{Placed{Assigned: some("old"), Boots: some("old"), Loads: fact.Some(true)}, task.Why{Code: reason.NotAssigned, About: "old"}},
		{Placed{Assigned: some("new"), Boots: some("old"), Loads: fact.Some(true)}, task.Why{Code: reason.BootsOther, About: "old"}},
		{Placed{Assigned: some("new"), Boots: fact.None[string](), Loads: fact.Some(false)}, task.Why{Code: reason.BootsNothing}},
		{Placed{Assigned: some("new"), Boots: some("new"), Loads: fact.Some(false)}, task.Why{Code: reason.OldKernel, About: "new"}},
		{Placed{Assigned: some("new"), Boots: no}, task.Why{Code: reason.NotAssigned, About: "new"}},
	} {
		if got := c.p.lacks("new"); got != c.want {
			t.Errorf("%v: got %v, want %v", c.p, got, c.want)
		}
	}
}

func TestOneNode(t *testing.T) {
	w := newWorld(t, 1, plan(1))
	w.start("")
	w.till(time.Hour)
	w.want(task.OK, Canary, map[State]int{Ready: 1})
}

// An image that does not start costs one node, and nothing else is changed.
func TestABadImage(t *testing.T) {
	w := newWorld(t, 2, plan(50))
	for _, m := range w.nodes {
		m.broken = true
	}
	w.start("")
	w.till(3 * time.Hour)
	w.want("", Paused, map[State]int{Failed: 1, Waiting: 49})
	if w.run.Why.Code != reason.CanaryFailed {
		t.Errorf("got %+v", w.run.Why)
	}
	// Going on does not open the window either.
	w.start(Resume)
	w.till(3 * time.Hour)
	w.want("", Paused, map[State]int{Failed: 2, Waiting: 48})
	w.start(Abort)
	w.till(time.Hour)
	w.want(task.Stopped, Aborting, map[State]int{Failed: 2, Waiting: 48})
}

// Those that come after the first ones fail, up to the number that is too many.
func TestTooMany(t *testing.T) {
	w := newWorld(t, 3, plan(100))
	for i, name := range w.names {
		w.nodes[name].sick = i > 0
	}
	w.start("")
	w.till(6 * time.Hour)
	w.rest()
	c := w.count()
	if w.run.Phase != Paused || w.run.Why.Code != reason.TooMany || c[Failed] < 5 || c[Failed] > 10 || c[Ready] != 1 || c[Failed]+c[Ready]+c[Waiting] != 100 {
		w.fail("got %s, %+v, %v", w.run.Phase, w.run.Why, c)
	}
}

func TestStopAfterTheFirst(t *testing.T) {
	p := plan(30)
	p.StopThere, p.Canary = true, 2
	w := newWorld(t, 4, p)
	w.start("")
	w.till(2 * time.Hour)
	w.want("", Paused, map[State]int{Ready: 2, Waiting: 28})
	w.now = w.now.Add(72 * time.Hour)
	w.start(Resume)
	w.till(3 * time.Hour)
	w.want(task.OK, Window, map[State]int{Ready: 30})
}

// Each kind of node has one that goes first.
func TestKindsOfNodes(t *testing.T) {
	p := plan(12)
	for i := range p.Nodes {
		p.Nodes[i].Profile = []string{"cpu", "gpu", "fat"}[i/4]
	}
	p.StopThere = true
	w := newWorld(t, 5, p)
	w.start("")
	w.till(2 * time.Hour)
	w.want("", Paused, map[State]int{Ready: 3, Waiting: 9})
	for _, n := range []string{"n001", "n005", "n009"} {
		if w.run.Nodes[n].State != Ready {
			t.Errorf("%s is %s", n, w.run.Nodes[n].State)
		}
	}
}

// Jobs are waited for, and a node that does not get empty in time is left alone.
func TestJobs(t *testing.T) {
	p := plan(10)
	p.DrainWait = 2 * time.Hour
	w := newWorld(t, 6, p)
	w.nodes["n003"].jobs, w.nodes["n004"].jobs, w.nodes["n004"].stuck = 1, 1, true
	w.start("")
	w.till(6 * time.Hour)
	w.want(task.Broke, Window, map[State]int{Ready: 9, Skipped: 1})
	if at := w.run.Nodes["n004"]; at.State != Skipped || at.Why.Code != reason.JobsStay || at.Why.About != "1" || w.nodes["n004"].drain {
		t.Errorf("got %+v", at)
	}
}

// The jobs that somebody has counted may be ended, and no others.
func TestJobsThatMayBeEnded(t *testing.T) {
	p := plan(4)
	p.DrainWait = time.Hour
	w := newWorld(t, 7, p)
	p.Nodes[1].Cut = true
	for _, n := range []string{"n002", "n003"} {
		w.nodes[n].jobs, w.nodes[n].stuck = 2, true
	}
	w.start("")
	w.till(3 * time.Hour)
	w.want(task.Broke, Window, map[State]int{Ready: 3, Skipped: 1})
	if w.run.Nodes["n003"].State != Skipped {
		t.Errorf("got %+v", w.run.Nodes["n003"])
	}
}

// After a stop only those may be ended that were counted anew.
func TestJobsThatAreCountedAnew(t *testing.T) {
	p := plan(4)
	p.DrainWait = 2 * time.Hour
	w := newWorld(t, 7, p)
	p.Nodes[1].Cut = true
	w.nodes["n002"].jobs, w.nodes["n002"].stuck = 2, true
	w.nodes["n003"].jobs, w.nodes["n003"].stuck = 1, true
	w.start("")
	w.ask(Pause)
	w.till(time.Hour)
	w.want("", Paused, map[State]int{Waiting: 4})
	w.start(Resume, "n003")
	w.till(4 * time.Hour)
	w.want(task.Broke, Window, map[State]int{Ready: 3, Skipped: 1})
	if at := w.run.Nodes["n002"]; at.State != Skipped || at.Why.Code != reason.JobsStay {
		t.Errorf("got %+v", at)
	}
}

// How a node is in the scheduler when it is its turn.
func TestNodesThatAreOut(t *testing.T) {
	w := newWorld(t, 8, plan(6))
	w.nodes["n002"].drain, w.nodes["n002"].reason = true, "broken disk [root@now]"
	w.nodes["n003"].down, w.nodes["n003"].reason = true, "Not responding [slurm@now]"
	w.nodes["n004"].down, w.nodes["n004"].reason = true, "smells of smoke [root@now]"
	w.nodes["n005"].drain, w.nodes["n005"].reason = true, "xcat-tower t12: off for the weekend [root@now]"
	w.nodes["n006"].unfit = true
	w.start("")
	w.till(3 * time.Hour)
	w.want(task.Broke, Window, map[State]int{Ready: 4, Skipped: 1, Failed: 1})
	if m := w.nodes["n002"]; !m.drain || m.reason != "broken disk [root@now]" {
		t.Errorf("n002 is not as it was: %+v", m)
	}
	if at, m := w.run.Nodes["n004"], w.nodes["n004"]; at.State != Skipped || at.Why.Code != reason.DownByHand || at.Why.About != "smells of smoke" || m.assigned != "old" {
		t.Errorf("got %+v", at)
	}
	if w.nodes["n003"].drain || w.nodes["n005"].drain {
		t.Error("n003 or n005 is still out")
	}
	if at := w.run.Nodes["n006"]; at.State != Failed || at.Why.Code != reason.LowReg {
		t.Errorf("got %+v", at)
	}
}

// Slurm can call a node idle that it cannot start a job on, for minutes after a restart.
func TestANodeWithoutTheDaemonIsNotReady(t *testing.T) {
	w := newWorld(t, 8, plan(6))
	w.nodes["n006"].idle = true
	w.start("")
	w.till(3 * time.Hour)
	w.want(task.Broke, Window, map[State]int{Ready: 5, Failed: 1})
	if at := w.run.Nodes["n006"]; at.State != Failed || at.Why.Code != reason.NoDaemon {
		t.Errorf("got %+v", at)
	}
}

// A node whose BMC does not answer keeps working with its image for the next boot.
func TestNoBMC(t *testing.T) {
	p := plan(8)
	p.StopAfter = 3
	p.Nodes[4].InNode = true
	w := newWorld(t, 9, p)
	w.nodes["n002"].bmc = false
	w.start("")
	w.till(3 * time.Hour)
	w.want("", Resting, map[State]int{Ready: 7, Held: 1})
	m := w.nodes["n002"]
	if m.drain || m.assigned != "new" || m.runs != "old" {
		t.Errorf("got %+v", m)
	}
	// Somebody pushes the button days later.
	w.now = w.now.Add(50 * time.Hour)
	w.restart("n002", m, 5*time.Minute)
	for range 300 {
		w.step(2 * time.Second)
	}
	w.start(Resume)
	w.till(time.Hour)
	w.want(task.OK, Window, map[State]int{Ready: 8})
}

// Nodes without a BMC that anybody asks all get their image at once, and go on working.
func TestByHand(t *testing.T) {
	p := plan(60)
	p.Canary = 0
	for i := range p.Nodes {
		p.Nodes[i].ByHand = true
	}
	w := newWorld(t, 10, p)
	for _, m := range w.nodes {
		m.jobs = 1
	}
	w.start("")
	w.till(time.Hour)
	w.want("", Resting, map[State]int{Held: 60})
	for n, m := range w.nodes {
		if m.assigned != "new" || m.drain || w.restarts[n] > 0 {
			t.Errorf("%s: %+v", n, m)
		}
	}
	for _, n := range w.names[:40] {
		w.restart(n, w.nodes[n], time.Minute)
	}
	for range 100 {
		w.step(2 * time.Second)
	}
	// It was not wanted after all. What runs the image keeps it.
	w.start(Abort)
	w.till(time.Hour)
	w.want(task.Stopped, Aborting, map[State]int{Ready: 40, Waiting: 20})
}

// Only the first of them get it, when that was asked for.
func TestByHandWithAFirstOne(t *testing.T) {
	p := plan(10)
	for i := range p.Nodes {
		p.Nodes[i].ByHand = true
	}
	w := newWorld(t, 11, p)
	w.start("")
	w.till(time.Hour)
	w.want("", Resting, map[State]int{Held: 1, Waiting: 9})
	w.restart("n001", w.nodes["n001"], time.Minute)
	for range 100 {
		w.step(2 * time.Second)
	}
	w.start(Resume)
	w.till(time.Hour)
	w.want("", Resting, map[State]int{Ready: 1, Held: 9})
}

// Without a scheduler there is nothing to wait for.
func TestNoScheduler(t *testing.T) {
	p := plan(40)
	p.Drain = false
	w := newWorld(t, 12, p)
	w.start("")
	w.till(5 * time.Hour)
	w.want(task.OK, Window, map[State]int{Ready: 40})
	for n, m := range w.nodes {
		if m.drain {
			t.Errorf("%s was taken out", n)
		}
	}
}

// Only the assignment changes: nothing goes down, and nobody has to wait.
func TestAssignOnly(t *testing.T) {
	p := plan(150)
	p.Drain, p.Boot, p.Canary = false, false, 0
	w := newWorld(t, 13, p)
	for _, m := range w.nodes {
		m.jobs = 1
	}
	w.start("")
	w.till(20 * time.Minute)
	w.want(task.OK, Window, map[State]int{Ready: 150})
	if len(w.restarts) > 0 {
		t.Errorf("restarted %v", w.restarts)
	}
	for n, m := range w.nodes {
		if m.assigned != "new" || m.boots != "new" || m.drain {
			t.Errorf("%s: %+v", n, m)
		}
	}
}

// They are restarted with what they are assigned.
func TestRestartOnly(t *testing.T) {
	p := plan(30)
	p.Assign, p.Canary = false, 0
	w := newWorld(t, 14, p)
	w.kernel["new"] = true
	for i := range p.Nodes {
		n := &p.Nodes[i]
		m := w.nodes[n.Name]
		m.assigned, m.boots, m.runs = "new", "new", "new"
		n.Again, n.Leave = true, true
	}
	w.start("")
	w.till(5 * time.Hour)
	w.want(task.OK, Window, map[State]int{Ready: 30})
	for _, n := range w.names {
		if w.restarts[n] != 1 {
			t.Errorf("%s was restarted %d times", n, w.restarts[n])
		}
	}
}

// Nodes that are up are made ready to work, and nothing else is done to them.
func TestOnlyMakeReady(t *testing.T) {
	p := plan(30)
	p.Assign, p.Boot, p.Canary = false, false, 0
	w := newWorld(t, 15, p)
	for i := range p.Nodes {
		p.Nodes[i].ToID = ""
	}
	for _, m := range w.nodes {
		m.mounted, m.down, m.reason = false, true, "Node unexpectedly rebooted [slurm@now]"
	}
	w.start("")
	w.till(time.Hour)
	w.want(task.OK, Window, map[State]int{Ready: 30})
	for n, m := range w.nodes {
		if !m.mounted || m.down || m.drain || w.restarts[n] > 0 {
			t.Errorf("%s: %+v", n, m)
		}
	}
}

// After a power cut a node answers long before the scripts of its boot have ended, and that is
// when somebody asks for it to be made ready.
func TestTheScriptsOfAPowerCut(t *testing.T) {
	for name, c := range map[string]struct {
		status       string
		since, ended time.Duration // Its boot, and the end of its scripts, before and after now.
		silent       bool          // xCAT does not write down how far nodes are.
		least, most  time.Duration
	}{
		"they still run":           {"postbooting", time.Minute, 10 * time.Minute, false, 10 * time.Minute, 15 * time.Minute},
		"they ended long ago":      {"booted", time.Hour, 0, false, 0, 5 * time.Minute},
		"nobody heard of the end":  {"postbooting", 3 * time.Hour, 0, false, 0, 5 * time.Minute},
		"nobody hears of anything": {"postbooting", time.Minute, 10 * time.Minute, true, 0, 5 * time.Minute},
	} {
		p := plan(1)
		p.Assign, p.Boot, p.Canary, p.NoStatus = false, false, 0, c.silent
		w := newWorld(t, 1, p)
		m, n, began := w.nodes["n001"], &p.Nodes[0], w.now
		n.To, n.ToID = "old", "id-old"
		m.since, m.status, m.statusAt = began.Add(-c.since), c.status, began.Format("01-02-2006 15:04:05")
		m.down, m.reason, n.StatusAt = true, "Node unexpectedly rebooted", m.statusAt
		if c.ended > 0 {
			m.ended = began.Add(c.ended)
		}
		w.start("")
		w.till(time.Hour)
		w.want(task.OK, Window, map[State]int{Ready: 1})
		if took := w.events[len(w.events)-1].At.Sub(began); took < c.least || took > c.most {
			t.Errorf("%s: ready after %s", name, took)
		}
	}
}

// The machine ran with a wrong clock, went down in the middle of it, and came up with the right one.
func TestTheClockWasSetBack(t *testing.T) {
	for _, back := range []time.Duration{0, time.Hour, 9 * time.Hour} {
		for _, at := range []State{Draining, Assigning, Booting, Checking, Returning} {
			w := newWorld(t, 1, plan(3))
			w.start("")
			for range 1200 {
				if w.run.Nodes["n001"].State == at {
					break
				}
				w.step(time.Second)
			}
			if w.run.Nodes["n001"].State != at {
				t.Fatalf("it never came to %s", at)
			}
			w.kill()
			for range 300 {
				w.step(time.Second)
			}
			w.now = w.now.Add(-back)
			for _, m := range w.nodes {
				if m.since = m.since.Add(-back); !m.comes.IsZero() {
					m.comes = m.comes.Add(-back)
				}
			}
			for _, e := range w.pending {
				e.at = e.at.Add(-back)
			}
			w.start(Resume)
			began := w.now
			w.till(time.Hour)
			w.want(task.OK, Window, map[State]int{Ready: 3})
			if took := w.now.Sub(began); took > 40*time.Minute {
				t.Errorf("back by %s in %s: it took %s", back, at, took)
			}
		}
	}
}

// The site gives its nodes back by itself.
func TestNodesThatStayOut(t *testing.T) {
	p := plan(6)
	p.Back = false
	w := newWorld(t, 20, p)
	w.nodes["n003"].bmc = false // It was never restarted, so it goes back as it was.
	w.start("")
	w.till(2 * time.Hour)
	w.want("", Resting, map[State]int{Ready: 5, Held: 1})
	for n, m := range w.nodes {
		if m.drain != (n != "n003") {
			t.Errorf("%s: %+v", n, m)
		}
	}
}

// It was made ready, and then the process was killed. What happened to it meanwhile counts.
func TestARestartWhileNobodyLooks(t *testing.T) {
	w := newWorld(t, 25, plan(1))
	w.start("")
	for w.run.Nodes["n001"].State != Returning {
		w.step(time.Second)
	}
	w.kill()
	w.restart("n001", w.nodes["n001"], time.Minute)
	for range 300 {
		w.step(2 * time.Second)
	}
	w.start("")
	w.till(time.Hour)
	w.want(task.OK, Canary, map[State]int{Ready: 1})
	readies := 0
	for _, e := range w.events {
		if e.What == task.Did && e.Verb == string(Prepare) {
			readies++
		}
	}
	if readies != 2 || w.restarts["n001"] != 1 {
		t.Errorf("made ready %d times, and restarted %d times", readies, w.restarts["n001"])
	}
}

// The process was killed when it was about to have a node go down, and then the task is
// aborted. The node goes on as if nothing had been, and does not go down for nobody.
func TestAbortBeforeItWasTold(t *testing.T) {
	for _, state := range []State{Leaving, Booting, Halting} {
		p := plan(1)
		if state == Halting {
			p.Assign, p.Boot, p.Back, p.Off = false, false, false, true
		}
		p.Nodes[0].Leave = state == Leaving
		w := newWorld(t, 26, p)
		w.start("")
		for w.run.Nodes["n001"].State != state {
			w.step(time.Second)
		}
		w.kill()
		w.pending = nil // It has not come to that.
		w.start(Abort)
		w.till(time.Hour)
		w.want(task.Stopped, Aborting, map[State]int{Waiting: 1})
		if m := w.nodes["n001"]; w.restarts["n001"] != 0 || !m.up || m.drain || m.assigned != p.Nodes[0].Had {
			t.Errorf("%s: restarted %d times, up %v, out %v, assigned %s", state, w.restarts["n001"], m.up, m.drain, m.assigned)
		}
	}
}

// A node that takes the connection and then hangs is on. Without a BMC nobody can tell that it
// has gone down, and nobody can do anything about it.
func TestOffAndHangs(t *testing.T) {
	for _, bmc := range []bool{true, false} {
		p := plan(1)
		p.Assign, p.Boot, p.Back, p.Off = false, false, false, true
		p.Nodes[0].InNode = true
		w := newWorld(t, 3, p)
		m := w.nodes["n001"]
		w.start("")
		for w.run.Nodes["n001"].State != Halting {
			w.step(time.Second)
		}
		m.bmc, m.hung, m.hangs = bmc, w.now, w.now.Add(24*time.Hour)
		w.till(time.Hour)
		at := w.run.Nodes["n001"]
		if want := map[bool]State{true: Ready, false: Failed}[bmc]; at.State != want || m.up == bmc {
			t.Errorf("with a BMC %v: %s (%s), up %v", bmc, at.State, at.Why.Code, m.up)
		}
	}
}

// Steps from before cannot be done on a node that hangs. It gets some time, and then it goes
// down without them, or not at all when they must have passed.
func TestLeavingWhatHangs(t *testing.T) {
	for _, c := range []struct {
		must bool
		long time.Duration
		want State
		runs string
	}{{false, 24 * time.Hour, Ready, "new"}, {true, 24 * time.Hour, Failed, "old"}, {true, 2 * time.Minute, Ready, "new"}} {
		p := plan(1)
		p.Nodes[0].Leave, p.Nodes[0].LeaveMust = true, c.must
		w := newWorld(t, 5, p)
		m := w.nodes["n001"]
		m.hung, m.hangs = w.now, w.now.Add(c.long)
		w.start("")
		w.till(2 * time.Hour)
		at := w.run.Nodes["n001"]
		if at.State != c.want || m.runs != c.runs || m.drain != (c.want == Failed && m.drain) {
			t.Errorf("must %v, hangs for %s: %s (%s %s), runs %s", c.must, c.long, at.State, at.Why.Code, at.Why.About, m.runs)
		}
		if left := !m.ours; c.long < time.Hour && left {
			t.Error("it went down without its steps")
		}
	}
}

// A node that did not work when the task took it is no better for having been taken. When
// nothing is done to it, it is out again for the reason of before.
func TestANodeGoesBackAsItWas(t *testing.T) {
	for _, c := range []struct {
		was  string
		down bool
	}{{"xcat-tower t40: deploy", false}, {"Node unexpectedly rebooted", true}} {
		for _, ask := range []string{Pause, Abort} {
			w := newWorld(t, 8, plan(3))
			m := w.nodes["n001"]
			m.mounted, m.drain, m.down, m.reason = false, !c.down, c.down, c.was+" [root@now]"
			w.start("")
			for !strings.Contains(m.reason, "t47") {
				w.step(time.Second)
			}
			w.ask(ask)
			w.till(time.Hour)
			if at := w.run.Nodes["n001"]; at.State != Waiting || m.drain == c.down || m.down != c.down || m.reason != c.was+" [root@now]" || w.restarts["n001"] != 0 {
				t.Fatalf("%s, %s: %s, out %v, down %v, for %q", c.was, ask, at.State, m.drain, m.down, m.reason)
			}
			if ask == Abort {
				continue
			}
			w.start(Resume) // It is restarted and made ready, and then it is in service.
			w.till(3 * time.Hour)
			w.want(task.OK, Window, map[State]int{Ready: 3})
			if m.drain || m.down || !m.mounted {
				t.Errorf("%s: %+v", c.was, m)
			}
		}
	}
}

// The only node that would restart cannot, and the others are only assigned the image.
func TestOnlyThoseByHandAreLeft(t *testing.T) {
	p := plan(6)
	for i := range p.Nodes[1:] {
		p.Nodes[i+1].ByHand = true
	}
	w := newWorld(t, 8, p)
	w.nodes["n001"].down, w.nodes["n001"].reason = true, "smells [root@now]"
	w.start("")
	w.till(time.Hour)
	w.want("", Resting, map[State]int{Skipped: 1, Held: 1, Waiting: 4}) // One goes first, as ever.
}

// The machine was down for hours, just after something was written down. What was not looked
// at since says nothing about a node.
func TestAGap(t *testing.T) {
	for _, state := range []State{Booting, Checking, Returning} {
		w := newWorld(t, 8, plan(1))
		w.start("")
		for w.run.Nodes["n001"].State != state {
			w.step(time.Second)
		}
		w.kill()
		w.pending = nil // It has not come to that.
		for range 120 {
			w.step(time.Second)
		}
		w.now = w.now.Add(2 * time.Hour)
		w.start("")
		w.till(3 * time.Hour)
		if at, m := w.run.Nodes["n001"], w.nodes["n001"]; at.State != Ready || m.drain || m.runs != "new" || w.restarts["n001"] != 1 {
			t.Errorf("%s: %s %+v, out %v, runs %s, restarted %d times", state, at.State, at.Why, m.drain, m.runs, w.restarts["n001"])
		}
	}
}

// An earlier task has left a node out. This one can not restart it, and somebody does that at
// the machine: it is given back all the same.
func TestHeldAndOutBefore(t *testing.T) {
	for _, hand := range []bool{false, true} {
		w := newWorld(t, 8, plan(1))
		w.plan.Nodes[0].ByHand = hand
		m := w.nodes["n001"]
		m.bmc, m.drain, m.reason = hand, true, "xcat-tower t40: deploy [root@now]"
		w.start("")
		for w.alive && w.run.Nodes["n001"].State != Held {
			w.step(time.Second)
		}
		w.restart("n001", m, 3*time.Minute)
		m.mounted, m.ours = true, false
		for range 400 {
			w.step(time.Second)
		}
		if !w.alive {
			w.start(Resume)
		}
		w.till(3 * time.Hour)
		w.want(task.OK, w.run.Phase, map[State]int{Ready: 1})
		if m.drain || m.runs != "new" {
			t.Errorf("by hand %v: it runs %s and is out: %s", hand, m.runs, m.reason)
		}
	}
}

// Steps can take longer than anybody would wait for Slurm, and one node that hangs while it
// is asked holds up the answers of the others.
func TestWhatTakesLong(t *testing.T) {
	w := newWorld(t, 8, plan(3))
	w.slow = func(k *Work, _ *Read) time.Duration {
		if k != nil && k.Verb == Prepare {
			return 35 * time.Minute
		}
		return 0
	}
	w.start("")
	w.till(5 * time.Hour)
	w.want(task.OK, Window, map[State]int{Ready: 3})

	w = newWorld(t, 8, plan(40))
	w.slow = func(_ *Work, r *Read) time.Duration {
		if m := w.nodes["n003"]; r != nil && r.What == Live && m.up && m.runs == "new" && slices.Contains(r.Nodes, "n003") {
			return 45 * time.Second
		}
		return 0
	}
	w.start("")
	w.till(12 * time.Hour)
	w.want(task.OK, Window, map[State]int{Ready: 40})
}

// What a node says and what xCAT has heard decide whether it is ready.
func TestWhetherItIsReady(t *testing.T) {
	now := time.Date(2026, 12, 25, 9, 0, 0, 0, time.UTC)
	good := state.Running{Image: "new", ID: "id-new", BootID: "b2", Slurmd: true, Since: now.Add(-time.Minute)}
	was := func(change func(r *state.Running)) state.Running {
		r := good
		change(&r)
		return r
	}
	lite := func(folder string) state.Running {
		return state.Running{Image: "x", BootID: "b2", Root: state.Root{Folder: folder, Statelite: true}}
	}
	disk := state.Running{BootID: "b2", Disk: true}
	for name, c := range map[string]struct {
		change func(p *Plan)
		live   state.Running
		status string
		after  time.Duration
		want   string // "" is that its steps come next, and "wait" that nothing does.
		world  func(w *World)
		owner  time.Duration // How long before it was seen to be back this process has begun.
	}{
		"it is":                         {live: good, status: "booted"},
		"its scripts run":               {live: good, status: "postbooting", want: "wait"},
		"they do not end":               {live: good, status: "postbooting", after: 16 * time.Minute, want: "posts-late postbooting"},
		"nobody was there to hear":      {live: good, status: "postbooting", after: 16 * time.Minute, owner: 30 * time.Second},
		"xCAT was not":                  {live: good, status: "postbooting", after: 16 * time.Minute, world: func(w *World) { w.Unheard = now.Add(5 * time.Minute) }},
		"xCAT was not before":           {live: good, status: "postbooting", after: 16 * time.Minute, world: func(w *World) { w.Unheard = now.Add(-time.Hour) }, want: "posts-late postbooting"},
		"its service node was not":      {change: served, live: good, status: "postbooting", after: 16 * time.Minute, world: func(w *World) { w.Servers = map[string]Server{"sn1": {At: now, Back: now.Add(time.Minute)}} }},
		"its service node is not":       {change: served, live: good, status: "postbooting", after: 16 * time.Minute, world: func(w *World) { w.Servers = map[string]Server{"sn1": {At: now, Off: now.Add(time.Minute)}} }},
		"its service node was":          {change: served, live: good, status: "postbooting", after: 16 * time.Minute, world: func(w *World) { w.Servers = map[string]Server{"sn1": {At: now, Back: now.Add(-time.Hour)}} }, want: "posts-late postbooting"},
		"nothing was heard of them":     {live: good, status: "powering-on", after: 16 * time.Minute},
		"one has failed":                {live: good, status: "failed", want: "boot-failed"},
		"one has, and that is ignored":  {change: func(p *Plan) { p.AnyPosts = true }, live: good, status: "failed"},
		"they do not end, and that is":  {change: func(p *Plan) { p.AnyPosts = true }, live: good, status: "postbooting", after: 16 * time.Minute},
		"another build":                 {live: was(func(r *state.Running) { r.ID, r.Image = "id-old", "old" }), status: "booted", want: "runs old"},
		"its disk":                      {live: disk, status: "booted", want: "on-disk"},
		"no build, and the image":       {change: noID, live: lite("/install/new"), status: "booted"},
		"no build, and another image":   {change: noID, live: lite("/install/old"), status: "booted", want: "runs x"},
		"no build, and its disk":        {change: noID, live: disk, status: "booted", want: "on-disk"},
		"no build, and only its name":   {change: noID, live: state.Running{Image: "new", BootID: "b2"}, status: "booted"},
		"no build, and nobody can tell": {change: noID, live: state.Running{BootID: "b2"}, status: "booted", want: "runs"},
		"it is to start from its disk":  {change: func(p *Plan) { p.Assign, p.Nodes[0].To, p.Nodes[0].ToID, p.Nodes[0].Disk = false, "", "", true }, live: disk, status: "booted"},
	} {
		p := plan(1)
		p.Task, p.Drain = "t47", false
		n := &p.Nodes[0]
		n.To, n.ToID, n.Boot, n.Well, n.StatusAt = "new", "id-new", "b1", true, "before"
		if c.change != nil {
			c.change(p)
		}
		boots := func(b string) map[string]string { return map[string]string{"n001": b} }
		began := now.Add(-cmp.Or(c.owner, 5*time.Minute))
		r := Fold(p, []task.Event{{What: task.Started, Owner: 1, At: began}, {What: task.Goes, To: string(Booting), Nodes: []string{"n001"}, Boots: boots("b1"), At: began},
			{What: task.Goes, To: string(Checking), Nodes: []string{"n001"}, Boots: boots("b2"), At: now}})
		at := now.Add(cmp.Or(c.after, time.Minute))
		seen := World{Nodes: map[string]Seen{"n001": {Live: fact.Some(c.live), LiveAt: at.Add(-time.Second), Status: c.status, StatusAt: "since"}}}
		if c.world != nil {
			c.world(&seen)
		}
		s := Next(p, r, nil, seen, at)
		got := "wait"
		switch {
		case len(s.Events) > 0:
			got = strings.TrimSpace(s.Events[0].Code + " " + s.Events[0].About)
		case len(s.Do) > 0 && s.Do[0].Verb == Prepare:
			got = ""
		}
		if got != c.want {
			t.Errorf("%s: got %q, want %q", name, got, c.want)
		}
	}
}

// served has the node start from a service node.
func served(p *Plan) { p.Nodes[0].Servers = []string{"sn1"} }

// noID has the image be one that is not packed, and is known by its folder.
func noID(p *Plan) { p.Nodes[0].ToID, p.Roots = "", map[string]string{"new": "/install/new"} }

// Slurm is about to restart a node by itself, and that one is left alone.
func TestANodeThatSlurmRestarts(t *testing.T) {
	w := newWorld(t, 21, plan(3))
	w.nodes["n001"].reboot = true
	w.start("")
	w.till(2 * time.Hour)
	w.want(task.Broke, Window, map[State]int{Ready: 2, Skipped: 1})
	if at := w.run.Nodes["n001"]; at.Why.Code != reason.SlurmRestarts || w.nodes["n001"].drain {
		t.Errorf("got %+v", at)
	}
}

// Somebody has said which nodes go first.
func TestTheNamedOnesGoFirst(t *testing.T) {
	for _, c := range []struct {
		out  bool
		why  string
		want map[State]int
	}{
		{false, reason.CanaryIsReady, map[State]int{Ready: 2, Waiting: 8}},
		{true, reason.NoCanary, map[State]int{Skipped: 2, Waiting: 8}},
	} {
		p := plan(10)
		p.Canary, p.StopThere, p.Nodes[7].First, p.Nodes[8].First = 2, true, true, true
		w := newWorld(t, 22, p)
		w.nodes["n008"].reboot, w.nodes["n009"].reboot = c.out, c.out
		w.start("")
		w.till(2 * time.Hour)
		w.want("", Paused, c.want)
		if w.run.Why.Code != c.why || w.run.Nodes["n008"].State == Waiting || w.run.Nodes["n009"].State == Waiting {
			t.Errorf("got %+v", w.run.Why)
		}
	}
}

// Nodes outside of the task load the kernel that is to be written over.
// Every service node has the image before a node behind it is taken.
func TestServiceNodes(t *testing.T) {
	p := behind(plan(60), 6)
	p.ServerFanout = 3
	w := newWorld(t, 41, p)
	w.start("")
	w.till(12 * time.Hour)
	w.want(task.OK, Window, map[State]int{Ready: 60})
	carried := map[string]int{}
	first := map[string]int{} // The number of the event with which a node was first taken.
	for _, e := range w.events {
		switch {
		case e.Verb == string(Copy):
			carried[e.On] = e.Seq
		case e.What == task.Goes && State(e.To) == Draining:
			for _, n := range e.Nodes {
				first[n] = e.Seq
			}
		}
	}
	for i := range p.Nodes {
		for _, s := range p.Nodes[i].Servers {
			if n := p.Nodes[i].Name; carried[s] == 0 || first[n] < carried[s] {
				t.Errorf("%s is taken at %d, and %s has the image from %d on", n, first[n], s, carried[s])
			}
		}
	}
	if w.most > 18 || w.most < 8 {
		t.Errorf("%d nodes were on their way", w.most)
	}
}

// One service node is gone. The nodes behind it are left as they are, and all others go.
func TestAServiceNodeThatIsGone(t *testing.T) {
	w := newWorld(t, 42, behind(plan(40), 4))
	w.servers["sn3"].up = false
	w.start("")
	w.till(12 * time.Hour)
	// The one with two servers is started by the other one.
	w.want(task.Broke, Window, map[State]int{Ready: 32, Skipped: 8})
	for name, at := range w.run.Nodes {
		if at.State == Skipped && at.Why != (task.Why{Code: reason.ServerSilent, About: "sn3"}) {
			t.Errorf("%s: %+v", name, at.Why)
		}
	}
}

// It goes while nodes behind it are on their way, and the task goes on with the others.
func TestAServiceNodeThatGoesMeanwhile(t *testing.T) {
	p := behind(plan(60), 4)
	p.StopAfter = 2
	for i := range p.Nodes { // None has two.
		p.Nodes[i].Servers = p.Nodes[i].Servers[:1]
	}
	w := newWorld(t, 43, p)
	w.start("")
	for w.run.Readies < 12 || w.run.Phase != Window {
		w.step(2 * time.Second)
	}
	w.servers["sn2"].up = false
	w.till(24 * time.Hour)
	if c := w.count(); w.run.Result != task.Broke || c[Ready] < 45 || c[Ready]+c[Failed]+c[Skipped] != 60 || c[Skipped] == 0 {
		t.Errorf("%s %v", w.run.Result, c)
	}
	for i := range p.Nodes {
		n := &p.Nodes[i]
		if at := w.run.Nodes[n.Name]; at.State != Ready && (n.Servers[0] != "sn2" || at.Why.Code != reason.ServerSilent) {
			t.Errorf("%s behind %v is %s: %+v", n.Name, n.Servers, at.State, at.Why)
		}
	}
}

// Nodes wait for a service node that is only restarted.
func TestAServiceNodeThatComesBack(t *testing.T) {
	w := newWorld(t, 44, behind(plan(20), 2))
	w.start("")
	for w.count()[Booting] == 0 {
		w.step(time.Second)
	}
	w.servers["sn1"].up, w.servers["sn2"].up = false, false
	for end := w.now.Add(20 * time.Minute); w.now.Before(end); {
		w.step(2 * time.Second)
	}
	w.servers["sn1"].up, w.servers["sn2"].up = true, true
	w.till(12 * time.Hour)
	w.want(task.OK, Window, map[State]int{Ready: 20})
}

// Nodes that were started while nobody was there for them hang, or cannot be reached. They
// are started once more.
func TestNodesThatNobodyAnswered(t *testing.T) {
	w := newWorld(t, 47, behind(plan(6), 1))
	w.strands = true
	w.start("")
	for w.run.Phase != Window || w.count()[Booting] < 5 || w.run.Nodes["n006"].Did[Restart].Times == 0 {
		w.step(time.Second)
	}
	w.servers["sn1"].up = false
	for end := w.now.Add(20 * time.Minute); w.now.Before(end); {
		w.step(2 * time.Second)
	}
	w.servers["sn1"].up = true
	back := w.now
	for w.count()[Ready] < 6 && w.alive {
		w.step(time.Second)
	}
	if took := w.now.Sub(back); took < 15*time.Minute || took > 30*time.Minute {
		t.Errorf("it took %s", took)
	}
	w.till(time.Hour)
	w.want(task.OK, Window, map[State]int{Ready: 6})
	for name, n := range w.restarts {
		if n > 2 {
			t.Errorf("%s was restarted %d times", name, n)
		}
	}
}

// Nothing can be copied to one of them.
func TestAServiceNodeThatIsFull(t *testing.T) {
	p := behind(plan(20), 2)
	for i := range p.Nodes {
		p.Nodes[i].Servers = p.Nodes[i].Servers[:1]
	}
	w := newWorld(t, 45, p)
	w.servers["sn2"].full = true
	w.start("")
	w.till(12 * time.Hour)
	w.want(task.Broke, Window, map[State]int{Ready: 10, Skipped: 10})
	tried := 0
	for _, e := range w.events {
		if e.On == "sn2" {
			tried++
		}
	}
	if at := w.run.Nodes["n002"]; tried != tries || at.Why.Code != reason.NotCarried {
		t.Errorf("tried %d times, %+v", tried, at.Why)
	}
	// Where all of them have one folder, there is nothing to copy.
	p = behind(plan(4), 2)
	p.Copies = false
	w = newWorld(t, 46, p)
	w.servers["sn1"].has["new"] = true
	w.start("")
	w.till(12 * time.Hour)
	if c := w.count(); c[Ready] != 2 || c[Skipped] != 2 {
		t.Errorf("got %v", c)
	}
}

func TestAKernelThatIsLoaded(t *testing.T) {
	w := newWorld(t, 23, plan(3))
	w.loading = map[string]bool{"new": true}
	w.start("")
	for end := w.now.Add(20 * time.Minute); w.now.Before(end); {
		w.step(2 * time.Second)
	}
	if w.kernel["new"] || w.run.Nodes["n001"].State != Assigning {
		w.fail("n001 is %s", w.run.Nodes["n001"].State)
	}
	w.loading = nil
	w.till(2 * time.Hour)
	w.want(task.OK, Window, map[State]int{Ready: 3})
}

// A node that had no image before, and one whose image is gone, have none to go back to.
func TestNoWayBack(t *testing.T) {
	p := plan(3)
	p.Canary, p.StopAfter = 0, 10
	w := newWorld(t, 24, p)
	w.nodes["n001"].assigned, p.Nodes[0].Had = "", ""
	for _, m := range w.nodes {
		m.bmc = false
	}
	w.wrong["old"] = errors.New("it was deleted")
	w.start("")
	w.wrong["old"] = errors.New("it was deleted")
	w.till(3 * time.Hour)
	w.want("", Resting, map[State]int{Held: 3})
	w.start(Abort)
	w.wrong["old"] = errors.New("it was deleted")
	w.till(3 * time.Hour)
	w.want(task.Stopped, Aborting, map[State]int{Failed: 3})
	for n, at := range w.run.Nodes {
		if at.Why.Code != reason.NoWayBack || w.nodes[n].assigned != "new" || w.nodes[n].drain {
			t.Errorf("%s: %+v", n, at)
		}
	}
}

// Nobody can tell how some nodes are, and the others do not wait for that.
func TestNodesThatCannotBeRead(t *testing.T) {
	for _, canary := range []int{0, 1} {
		p := plan(12)
		p.Canary = canary
		w := newWorld(t, 19, p)
		w.nodes["n001"].blind, w.nodes["n002"].lost, w.nodes["n007"].blind = true, true, true
		w.start("")
		w.till(3 * time.Hour)
		w.want(task.Broke, Window, map[State]int{Ready: 9, Skipped: 3})
		for _, n := range []string{"n001", "n002", "n007"} {
			if at, m := w.run.Nodes[n], w.nodes[n]; at.Why.Code != reason.NotRead || at.Why.About == "" || m.drain || m.assigned != "old" {
				t.Errorf("%s: %+v", n, at)
			}
		}
	}
}

func TestHooks(t *testing.T) {
	for _, c := range []struct {
		on, result string
		phase      Phase
	}{
		{Before, task.Broke, Canary},
		{CanaryDone, "", Paused},
		{NodeFailed, task.OK, Window}, // Nobody waits for that.
	} {
		w := newWorld(t, 16, plan(5))
		w.hooks[c.on], w.chaos["hook"] = true, 1000
		w.start("")
		w.till(3 * time.Hour)
		w.rest()
		if w.run.Result != c.result || w.run.Phase != c.phase {
			w.fail("%s: got %q, %s", c.on, w.run.Result, w.run.Phase)
		}
		if c.on != CanaryDone {
			continue
		}
		w.chaos["hook"] = 0
		w.start(Resume)
		w.till(3 * time.Hour)
		w.want(task.OK, Window, map[State]int{Ready: 5})
	}
	w := newWorld(t, 17, plan(8))
	w.hooks = map[string]bool{Before: true, CanaryDone: true, NodeFailed: true, Done: true, Stopped: true}
	w.nodes["n005"].sick = true
	w.start("")
	w.till(3 * time.Hour)
	w.want(task.Broke, Window, map[State]int{Ready: 7, Failed: 1})
	for _, on := range []string{Before, CanaryDone, NodeFailed + " n005", Done} {
		if w.run.Hooks[on].Times != 1 {
			t.Errorf("%s was run %d times", on, w.run.Hooks[on].Times)
		}
	}
}

// The files of the image are not those that they were.
func TestTheImageChanges(t *testing.T) {
	w := newWorld(t, 18, plan(40))
	w.start("")
	for w.run.Readies < 3 || w.run.Phase != Window {
		w.step(2 * time.Second)
	}
	w.wrong["new"] = errors.New("packed again")
	w.till(2 * time.Hour)
	w.rest()
	c := w.count()
	if w.run.Phase != Paused || w.run.Why.Code != reason.Changed || c[Waiting] == 0 || c[Waiting]+c[Ready] != 40 {
		w.fail("got %s, %+v, %v", w.run.Phase, w.run.Why, c)
	}
}

// Whatever goes wrong, and whenever: nothing is lost, and in the end every node is in a
// state that somebody can understand.
func TestChaos(t *testing.T) {
	seeds := 400
	if testing.Short() {
		seeds = 40
	}
	// ROLLOUT_SEEDS="5000 20000" goes through 20000 others, from the 5000th on.
	from := 0
	if _, err := fmt.Sscan(os.Getenv("ROLLOUT_SEEDS"), &from, &seeds); err == nil {
		t.Logf("%d from %d on", seeds, from)
	}
	for seed := range uint64(seeds) {
		rough(t, uint64(from)+seed)
	}
}

// rough goes through a task in which much goes wrong, and what that is comes from a
// number.
func rough(t *testing.T, seed uint64) *world {
	t.Helper()
	p := plan(5 + int(seed%40))
	p.Canary = int(seed % 3)
	p.StopThere = seed%5 == 0
	p.Drain = seed%7 != 0
	p.DrainWait = time.Hour
	p.Back = seed%11 != 0
	switch {
	case seed%17 == 0:
		p.Off, p.Assign, p.Boot, p.Back, p.Canary = true, false, false, false, 0
	case seed%19 == 0: // Restarted, with what they have.
		p.Assign = false
		for i := range p.Nodes {
			p.Nodes[i].To, p.Nodes[i].ToID = "old", "id-old"
		}
	}
	if seed%4 == 1 {
		behind(p, 1+int(seed%5)).ServerFanout = int(seed % 3)
	}
	w := newWorld(t, seed, p)
	if seed%13 == 0 {
		p.Nodes[w.rng.IntN(len(p.Nodes))].First = true
	}
	for i := range p.Nodes {
		n := &p.Nodes[i]
		m := w.nodes[n.Name]
		n.Leave, n.LeaveMust = w.rng.IntN(3) == 0, w.rng.IntN(2) == 0
		n.InNode = w.rng.IntN(10) == 0
		n.Outside = w.rng.IntN(15) == 0
		n.Cut = w.rng.IntN(15) == 0
		n.Profile = []string{"", "gpu"}[w.rng.IntN(2)]
		n.ByHand = seed%6 == 0 && w.rng.IntN(3) == 0
		if n.Stay = p.Assign && seed%5 == 1 && w.rng.IntN(4) == 0; n.Stay {
			m.runs = "new"
		}
		m.bmc = w.rng.IntN(20) > 0
		m.broken = w.rng.IntN(25) == 0
		m.sick = w.rng.IntN(25) == 0
		m.unfit = w.rng.IntN(40) == 0
		m.idle = w.rng.IntN(40) == 0
		m.lost = w.rng.IntN(40) == 0
		m.reboot = w.rng.IntN(40) == 0
		m.slips = w.rng.IntN(40) == 0
		m.blind = w.rng.IntN(40) == 0
		if w.rng.IntN(10) == 0 { // An earlier task has left it out, and it can have restarted since.
			m.drain, m.reason, m.down = true, "xcat-tower t40: new image [root@now]", w.rng.IntN(2) == 0
		}
		if w.rng.IntN(20) == 0 {
			m.up, m.power, n.Well, n.Boot, n.Stay = false, false, false, "", false
		}
	}
	if w.rng.IntN(3) == 0 {
		w.hooks = map[string]bool{Before: true, CanaryDone: true, NodeFailed: true, Done: true, Stopped: true}
	}
	for _, c := range []struct {
		what string
		most float64 // In a thousand steps.
	}{{"job", 1}, {"undrain", 20}, {"drain", 5}, {"nodeset", 5}, {"crash", 10}, {"change", 1}, {"bmc", 10}, {"wipe", 3}, {"lose", 2}, {"blind", 2}, {"mute", 1}, {"down", 1}, {"kill", 20}, {"pause", 2},
		{"abort", 1}, {"xcat", 200}, {"unread", 200}, {"hook", 400}, {"server", 1}, {"forget", 3}, {"hang", 5}} {
		if w.rng.IntN(2) == 0 {
			w.chaos[c.what] = c.most * w.rng.Float64()
		}
	}
	w.start("")
	for range 60 {
		w.till(20 * 24 * time.Hour)
		if w.run.Result != "" {
			break
		}
		// It was stopped, or cut off. Somebody comes back to it after a while.
		for range w.rng.IntN(200) {
			w.step(time.Second)
		}
		var cuts []string
		for _, n := range w.names {
			if w.rng.IntN(15) == 0 {
				cuts = append(cuts, n)
			}
		}
		w.start([]string{Resume, Resume, Resume, Skip, Abort}[w.rng.IntN(5)], cuts...)
	}
	// Now it is let be, and has to come to its end.
	clear(w.chaos)
	for _, s := range w.servers {
		if !s.up {
			s.up, s.changed = true, w.now
		}
	}
	if w.run.Result == "" {
		if !w.alive {
			w.start(Abort)
		}
		w.till(3 * 24 * time.Hour)
	}
	w.rest()
	if w.run.Result == "" {
		w.fail("seed %d: it has not ended: %s %v", seed, w.run.Phase, w.count())
	}
	return w
}

// Each way in which one node can fail has its own reason, and leaves the node as that says.
func TestHowANodeFails(t *testing.T) {
	off := func(p *Plan) { p.Assign, p.Boot, p.Back, p.Off = false, false, false, true }
	for _, c := range []struct {
		name string
		plan func(p *Plan)
		is   func(m *machine)
		step func(w *world, m *machine) // Something that goes on meanwhile.
		why  task.Why
		out  bool   // It gets no jobs in the end.
		has  string // What it is assigned then.
	}{
		{name: "it never comes back", is: func(m *machine) { m.broken = true }, why: task.Why{Code: reason.NotBack, About: "powering-on"}, out: true, has: "new"},
		{name: "it does not go down", is: func(m *machine) { m.deaf = true }, why: task.Why{Code: reason.NotRestarted}, has: "old"},
		{name: "it does not switch itself off", plan: off, is: func(m *machine) { m.deaf = true }, why: task.Why{Code: reason.NotOff}, out: true, has: "old"},
		{name: "it comes back as it was", is: func(m *machine) { m.stale = true }, why: task.Why{Code: reason.Runs, About: "old"}, out: true, has: "new"},
		{name: "it cannot be taken back", is: func(m *machine) { m.deaf, m.stuckTo = true, true }, why: task.Why{Code: reason.NotUndone, About: "new"}, has: "new"},
		{name: "it does not stay up", why: task.Why{Code: reason.KeepsRestarting}, out: true, has: "new",
			step: func(w *world, m *machine) {
				if w.run.Nodes["n001"].State == Checking && m.up && m.runs == "new" && w.now.Sub(m.since) > 30*time.Second {
					w.restart("n001", m, time.Minute)
					m.ours, m.crashed = false, w.now
				}
			}},
	} {
		t.Run(c.name, func(t *testing.T) {
			p := plan(1)
			if c.plan != nil {
				c.plan(p)
			}
			w := newWorld(t, 27, p)
			m := w.nodes["n001"]
			if c.is != nil {
				c.is(m)
			}
			w.start("")
			for end := w.now.Add(6 * time.Hour); w.alive; w.step(2 * time.Second) {
				if w.now.After(end) {
					w.fail("it does not end")
				}
				if c.step != nil {
					c.step(w, m)
				}
			}
			if at := w.run.Nodes["n001"]; at.State != Failed || at.Why != c.why || m.drain != c.out || m.assigned != c.has || w.run.Result != task.Broke {
				w.fail("%s %+v, out %v, assigned %s, and the task %s", at.State, at.Why, m.drain, m.assigned, w.run.Result)
			}
		})
	}
}

// While xCAT tells nothing no more nodes are taken, and none is blamed for it.
func TestXCATIsDownForLong(t *testing.T) {
	w := newWorld(t, 28, plan(60))
	w.start("")
	for w.count()[Ready] < 10 {
		w.step(2 * time.Second)
	}
	w.down = w.now.Add(3 * time.Hour)
	w.till(3 * time.Hour)
	w.rest()
	if c := w.count(); w.run.Phase != Paused || w.run.Why.Code != reason.XCATSilent || c[Waiting] == 0 || c[Ready]+c[Failed]+c[Waiting]+c[Skipped] != 60 {
		w.fail("%s %+v, %v", w.run.Phase, w.run.Why, c)
	}
	ready, waiting := w.count()[Ready], w.count()[Waiting]
	w.down = time.Time{}
	w.start(Resume)
	w.till(6 * time.Hour)
	if c := w.count(); c[Ready] != ready+waiting || c[Waiting] != 0 {
		w.fail("%v", c)
	}
}

// Nodes are switched off when their jobs have ended, and stay out.
func TestOff(t *testing.T) {
	p := plan(6)
	p.Assign, p.Boot, p.Back, p.Off, p.Canary, p.DrainWait = false, false, false, true, 0, 2*time.Hour
	w := newWorld(t, 3, p)
	w.nodes["n001"].jobs, w.nodes["n001"].stuck = 1, true
	w.nodes["n002"].bmc = false
	w.nodes["n003"].up, w.nodes["n003"].power = false, false // It is off already.
	w.nodes["n004"].up, w.nodes["n004"].power, w.nodes["n004"].bmc = false, false, false
	p.Nodes[4].ByHand, p.Nodes[4].Leave = true, true
	w.nodes["n005"].bmc = false
	w.start("")
	w.till(4 * time.Hour)
	want := map[string]string{"n001": "failed jobs-stay", "n002": "ready ", "n003": "ready ", "n004": "failed no-power", "n005": "ready ", "n006": "ready "}
	for name, at := range w.run.Nodes {
		if got := string(at.State) + " " + at.Why.Code; got != want[name] || !w.nodes[name].drain || w.nodes[name].up != (name == "n001") {
			w.fail("%s is %s, up %v, out %v", name, got, w.nodes[name].up, w.nodes[name].drain)
		}
	}
	if w.run.Result != task.Broke {
		w.fail("got %q", w.run.Result)
	}
}

// What runs its image already is only assigned it, with its jobs. It says nothing about
// whether others would come back with it.
func TestStay(t *testing.T) {
	p := plan(5)
	w := newWorld(t, 4, p)
	for i, name := range []string{"n001", "n002"} {
		p.Nodes[i].Stay = true
		w.nodes[name].runs, w.nodes[name].jobs, w.nodes[name].stuck = "new", 1, true
	}
	w.nodes["n002"].runs = "other" // It has restarted since somebody looked.
	w.start("")
	w.till(time.Hour)
	for name, at := range w.run.Nodes {
		m := w.nodes[name]
		want := map[string]State{"n002": Failed}[name]
		if want == "" {
			want = Ready
		}
		if at.State != want || m.assigned != "new" || m.drain || (w.restarts[name] > 0) == (name < "n003") {
			w.fail("%s is %s, assigned %s, out %v, restarted %d times", name, at.State, m.assigned, m.drain, w.restarts[name])
		}
	}
	first := ""
	for _, e := range w.events {
		if e.What == task.Goes && State(e.To) == Assigning && first == "" {
			first = e.Nodes[0]
		}
	}
	if first < "n003" {
		w.fail("%s goes first", first)
	}
}
