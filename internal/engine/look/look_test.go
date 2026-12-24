package look_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/kanggu12/xcat-tower/internal/core/fact"
	"github.com/kanggu12/xcat-tower/internal/core/queue"
	"github.com/kanggu12/xcat-tower/internal/core/state"
	"github.com/kanggu12/xcat-tower/internal/engine/demo"
	"github.com/kanggu12/xcat-tower/internal/engine/look"
)

// odd is the demo with some of its answers changed.
type odd struct {
	*demo.Cluster
	queue  func() (look.Queue, error)
	slurmd bool
	parts  [][]string // What Running reports by.
}

func (o odd) Queue(ctx context.Context) (look.Queue, error) {
	if o.queue == nil {
		return o.Cluster.Queue(ctx)
	}
	return o.queue()
}

func (o odd) Running(ctx context.Context, names []string, heard func(map[string]fact.Of[state.Running])) map[string]fact.Of[state.Running] {
	all := o.Cluster.Running(ctx, names, nil)
	for n, r := range all {
		if live, ok := r.Get(); ok && o.slurmd {
			live.Slurmd = true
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
