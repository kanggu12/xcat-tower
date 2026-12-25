//go:build linux && throwaway

package cli

import (
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"regexp"
	"strings"
	"syscall"
	"testing"
	"time"
)

var statusTime = regexp.MustCompile(`statustime=.*`)

// newCluster is a lab with a Slurm and with some nodes that run r.2.
func newCluster(t *testing.T, names ...string) *lab {
	t.Helper()
	t.Parallel() // They wait for most of the time.
	l := newLab(t)
	l.env = append(l.env, "PATH="+l.dir+"/xcat/slurm-bin:"+os.Getenv("PATH"))
	for dir, all := range map[string][]string{"slurm-bin": {"scontrol", "squeue"}, "sbin": {"nodeset"}, "bin": {"rsetboot"}} {
		l.must(os.MkdirAll(l.dir+"/xcat/"+dir, 0o755))
		for _, name := range all {
			l.must(os.Symlink("../xcat.sh", l.dir+"/xcat/"+dir+"/"+name))
		}
	}
	for i := 1; i <= 4; i++ {
		name := fmt.Sprintf("r.%d", i)
		l.write("install/netboot/os/x86_64/"+name+"/initrd-stateless.gz", "x")
		l.write("install/netboot/os/x86_64/"+name+"/rootimg.gz", "x") // Packed after that.
		r, err := l.records.Image(name)
		l.must(err)
		r.Checked = r.Whole // Nodes are given no other.
		l.must(l.records.SaveImage(r))
	}
	l.write("xcat/jobs", "")
	l.must(os.Remove(l.dir + "/xcat/nodes/cn1"))
	for _, n := range names {
		l.write("xcat/nodes/"+n, "groups=all\nmgt=ipmi\nnetboot=xnba\nprovmethod=r.2\n")
		l.write("xcat/slurm/"+n, "IDLE\n")
	}
	l.must(os.MkdirAll(l.dir+"/xcat/run", 0o755))
	all := strings.Join(names, ",")
	for _, c := range [][]string{{"sbin/nodeset", all, "osimage=r.2"}, {"bin/rpower", all, "boot"}} {
		x := exec.Command(l.dir+"/xcat/"+c[0], c[1:]...)
		x.Env = l.env
		if out, err := x.CombinedOutput(); err != nil {
			t.Fatalf("%v: %v: %s", c, err, out)
		}
	}
	// They have been up for a while: xCAT writes down seconds, and one that starts again
	// within the same one would look as if it had not.
	for _, n := range names {
		at := l.dir + "/xcat/nodes/" + n
		text, err := os.ReadFile(at)
		l.must(err, os.WriteFile(at, []byte(statusTime.ReplaceAllString(string(text), "statustime=12-24-2026 10:00:00")), 0o644))
	}
	l.must(os.Remove(l.dir + "/xcat/log"))
	return l
}

// nodes is what each node runs, is assigned, and how Slurm has it: "cn1 r.2 IDLE". An
// osimage that is assigned and does not run comes after a slash.
func (l *lab) nodes() string {
	l.t.Helper()
	files, err := os.ReadDir(l.dir + "/xcat/nodes")
	l.must(err)
	line := func(name, start string) string {
		text, _ := os.ReadFile(l.dir + "/xcat/" + name)
		for one := range strings.Lines(string(text)) {
			if rest, ok := strings.CutPrefix(one, start); ok {
				return strings.TrimSpace(rest)
			}
		}
		return "off"
	}
	var all []string
	for _, f := range files {
		runs := line("run/"+f.Name(), "image=")
		if to := line("nodes/"+f.Name(), "provmethod="); to != runs {
			runs += "/" + to
		}
		all = append(all, f.Name()+" "+runs+" "+line("slurm/"+f.Name(), ""))
	}
	return strings.Join(all, ", ")
}

// does runs the program and makes sure of its status and of the nodes after it.
func (l *lab) does(exit int, nodes string, args ...string) string {
	l.t.Helper()
	out := l.want(exit, "", args...)
	if now := l.nodes(); nodes != "" && now != nodes {
		l.t.Errorf("%v: got %s\nwant %s\n%s", args, now, nodes, out)
	}
	return out
}

