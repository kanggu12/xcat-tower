package slurm

import (
	"context"
	"os"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/kanggu12/xcat-tower/internal/core/fact"
	"github.com/kanggu12/xcat-tower/internal/core/queue"
	"github.com/kanggu12/xcat-tower/internal/machine/run"
)

// fake answers for Slurm's commands.
type fake struct {
	mu    sync.Mutex
	nodes string
	jobs  string
	later string          // The jobs when they are asked for again, or "" for the same.
	fails map[string]bool // By a word that is in the command.
	calls []string
}

func (f *fake) Run(_ context.Context, c run.Cmd) (run.Result, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	line := strings.Join(c.Args, " ")
	f.calls = append(f.calls, line)
	for word := range f.fails {
		if strings.Contains(line, word) {
			return run.Result{}, &run.Failed{Name: word, Exit: 1, Stderr: "Unable to contact slurm controller (connect failure)"}
		}
	}
	if strings.Contains(line, "squeue") {
		out := f.jobs
		if f.later != "" {
			f.jobs = f.later
		}
		return run.Result{Stdout: out}, nil
	}
	return run.Result{Stdout: f.nodes}, nil
}

func TestNodes(t *testing.T) {
	text, err := os.ReadFile("testdata/nodes.txt") // From Slurm 22.05.
	if err != nil {
		t.Fatal(err)
	}
	f := &fake{nodes: string(text), jobs: "2|PENDING|\n3|PENDING|\n1|RUNNING|cn1\n7|COMPLETING|cn[1-2]\n"}
	got, err := (&Slurm{Run: f}).Nodes(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]queue.Node{
		// The reason has the words of a state in it.
		"cn1": {State: "ALLOCATED+DRAIN", Reason: "xcat-tower t47 State=IDLE a | b [root@2026-12-24T12:53:44]", Jobs: fact.Some(2)},
		"cn2": {State: "IDLE", Jobs: fact.Some(1)},
		"cn3": {State: "DOWN", Reason: "broken disk [root@2026-12-24T12:53:44]", Jobs: fact.Some(0)},
	}
	for name, w := range want {
		if got[name] != w {
			t.Errorf("%s: got %+v", name, got[name])
		}
	}
	if len(got) != 3 || !got["cn1"].Out() || got["cn2"].Out() || !got["cn3"].Out() {
		t.Errorf("got %+v", got)
	}
}

// A node whose jobs are not known must not look like one that has none.
func TestHalfAnAnswerIsNone(t *testing.T) {
	const one = "NodeName=cn1 State=IDLE\n"
	for _, f := range []*fake{
		{nodes: one, fails: map[string]bool{"squeue": true}},
		{jobs: "", fails: map[string]bool{"scontrol": true}},
		{nodes: one, jobs: "1|RUNNING|cn[1-\n"},
		{nodes: one, jobs: "1|RUNNING\n"},
		{nodes: "NodeName=cn1 Arch=x86_64 Cores"},
		{nodes: "slurm_load_node: something new"},
		{nodes: ""}, // As if there were no nodes, and each one had no jobs.
		{nodes: one, jobs: "1|RUNNING|cn2\n"},
	} {
		if got, err := (&Slurm{Run: f, Again: time.Millisecond}).Nodes(t.Context()); err == nil {
			t.Errorf("%+v: got %+v", f, got)
		}
	}
	if got, err := (&Slurm{Run: &fake{nodes: "No nodes in the system\n"}}).Nodes(t.Context()); err != nil || len(got) != 0 {
		t.Errorf("no nodes: got %+v, %v", got, err)
	}
}

// The two commands run side by side. A job that starts between them is on the node,
// and not yet in the list of jobs.
func TestANodeInUseHasAJobOrIsNotKnown(t *testing.T) {
	for _, state := range []string{"ALLOCATED", "MIXED", "IDLE+COMPLETING", "MIXED*"} {
		f := &fake{nodes: "NodeName=cn1 State=" + state + "\n", jobs: "\n", later: "1|RUNNING|cn1\n"}
		got, err := (&Slurm{Run: f, Again: time.Millisecond}).Nodes(t.Context())
		if err != nil || !fact.Is(got["cn1"].Jobs, 1) || len(f.calls) != 4 {
			t.Errorf("%s, and the job was there a moment later: %+v, %v, %d calls", state, got, err, len(f.calls))
		}
		// The jobs of others are hidden from this user, and stay so.
		f = &fake{nodes: "NodeName=cn1 State=" + state + "\nNodeName=cn2 State=IDLE\n", jobs: "\n"}
		got, err = (&Slurm{Run: f, Again: time.Millisecond}).Nodes(t.Context())
		if err != nil || got["cn1"].Jobs.Known() || !fact.Is(got["cn2"].Jobs, 0) || len(f.calls) != 4 {
			t.Errorf("%s, and no job is shown: %+v, %v, %d calls", state, got, err, len(f.calls))
		}
	}
}

func TestTheNextControllerIsAsked(t *testing.T) {
	f := &fake{nodes: "NodeName=cn1 State=IDLE\n", fails: map[string]bool{"ctl01": true}}
	s := &Slurm{Run: f, Hosts: []string{"root@ctl01", "root@ctl02"}, SSHOptions: "-p 2222"}
	if got, err := s.Nodes(t.Context()); err != nil || len(got) != 1 {
		t.Fatalf("got %+v, %v", got, err)
	}
	want := "ssh -p 2222 -o BatchMode=yes -o ConnectTimeout=5 -- root@ctl02 PATH=$PATH:/usr/bin:/opt/slurm/bin 'squeue' '--local' '-a' '-h' '-o' '%A|%T|%N'"
	if !slices.Contains(f.calls, want) {
		t.Errorf("called\n%s", strings.Join(f.calls, "\n"))
	}
	f.fails["ctl02"] = true
	if _, err := s.Nodes(t.Context()); err == nil || !strings.Contains(err.Error(), "ctl01") || !strings.Contains(err.Error(), "ctl02") {
		t.Errorf("got %v", err)
	}
}

func TestExpand(t *testing.T) {
	for list, want := range map[string]string{ // As scontrol show hostnames has them.
		"":                          "",
		"cn1":                       "cn1",
		"cn[1-3,7],a[01-02]b[1-2]":  "cn1 cn2 cn3 cn7 a01b1 a01b2 a02b1 a02b2",
		"cn[08-11]":                 "cn08 cn09 cn10 cn11",
		"gpu-a,x[1]-ib":             "gpu-a x1-ib",
		"cn[1-":                     "error",
		"cn1]":                      "error",
		"cn[3-1]":                   "error",
		"cn[a]":                     "error",
		"cn[1-99999999]":            "error",
		"cn[0-9223372036854775807]": "error", // One more than that is less than nothing.
		"a[1-9999]b[1-9999]c[1-99]": "error",
	} {
		got, err := expand(list)
		if err != nil {
			got = []string{"error"}
		}
		if strings.Join(got, " ") != want {
			t.Errorf("%s: got %d names, %v", list, len(got), err)
		}
	}
}

func FuzzExpand(f *testing.F) {
	f.Add("cn[1-3,7],a[01-02]b[1-2]")
	f.Fuzz(func(t *testing.T, list string) {
		if names, err := expand(list); err == nil && slices.Contains(names, "") && !strings.Contains(list, "[") {
			t.Errorf("%q has a node without a name", list)
		}
	})
}
