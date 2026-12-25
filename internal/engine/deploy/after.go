//go:build linux

package deploy

import (
	"errors"

	"github.com/kanggu12/xcat-tower/internal/core/cluster"
	"github.com/kanggu12/xcat-tower/internal/core/fact"
	"github.com/kanggu12/xcat-tower/internal/core/reason"
	"github.com/kanggu12/xcat-tower/internal/core/rollout"
	"github.com/kanggu12/xcat-tower/internal/core/task"
	"github.com/kanggu12/xcat-tower/internal/engine/look"
	"github.com/kanggu12/xcat-tower/internal/machine/xcat"
)

// Back is what each node gets when a task is taken back: what it ran before that, or what
// it was assigned where nobody knows what it ran. Nodes that the task has not touched are
// not in it.
func Back(p *rollout.Plan, r *rollout.Run, v *look.View, packed func(i cluster.Image) xcat.Packed) map[string]Goal {
	now := map[string]string{}
	for _, n := range v.Nodes {
		now[n.Name] = n.Assigned
	}
	all := map[string]Goal{}
	for i := range p.Nodes {
		n := &p.Nodes[i]
		assigned, there := now[n.Name]
		if at := r.Nodes[n.Name].State; !there || at == rollout.Waiting || at == rollout.Skipped {
			continue
		}
		to := n.Had
		if n.Ran != "" && !n.Stay { // Such a node has only been assigned something else.
			to = n.Ran
		}
		image, defined := v.Images[to]
		// Under the same name there can be another build by now.
		same := n.Stay || n.Ran == "" || n.RanID == "" || fact.Is(packed(image.Image).ID, n.RanID)
		switch {
		case assigned != n.To && assigned != to:
			// Whoever has done that wants it so.
			all[n.Name] = Goal{Why: reason.New(reason.AssignedOther, assigned)}
		case to == "" || !defined || !same:
			all[n.Name] = Goal{Why: reason.New(reason.NoWayBack, assigned)}
		default:
			all[n.Name] = Goal{Image: to}
		}
	}
	return all
}

// Again is what each node gets that has not come through a task: the same once more. What
// it had before that one is still what it can go back to.
func Again(p *rollout.Plan, r *rollout.Run) map[string]Goal {
	all := map[string]Goal{}
	for i := range p.Nodes {
		n := &p.Nodes[i]
		if at := r.Nodes[n.Name].State; at == rollout.Failed || at == rollout.Skipped {
			all[n.Name] = Goal{Image: n.To, Had: n.Had, Ran: n.Ran, RanID: n.RanID}
		}
	}
	return all
}

// Weight is what it means that a node was left out.
type Weight int

const (
	Fine   Weight = iota // It is as it was asked for.
	Kept                 // It is one that is never touched like that, whoever asks.
	Missed               // Somebody wants it, and does not get it.
	Unread               // The same, because something about it is not known.
)

// Weight tells that for one of the nodes that the plan leaves out.
func (p *Plan) Weight(l Left) Weight {
	var r *reason.Reason
	if !errors.As(l.Why, &r) {
		return Unread
	}
	switch r.Code {
	case reason.Already, reason.HasIt, reason.IsOn, reason.Works:
		return Fine
	case reason.IsOff:
		if p.Kind == task.PowerOff {
			return Fine
		}
		return Missed
	case reason.Protected, reason.NoServer, reason.Manages, reason.OnDisk, reason.Installs, reason.KeptOut, reason.NoSteps, reason.InTask, reason.Outside:
		return Kept
	case reason.Unscheduled, reason.NotListed, reason.Unseen, reason.Serves, reason.NodeArch, reason.OnServiceN, reason.ServerSilent, reason.ServerLacks, reason.HandStart, reason.NoStart,
		reason.NoWayBack, reason.AssignedOther, reason.NoNode,
		reason.Undefined, reason.NotLoaded, reason.Rejected, reason.Unfinished, reason.BeingDeleted, reason.NotPacked, reason.NewKernel:
		return Missed
	}
	return Unread
}

// Worst is the weight of the node whose absence means most, and whether some of those that
// were left out are as they were asked for.
func (p *Plan) Worst() (worst Weight, fine bool) {
	for _, l := range p.Left {
		w := p.Weight(l)
		worst, fine = max(worst, w), fine || w == Fine
	}
	return worst, fine
}