// done is what was asked of xCAT, of Slurm and of the nodes, and forgets it.
func (l *lab) done() string {
	text, _ := os.ReadFile(l.dir + "/xcat/log")
	os.Remove(l.dir + "/xcat/log")
	return strings.ReplaceAll(strings.TrimSpace(string(text)), "\n", "; ")
}

func (l *lab) has(out string, all ...string) {
	l.t.Helper()
	for _, one := range all {
		if !strings.Contains(out, one) {
			l.t.Errorf("no %q in\n%s", one, out)
		}
	}
}

const before = "cn1 r.2 IDLE, cn2 r.2 IDLE, cn3 r.2 IDLE"

// A rollout, once more, and all of it back.
func TestDeployAndRollback(t *testing.T) {
	l := newCluster(t, "cn1", "cn2", "cn3")
	l.has(l.does(exitDone, before, "deploy", "r.3", "cn1,cn2,cn3", "--dry-run"), "cn1-cn3", "nodeset cn1-cn3 osimage=r.3", "rpower cn1-cn3 boot")
	l.does(exitUsage, before, "deploy", "r.3", "cn1,cn2,cn3") // Nobody can be asked.
	l.does(exitUsage, before, "deploy", "r.3", "cn1,cn2,cn3", "--json")
	l.does(exitUsage, before, "deploy", "r.3", "cn1", "--yes", "--after-canary", "wait")
	l.does(exitRefused, before, "deploy", "r.3", "cn1,cn2,cn3", "--yes", "--now=1", "--json")
	if did := l.done(); did != "" {
		t.Errorf("this was done all the same: %s", did)
	}

	out := l.does(exitDone, "cn1 r.3 IDLE, cn2 r.3 IDLE, cn3 r.3 IDLE", "deploy", "r.3", "cn1,cn2,cn3", "--yes", "--canary=1", "--note", "new driver", "--json")
	lines := strings.Split(strings.TrimSpace(out), "\n")
	var last struct {
		Task    string
		Changed bool
		Counts  map[string]int
	}
	if err := json.Unmarshal([]byte(lines[len(lines)-1]), &last); err != nil || last.Task != "t1" || !last.Changed || last.Counts["ready"] != 3 {
		t.Errorf("%v: the last line is %s", err, lines[len(lines)-1])
	}
	did := l.done()
	first, others, _ := strings.Cut(did, "rpower cn1 boot; ") // One node went ahead, whichever it is.
	if !strings.Contains(did, "rpower") || strings.Count(did, "rpower") != 2 || first == "" && others == "" {
		t.Errorf("this was done: %s", did)
	}
	l.has(l.does(exitDone, "", "deploy", "r.3", "cn1,cn2,cn3", "--yes"), "Nothing to do", "already")
	if did := l.done(); did != "" {
		t.Errorf("this was done once more: %s", did)
	}
	l.has(l.does(exitDone, "", "tasks"), "t1", "deploy", "done")

	l.does(exitDone, "cn1 r.2 IDLE, cn2 r.3 IDLE, cn3 r.3 IDLE", "rollback", "t1", "cn1", "--yes")
	l.does(exitDone, before, "rollback", "t1", "--yes", "--json")
	l.has(l.does(exitDone, before, "rollback", "t1", "--yes"), "Nothing to do")
	l.has(l.does(exitDone, "", "audit"), "deploy r.3", "rollback t1", "new driver")
	l.does(exitUnknown, before, "rollback", "t9", "--yes")
}

// The process is killed while a node restarts. Its nodes stay taken, and it can be gone on
// with.
func TestTheProcessOfARolloutIsKilled(t *testing.T) {
	l := newCluster(t, "cn1", "cn2")
	l.say("rsetboot", "sleep 30\n")
	l.does(exitDone, "", "deploy", "r.3", "cn1", "--yes", "--detach")
	l.until("it is told to restart", func() bool {
		text, _ := os.ReadFile(l.dir + "/etc/xcat-tower/tasks/t1/events.jsonl")
		return strings.Contains(string(text), `"to":"booting"`)
	})
	l.must(syscall.Kill(l.worker("t1"), syscall.SIGKILL))
	l.must(os.Remove(l.dir + "/xcat/say/rsetboot"))
	l.until("it is seen that nobody is at it", func() bool { _, out := l.tower("locks"); return strings.Contains(out, "interrupted") })
	l.has(l.does(exitDone, "", "locks"), "t1", "cn1", "interrupted")
	l.does(exitHeld, "", "deploy", "r.4", "cn1,cn2", "--yes")
	l.does(exitHeld, "", "deploy", "r.4", "cn1,cn2", "--yes", "--json")
	l.does(exitDone, "", "power", "reboot", "cn2", "--yes") // Nobody has this one.
	// It is aborted. The node has not been told to restart, and that is certain after a while.
	l.does(exitDone, "cn1 r.2 IDLE, cn2 r.2 IDLE", "abort", "t1")
	l.has(l.does(exitDone, "", "locks"), "No task")
}

