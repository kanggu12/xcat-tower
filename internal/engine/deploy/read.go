//go:build linux

package deploy

import (
	"context"
	"maps"
	"slices"
	"time"

	"github.com/kanggu12/xcat-tower/internal/core/fact"
	"github.com/kanggu12/xcat-tower/internal/core/queue"
	"github.com/kanggu12/xcat-tower/internal/core/rollout"
)

// read has something read that a decision waits for, but for what is being read already.
func (e *Engine) read(ctx context.Context, r rollout.Read) {
	now := e.reading[r.What]
	if now == nil {
		now = map[string]bool{}
		e.reading[r.What] = now
	}
	if r.What == rollout.Queue && len(now) > 0 {
		return // It answers for all nodes at the same time.
	}
	if e.readings >= slots || e.Now().Before(e.rests[r.What]) {
		return // It is asked for again when one of them has ended, or a moment later.
	}
	names := slices.DeleteFunc(slices.Clone(r.Nodes), func(n string) bool { return now[n] })
	if len(names) == 0 {
		return
	}
	if r.What == rollout.Queue {
		names = nil
		for i := range e.Plan.Nodes {
			if n := &e.Plan.Nodes[i]; !n.Outside {
				names = append(names, n.Name)
			}
		}
	}
	if r.What == rollout.Power {
		names = names[:min(len(names), lone)]
	}
	for _, n := range names {
		now[n] = true
	}
	e.readings++
	at := e.Now()
	look := func() func() { return e.serving(ctx, names, at) }
	if r.What != rollout.Serving {
		nodes := e.nodes(names)
		look = func() func() { return e.look(ctx, r.What, nodes, at) }
	}
	go func() {
		see := look()
		e.ended <- func() error {
			for _, n := range names {
				delete(now, n)
			}
			e.readings--
			if ctx.Err() == nil { // What was cut off says nothing.
				see()
			}
			return nil
		}
	}()
}

// look reads something. What it returns has it known.
func (e *Engine) look(ctx context.Context, what rollout.What, nodes []*rollout.Node, at time.Time) func() {
	set := func(n *rollout.Node, to func(s *rollout.Seen)) {
		s := e.world.Nodes[n.Name]
		to(&s)
		e.world.Nodes[n.Name] = s
	}
	// since keeps the time from which on something has gone wrong.
	since := func(from *time.Time, wrong bool) {
		switch {
		case !wrong:
			*from = time.Time{}
		case from.IsZero():
			*from = at
		}
	}
	switch what {
	case rollout.Queue:
		got, err := e.Cluster.Queue(ctx, nodes)
		came := e.Now()
		return func() {
			since(&e.world.Mute, err != nil)
			for _, n := range nodes {
				q := got[n.Name]
				if err != nil {
					q = fact.Unknown[queue.Node](err)
				}
				is, ok := q.Get()
				set(n, func(s *rollout.Seen) {
					s.Queue, s.QueueAt, s.QueueCame = q, at, came
					since(&s.QueueOff, !ok || !is.Jobs.Known())
				})
			}
		}
	case rollout.Live:
		got, err := e.Cluster.Life(ctx, nodes)
		came := e.Now()
		return func() {
			since(&e.world.Down, err != nil)
			if err != nil { // A node must not look silent because nobody could ask it.
				e.world.Unheard = came
				e.rests[what] = at.Add(rests)
				return
			}
			for _, n := range nodes {
				l := got[n.Name]
				set(n, func(s *rollout.Seen) {
					s.Live, s.LiveAt, s.LiveCame, s.Status, s.StatusAt = l.Live, at, came, l.Status, l.StatusAt
				})
			}
		}
	case rollout.Placing:
		got, err := e.Cluster.Places(ctx, nodes)
		came := e.Now()
		return func() {
			since(&e.world.Down, err != nil)
			if err != nil {
				e.world.Unheard = came
				for _, n := range nodes {
					bad := rollout.Placed{Assigned: fact.Unknown[string](err), Boots: fact.Unknown[string](err), Loads: fact.Unknown[bool](err)}
					set(n, func(s *rollout.Seen) { s.Placed, s.PlacedAt, s.PlacedCame = bad, at, came; since(&s.PlacedOff, true) })
				}
				return
			}
			for i, bad := range got.Wrong {
				e.world.Wrong[i] = bad
			}
			for i := range got.Fine {
				delete(e.world.Wrong, i)
			}
			for i, is := range got.Loading {
				e.world.Loading[i] = is
			}
			for _, n := range nodes {
				p := got.Nodes[n.Name]
				set(n, func(s *rollout.Seen) {
					s.Placed, s.PlacedAt, s.PlacedCame = p, at, came
					since(&s.PlacedOff, !p.Assigned.Known() || !p.Boots.Known() || !p.Loads.Known())
				})
			}
		}
	default:
		got := e.Cluster.Power(ctx, nodes)
		came := e.Now()
		return func() {
			for _, n := range nodes {
				set(n, func(s *rollout.Seen) { s.Power, s.PowerAt, s.PowerCame = got[n.Name], at, came })
			}
		}
	}
}

// serving looks at service nodes. What it returns has it known.
func (e *Engine) serving(ctx context.Context, servers []string, at time.Time) func() {
	images := map[string]bool{}
	for i := range e.Plan.Nodes {
		if n := &e.Plan.Nodes[i]; e.Plan.Assign && len(n.Servers) > 0 {
			images[n.To] = true
		}
	}
	got, err := e.Cluster.Serving(ctx, servers, slices.Sorted(maps.Keys(images)))
	came := e.Now()
	return func() {
		if err != nil { // It is xCAT here that does not work.
			e.rests[rollout.Serving] = at.Add(rests)
			return
		}
		for _, s := range servers {
			was := e.world.Servers[s]
			is := rollout.Server{At: at, Came: came, Why: got[s].Why, Has: got[s].Has, Back: was.Back}
			switch {
			case is.Why == nil && !was.Off.IsZero():
				is.Back = at
			case is.Why != nil && was.Off.IsZero():
				is.Off = at
			case is.Why != nil:
				is.Off = was.Off
			}
			e.world.Servers[s] = is
		}
	}
}
