// Package ready takes nodes through the steps that a site has set for them: those that make
// a node ready to work, and those that make it ready to go down.
//
// Each step is a check, and something to do where that does not pass. What a command says
// about itself does not count: a step has been taken when its check passes after it.
package ready

import (
	"cmp"
	"context"
	"encoding/base64"
	"fmt"
	"io"
	"maps"
	"os"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/kanggu12/xcat-tower/internal/core/fact"
	"github.com/kanggu12/xcat-tower/internal/core/reason"
	"github.com/kanggu12/xcat-tower/internal/core/settings"
	"github.com/kanggu12/xcat-tower/internal/machine/run"
	"github.com/kanggu12/xcat-tower/internal/machine/xcat"
)

// Lock is a file on the nodes that is locked while something is done there. The script that
// does the same steps when a node boots by itself has it, too.
const Lock = "/run/xcat-tower.lock"

const (
	// checking is how long a check may take. One that has not answered by then is asked
	// again: a file system that is only slow is not one that is missing.
	checking = time.Minute
	// between is the time between two checks, and rest the one after something that failed.
	between, rest = 3 * time.Second, 10 * time.Second
)

// Shell runs a line of shell on nodes.
type Shell interface {
	Shell(ctx context.Context, names []string, line string, limit time.Duration) map[string]fact.Of[xcat.Answer]
}

// Crew takes nodes through steps.
type Crew struct {
	Nodes  Shell
	Here   run.Runner // For the commands that run on this machine, with Env.
	Env    []string
	SSH    string   // The options that ssh is given, for the same.
	Keep   *os.File // Stays open in them, as run.Cmd has it.
	Steps  map[string]settings.Step
	Script func(step string) ([]byte, error) // The script of a step, as it was when the task began.
	Log    io.Writer                         // Gets what the commands say.
	Pace   time.Duration                     // Between two checks. 0 is what is usual.

	mu    sync.Mutex
	doors map[string]*door
	log   sync.Mutex
}

// Do takes nodes through steps, each at its own pace: one that hangs holds up no other. came
// is given each node once, as soon as it has come through, or with where and why it stopped.
// It can be called from several sides at the same time.
func (c *Crew) Do(ctx context.Context, nodes, steps []string, came func(nodes []string, why error)) {
	w := &walk{Crew: c, ctx: ctx, steps: steps, came: came}
	w.from(nodes, 0)
	w.wg.Wait()
}

type walk struct {
	*Crew
	ctx   context.Context
	steps []string
	came  func(nodes []string, why error)
	wg    sync.WaitGroup
}

// from has nodes go on with a step.
func (w *walk) from(nodes []string, i int) {
	if len(nodes) == 0 {
		return
	}
	if i == len(w.steps) {
		w.came(nodes, nil)
		return
	}
	name := w.steps[i]
	s := w.Steps[name]
	most := max(1, s.Fanout)
	for part := range slices.Chunk(nodes, most) {
		w.wg.Go(func() {
			d := w.door(name)
			d.in(len(part), most)
			w.step(name, s, part, func(passed []string) {
				d.out(len(passed))
				w.from(passed, i+1)
			}, func(node string, why error) {
				d.out(1)
				w.came([]string{node}, why)
			})
		})
	}
}

// step takes nodes through one step. Each of them is given to passed or to failed.
func (w *walk) step(name string, s settings.Step, nodes []string, passed func([]string), failed func(string, error)) {
	type state struct {
		tries int
		until time.Time // When what was done last should have had its effect.
		is    string    // What the check came to.
		did   string    // What went wrong with what was done, if something did.
	}
	acts := s.Run != "" || s.Script != "" || len(s.Here) > 0
	of := map[string]*state{}
	for _, n := range nodes {
		of[n] = &state{until: time.Now().Add(s.Timeout.Duration)}
	}
	most := 1 // How often something is done.
	if s.Retry != nil {
		most += *s.Retry
	}
	pace := between
	if w.Pace > 0 {
		pace = w.Pace
	}
	for left := nodes; len(left) > 0; {
		answers := w.Nodes.Shell(w.ctx, left, s.Check, min(checking, s.Timeout.Duration))
		if err := w.ctx.Err(); err != nil {
			for _, n := range left {
				failed(n, reason.New(reason.Stopped, ""))
			}
			return
		}
		var good, now, wait []string
		for _, n := range left {
			at := of[n]
			a, known := answers[n].Get()
			late := time.Now().After(at.until)
			switch {
			case known && a.Exit == 0:
				good = append(good, n)
				continue
			// A check that did not answer says nothing about the step.
			case !known:
				at.is = "the node does not answer"
			default:
				at.is = Came(a)
			}
			switch {
			case known && !a.Late() && acts && (at.tries == 0 || late) && at.tries < most:
				now = append(now, n)
			case late:
				failed(n, reason.New(reason.NotReady, name+": "+cmp.Or(at.did, at.is)))
			default:
				wait = append(wait, n)
			}
		}
		if len(good) > 0 {
			passed(good)
		}
		if len(now) > 0 {
			for _, n := range now {
				of[n].tries++
				of[n].until = time.Now().Add(s.Timeout.Duration)
			}
			for n, a := range w.act(name, s, now) {
				of[n].did = ""
				if a.Exit != 0 { // Nothing will come of that. It is tried again soon.
					of[n].did = a.Last()
					if a.Late() {
						of[n].did = fmt.Sprintf("it did not end in %s", s.Timeout)
					}
					of[n].until = time.Now().Add(min(rest, 3*pace))
				}
			}
		} else if len(wait) > 0 {
			select {
			case <-w.ctx.Done():
			case <-time.After(pace):
			}
		}
		left = append(wait, now...)
	}
}