// Some nodes do not come through it, and only those are done again.
func TestRetry(t *testing.T) {
	l := newCluster(t, "cn1", "cn2", "cn3")
	l.say("rsetboot", `case $1 in *cn2*) echo "cn2: Error: no route to host" >&2; each() { printf '%s\n' "$1" | tr , '\n' | grep -v cn2; }; for n in $(each "$1"); do echo "$n: Network"; done; exit 1 ;; esac`+"\n")
	out := l.does(exitSome, "cn1 r.3 IDLE, cn2 r.2 IDLE, cn3 r.3 IDLE", "deploy", "r.3", "cn1,cn2,cn3", "--yes", "--canary=0")
	l.has(out, "cn2  failed", "no route to host", "retry t1", "rollback t1")
	l.must(os.Remove(l.dir + "/xcat/say/rsetboot"))
	l.done()
	l.does(exitDone, "cn1 r.3 IDLE, cn2 r.3 IDLE, cn3 r.3 IDLE", "retry", "t1", "--yes")
	if did := l.done(); strings.Contains(did, "cn1") || strings.Contains(did, "cn3") || !strings.Contains(did, "rpower cn2 boot") {
		t.Errorf("this was done: %s", did)
	}
	l.has(l.does(exitDone, "", "retry", "t2", "--yes"), "Nothing to do")
}

// One node has a job. The task is paused, gone on with, and taken back.
func TestPauseResumeAndAbort(t *testing.T) {
	l := newCluster(t, "cn1", "cn2", "cn3")
	l.write("xcat/jobs", "7|RUNNING|cn2\n")
	l.does(exitDone, "", "deploy", "r.3", "cn1,cn2,cn3", "--yes", "--canary=0", "--detach")
	l.until("the others are ready", func() bool { return strings.HasPrefix(l.nodes(), "cn1 r.3 IDLE, cn2 r.2 IDLE+DRAIN, cn3 r.3 IDLE") })
	l.does(exitRefused, "", "resume", "t1") // It runs.
	l.does(exitRefused, "", "retry", "t1", "--yes")
	l.has(l.does(exitDone, "", "pause", "t1"), "paused", "resume t1")
	l.has(l.does(exitDone, "", "tasks"), "paused")
	l.does(exitRefused, "", "resume", "t1", "--now=2", "--json") // Only one of them has a job.
	go func() {
		l.until("it is gone on with", func() bool { return strings.Contains(l.nodes(), "cn2 r.3") })
		os.WriteFile(l.dir+"/xcat/jobs", nil, 0o644) // Slurm ends a job when its node restarts.
	}()
	l.does(exitDone, "cn1 r.3 IDLE, cn2 r.3 IDLE, cn3 r.3 IDLE", "resume", "t1", "--now=1")
	l.does(exitRefused, "", "abort", "t1") // It has ended.

	l.write("xcat/jobs", "8|RUNNING|cn[1,3]\n")
	l.does(exitDone, "", "deploy", "r.4", "cn1,cn2,cn3", "--yes", "--canary=0", "--detach")
	l.until("one is ready", func() bool { return strings.Contains(l.nodes(), "cn2 r.4 IDLE,") })
	// Those that have restarted keep what they have, and the others are given back.
	l.does(exitDone, "cn1 r.3 IDLE, cn2 r.4 IDLE, cn3 r.3 IDLE", "abort", "t2")
}

