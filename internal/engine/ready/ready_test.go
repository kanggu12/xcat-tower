package ready

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/kanggu12/xcat-tower/internal/core/fact"
	"github.com/kanggu12/xcat-tower/internal/core/reason"
	"github.com/kanggu12/xcat-tower/internal/core/settings"
	"github.com/kanggu12/xcat-tower/internal/machine/run"
	"github.com/kanggu12/xcat-tower/internal/machine/xcat"
)

// cluster are nodes on which "check X" passes when X is up, and "start X" brings it up.
type cluster struct {
	mu    sync.Mutex
	up    map[string]bool                                           // "n1 gpfs"
	odd   func(node, line string) (a fact.Of[xcat.Answer], ok bool) // Answers in place of all that.
	calls []string                                                  // "n1 start gpfs", in their order.
	most  map[string]int                                            // How many had the same step at the same time.
	now   map[string]int
	takes time.Duration
}

func (c *cluster) Shell(ctx context.Context, names []string, line string, _ time.Duration) map[string]fact.Of[xcat.Answer] {
	if _, rest, ok := strings.Cut(line, "fi; "); ok { // Without a flock it is the bare line.
		line = rest
	}
	verb, what, _ := strings.Cut(line, " ")
	c.mu.Lock()
	c.now[what] += len(names)
	c.most[what] = max(c.most[what], c.now[what])
	c.mu.Unlock()
	select {
	case <-ctx.Done():
	case <-time.After(c.takes):
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.now[what] -= len(names)
	all := map[string]fact.Of[xcat.Answer]{}
	for _, n := range names {
		c.calls = append(c.calls, n+" "+line)
		if c.odd != nil {
			if a, ok := c.odd(n, line); ok {
				all[n] = a
				continue
			}
		}
		a := xcat.Answer{Said: []string{""}}
		if verb == "start" {
			c.up[n+" "+what] = true
		} else if !c.up[n+" "+what] {
			a = xcat.Answer{Exit: 1, Said: []string{what + " is down", ""}}
		}
		all[n] = fact.Some(a)
	}
	return all
}

func (c *cluster) count(line string) (n int) {
	c.mu.Lock()
	defer c.mu.Unlock()
	for _, l := range c.calls {
		if l == line {
			n++
		}
	}
	return n
}

func crew(up ...string) (*Crew, *cluster) {
	c := &cluster{up: map[string]bool{}, most: map[string]int{}, now: map[string]int{}}
	for _, u := range up {
		c.up[u] = true
	}
	twice := 2
	steps := map[string]settings.Step{}
	for _, name := range []string{"gpfs", "slurmd"} {
		s := settings.Step{Check: "check " + name, Run: "start " + name, Retry: &twice, Fanout: 25}
		s.Timeout.Duration = 60 * time.Millisecond
		steps[name] = s
	}
	return &Crew{Nodes: c, Steps: steps, Pace: 5 * time.Millisecond}, c
}

// through takes nodes through steps, and returns why those stopped that did not come through.
func through(c *Crew, ctx context.Context, nodes, steps []string) map[string]error {
	var mu sync.Mutex
	came, failed := map[string]int{}, map[string]error{}
	c.Do(ctx, nodes, steps, func(some []string, why error) {
		mu.Lock()
		defer mu.Unlock()
		for _, n := range some {
			if came[n]++; why != nil {
				failed[n] = why
			}
		}
	})
	for _, n := range nodes {
		if came[n] != 1 {
			failed[n] = fmt.Errorf("told %d times", came[n])
		}
	}
	return failed
}

func TestAStepIsTakenWhereItIsNeeded(t *testing.T) {
	w, c := crew("n1 gpfs", "n1 slurmd", "n2 slurmd")
	if got := through(w, t.Context(), []string{"n1", "n2", "n3"}, []string{"gpfs", "slurmd"}); len(got) != 0 {
		t.Errorf("got %v", got)
	}
	for line, want := range map[string]int{"n1 start gpfs": 0, "n1 start slurmd": 0, "n2 start gpfs": 1, "n2 start slurmd": 0, "n3 start gpfs": 1, "n3 start slurmd": 1, "n2 check gpfs": 2} {
		if got := c.count(line); got != want {
			t.Errorf("%s: %d times", line, got)
		}
	}
	if slices.Index(c.calls, "n3 check slurmd") < slices.Index(c.calls, "n3 start gpfs") {
		t.Errorf("out of turn: %q", c.calls)
	}
}

// A command that ends well has done nothing until the check says so.
func TestWhatACommandSaysDoesNotCount(t *testing.T) {
	w, c := crew()
	c.odd = func(node, line string) (fact.Of[xcat.Answer], bool) {
		return fact.Some(xcat.Answer{}), node == "n1" && line == "start gpfs"
	}
	got := through(w, t.Context(), []string{"n1", "n2"}, []string{"gpfs", "slurmd"})
	var r *reason.Reason
	if len(got) != 1 || !errors.As(got["n1"], &r) || r.Code != reason.NotReady || r.About != "gpfs: gpfs is down" {
		t.Errorf("got %v", got)
	}
	if c.count("n1 start gpfs") != 3 || c.count("n1 check slurmd") != 0 || !c.up["n2 slurmd"] {
		t.Errorf("called %q", c.calls)
	}
}

func TestACommandThatFails(t *testing.T) {
	w, c := crew()
	c.odd = func(_, line string) (fact.Of[xcat.Answer], bool) {
		return fact.Some(xcat.Answer{Exit: 1, Said: []string{"mmstartup: no license", ""}}), line == "start gpfs"
	}
	if got := through(w, t.Context(), []string{"n1"}, []string{"gpfs"}); len(got) != 1 || got["n1"].Error() != "not-ready: gpfs: mmstartup: no license" {
		t.Errorf("got %v", got)
	}
	if c.count("n1 start gpfs") != 3 {
		t.Errorf("called %q", c.calls)
	}
}

// Whoever did not answer is asked again. Nothing is done to a node that has not said that it
// needs it.
func TestACheckWithoutAnAnswer(t *testing.T) {
	for name, a := range map[string]fact.Of[xcat.Answer]{"lost": fact.Unknown[xcat.Answer](nil), "late": fact.Some(xcat.Answer{Exit: 124})} {
		w, c := crew("n1 gpfs")
		asked := 0
		c.odd = func(_, line string) (fact.Of[xcat.Answer], bool) {
			asked++
			return a, asked < 4
		}
		if got := through(w, t.Context(), []string{"n1"}, []string{"gpfs"}); len(got) != 0 || c.count("n1 start gpfs") != 0 || asked != 4 {
			t.Errorf("%s: got %v after %q", name, got, c.calls)
		}
		c.odd = func(string, string) (fact.Of[xcat.Answer], bool) { return a, true }
		if got := through(w, t.Context(), []string{"n1"}, []string{"gpfs"}); len(got) != 1 || c.count("n1 start gpfs") != 0 {
			t.Errorf("%s: got %v after %q", name, got, c.calls)
		}
	}
}

// One node that hangs is in nobody's way.
func TestEachAtItsOwnPace(t *testing.T) {
	w, c := crew("n2 gpfs", "n3 gpfs")
	s := w.Steps["gpfs"]
	s.Run, s.Timeout.Duration = "", 300*time.Millisecond // There is only something to wait for.
	w.Steps["gpfs"] = s
	done := make(chan map[string]error)
	began := time.Now()
	go func() { done <- through(w, t.Context(), []string{"n1", "n2", "n3"}, []string{"gpfs", "slurmd"}) }()
	for c.count("n3 check slurmd") < 2 {
		if time.Since(began) > 200*time.Millisecond {
			t.Fatal("n3 waits for n1")
		}
		time.Sleep(time.Millisecond)
	}
	if got := <-done; len(got) != 1 || got["n1"] == nil || got["n1"].Error() != "not-ready: gpfs: gpfs is down" {
		t.Errorf("got %v", got)
	}
}

func TestOnlySoManyAtATime(t *testing.T) {
	w, c := crew()
	c.takes = 3 * time.Millisecond
	s := w.Steps["gpfs"]
	s.Fanout, s.Timeout.Duration = 3, time.Second
	w.Steps["gpfs"] = s
	var all sync.WaitGroup
	for _, group := range []string{"a", "b"} { // Two groups of nodes that came back at different times.
		all.Go(func() {
			var names []string
			for i := range 10 {
				names = append(names, group+string(rune('0'+i)))
			}
			if got := through(w, t.Context(), names, []string{"gpfs", "slurmd"}); len(got) != 0 {
				t.Errorf("got %v", got)
			}
		})
	}
	all.Wait()
	if c.most["gpfs"] > 3 || c.most["slurmd"] < 3 {
		t.Errorf("at the same time %v", c.most)
	}
}

// here is a command on this machine that brings a step up on nodes.
type here struct {
	c    *cluster
	args [][]string
}

func (h *here) Run(_ context.Context, c run.Cmd) (run.Result, error) {
	h.args = append(h.args, c.Args)
	h.c.mu.Lock()
	defer h.c.mu.Unlock()
	for _, n := range strings.Split(c.Args[len(c.Args)-1], ",") {
		h.c.up[n+" gpfs"] = true
	}
	return run.Result{Stdout: "did it\n"}, nil
}

func TestACommandHere(t *testing.T) {
	w, c := crew("n1 gpfs")
	h := &here{c: c}
	var log bytes.Buffer
	w.Here, w.SSH, w.Log = h, "-F /etc/ssh/nodes", &log
	s := w.Steps["gpfs"]
	s.Run, s.Here = "", []string{"license", "--ssh={ssh_options}", "{ssh_options}", "{nodes}"}
	w.Steps["gpfs"] = s
	if got := through(w, t.Context(), []string{"n1", "n2", "n3"}, []string{"gpfs"}); len(got) != 0 {
		t.Errorf("got %v", got)
	}
	if len(h.args) != 1 || !slices.Equal(h.args[0], []string{"license", "--ssh=-F /etc/ssh/nodes", "-F", "/etc/ssh/nodes", "n2,n3"}) {
		t.Errorf("ran %q", h.args)
	}
	if log.String() != "here: gpfs: did it\n" {
		t.Errorf("wrote down %q", log.String())
	}
}

func TestStopped(t *testing.T) {
	w, c := crew()
	s := w.Steps["gpfs"]
	s.Run, s.Timeout.Duration = "", time.Hour
	w.Steps["gpfs"] = s
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Millisecond)
	defer cancel()
	if got := through(w, ctx, []string{"n1", "n2"}, []string{"gpfs"}); len(got) != 2 || got["n1"].Error() != "stopped" {
		t.Errorf("got %v after %q", got, c.calls)
	}
}