// Came is what a check came to that did not pass, in words.
func Came(a xcat.Answer) string {
	switch {
	case a.Late():
		return "its check does not end"
	case strings.TrimSpace(strings.Join(a.Said, "")) == "":
		return fmt.Sprintf("its check ends with %d", a.Exit)
	}
	return a.Last()
}

// act does what a step has for nodes that do not pass its check, and returns what it came
// to on each.
func (w *walk) act(name string, s settings.Step, nodes []string) map[string]xcat.Answer {
	limit := s.Timeout.Duration
	all := map[string]xcat.Answer{}
	if len(s.Here) > 0 {
		args := make([]string, 0, len(s.Here))
		for _, a := range s.Here {
			if a == "{ssh_options}" { // Alone it is as many words as it has.
				args = append(args, strings.Fields(w.SSH)...)
				continue
			}
			args = append(args, strings.NewReplacer("{nodes}", strings.Join(nodes, ","), "{ssh_options}", w.SSH).Replace(a))
		}
		r, err := w.Here.Run(w.ctx, run.Cmd{Args: args, Env: w.Env, Timeout: limit, Keep: w.Keep})
		a := xcat.Answer{Said: strings.Split(strings.TrimSpace(r.Stdout+r.Stderr), "\n")}
		if err != nil {
			a.Exit = 1
			if strings.TrimSpace(r.Stdout+r.Stderr) == "" {
				a.Said = []string{err.Error()}
			}
		}
		for _, n := range nodes {
			all[n] = a
		}
		w.note(name, all, true)
		return all
	}
	line := s.Run
	if s.Script != "" {
		text, err := w.Script(name)
		if err != nil {
			for _, n := range nodes {
				all[n] = xcat.Answer{Exit: 1, Said: []string{err.Error()}}
			}
			return all
		}
		line = file(text)
	}
	// With --close, a daemon that is started has nothing of the lock, which would be its as
	// long as it runs.
	line = fmt.Sprintf("if command -v flock >/dev/null; then exec flock --close -E 124 -w %d %s sh -c %s; fi; %s", max(1, int(limit.Seconds())), Lock, xcat.Quote(line), line)
	for n, got := range w.Nodes.Shell(w.ctx, nodes, line, limit) {
		a, ok := got.Get()
		if !ok {
			a = xcat.Answer{Exit: 255, Said: []string{"the node was lost while it was done"}}
		}
		all[n] = a
	}
	w.note(name, all, false)
	return all
}

// file is the line that has a node run a script. It is not left behind there.
func file(text []byte) string {
	return "s=$(mktemp /run/xcat-tower.XXXXXX) && echo " + base64.StdEncoding.EncodeToString(text) + " | base64 -d >$s && chmod 700 $s && { $s; e=$?; rm -f $s; exit $e; }"
}

// note writes down what a command has said, with the node and the step before each line.
func (w *walk) note(step string, said map[string]xcat.Answer, once bool) {
	if w.Log == nil {
		return
	}
	var b strings.Builder
	for _, n := range slices.Sorted(maps.Keys(said)) {
		who := n
		if once { // It ran here, for all of them.
			who = "here"
		}
		for _, l := range said[n].Said {
			if strings.TrimSpace(l) != "" {
				fmt.Fprintf(&b, "%s: %s: %s\n", who, step, l)
			}
		}
		if once {
			break
		}
	}
	w.log.Lock()
	defer w.log.Unlock()
	_, _ = io.WriteString(w.Log, b.String())
}

// door lets only so many nodes into a step at the same time, from every group of them.
type door struct {
	mu     sync.Mutex
	free   *sync.Cond
	inside int
}

func (c *Crew) door(step string) *door {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.doors == nil {
		c.doors = map[string]*door{}
	}
	d := c.doors[step]
	if d == nil {
		d = &door{}
		d.free = sync.NewCond(&d.mu)
		c.doors[step] = d
	}
	return d
}

func (d *door) in(n, most int) {
	d.mu.Lock()
	defer d.mu.Unlock()
	for d.inside > 0 && d.inside+n > most {
		d.free.Wait()
	}
	d.inside += n
}

func (d *door) out(n int) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.inside -= n
	d.free.Broadcast()
}