// Nodes are switched off, and on again.
func TestPower(t *testing.T) {
	l := newCluster(t, "cn1", "cn2")
	const on = "cn1 r.2 IDLE, cn2 r.2 IDLE"
	l.does(exitUsage, on, "power", "off", "cn1,cn2", "--yes")
	l.does(exitUsage, on, "power", "off", "cn1,cn2")
	l.does(exitRefused, on, "power", "off", "cn1,cn2", "--expect=1", "--json")
	l.does(exitDone, "cn1 off/r.2 IDLE+DRAIN, cn2 off/r.2 IDLE+DRAIN", "power", "off", "cn1,cn2", "--expect=2", "--json")
	if did := l.done(); !strings.Contains(did, "poweroff cn1") || strings.Contains(did, "rpower") {
		t.Errorf("this was done: %s", did)
	}
	l.has(l.does(exitDone, "", "power", "off", "cn1,cn2", "--expect=2"), "Nothing to do")
	l.does(exitRefused, "", "rollback", "t1", "--yes") // It has given them nothing.
	l.does(exitDone, on, "power", "on", "cn1,cn2", "--yes", "--json")
}

// A node that Slurm has down after a crash is made ready, and one that somebody has taken
// out is not touched.
// A second task waits for one that changes the same node. It goes by how the node is then.
func TestWaitingForAnotherTask(t *testing.T) {
	for _, c := range []struct {
		args        string
		exit        int
		nodes, does string
	}{
		{"deploy r.4 cn2 --yes --canary=0", exitDone, "cn1 r.3 IDLE, cn2 r.4 IDLE", "rpower cn2 boot"},
		{"deploy r.3 cn2 --yes --canary=0", exitDone, "cn1 r.3 IDLE, cn2 r.3 IDLE", ""}, // It has it by then.
		{"power reboot cn2 --yes", exitDone, "cn1 r.3 IDLE, cn2 r.3 IDLE", "rpower cn2 boot"},
		{"power reboot cn2 --yes --now=1", exitRefused, "cn1 r.3 IDLE, cn2 r.3 IDLE", ""}, // Nobody has counted it like that.
	} {
		t.Run(c.args, func(t *testing.T) {
			l := newCluster(t, "cn1", "cn2")
			l.write("xcat/jobs", "7|RUNNING|cn2\n")
			l.does(exitDone, "", "deploy", "r.3", "cn1,cn2", "--yes", "--canary=0", "--detach")
			l.until("cn1 is ready", func() bool { return strings.HasPrefix(l.nodes(), "cn1 r.3 IDLE, cn2 r.2 IDLE+DRAIN") })
			l.done()
			go func() {
				time.Sleep(4 * time.Second)
				os.WriteFile(l.dir+"/xcat/jobs", nil, 0o644)
			}()
			l.does(c.exit, c.nodes, append(strings.Fields(c.args), "--lock-wait=80s")...)
			if did := strings.Count(l.done(), "rpower cn2 boot"); did != 1+strings.Count(c.does, "rpower cn2 boot") {
				t.Errorf("cn2 was restarted %d times", did)
			}
		})
	}
}

func TestRecover(t *testing.T) {
	l := newCluster(t, "cn1", "cn2")
	l.write("xcat/slurm/cn1", "DOWN\nNode unexpectedly rebooted\n")
	l.write("xcat/slurm/cn2", "IDLE+DRAIN\nbroken fan\n")
	out := l.does(exitDone, "cn1 r.2 IDLE, cn2 r.2 IDLE+DRAIN", "recover", "--yes")
	l.has(out, "cn1", "cn2", "ready")
	if did := l.done(); strings.Contains(did, "rpower") || strings.Contains(did, "nodeset") || strings.Contains(did, "cn2") {
		t.Errorf("this was done: %s", did)
	}
}

// assign leaves nodes running, and somebody else can assign something in between.
func TestAssign(t *testing.T) {
	l := newCluster(t, "cn1", "cn2")
	l.does(exitDone, "cn1 r.2/r.3 IDLE, cn2 r.2/r.3 IDLE", "assign", "r.3", "cn1,cn2", "--yes")
	if did := l.done(); did != "nodeset cn1,cn2 osimage=r.3" {
		t.Errorf("this was done: %s", did)
	}
	x := exec.Command(l.dir+"/xcat/sbin/nodeset", "cn2", "osimage=r.4")
	x.Env = l.env
	l.must(x.Run())
	// The other one is not as it was before, so there is something to look at.
	l.has(l.does(exitSome, "cn1 r.2 IDLE, cn2 r.2/r.4 IDLE", "rollback", "t1", "--yes"), "someone assigned it r.4 in the meantime")
	l.does(exitUnknown, "", "assign", "r.9", "cn1", "--yes")
}
