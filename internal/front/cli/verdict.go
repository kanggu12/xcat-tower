package cli

import (
	"github.com/kanggu12/xcat-tower/internal/core/state"
	"github.com/kanggu12/xcat-tower/internal/engine/look"
)

// verdict is the exit status for what a view shows.
func verdict(v *look.View) int {
	exit := exitDone
	if v.QueueErr != nil {
		return exitUnknown
	}
	for _, n := range v.Nodes {
		q, listed := n.Queue.Get()
		switch {
		// Not knowing weighs more than knowing of a fault: whoever acts on the
		// others would act on a part of the truth.
		case n.State == state.Unknown, n.Blind, listed && !q.Jobs.Known(), v.Scheduler != "" && !n.Queue.Known():
			return exitUnknown
		case n.NeedsLook():
			exit = exitSome
		}
	}
	return exit
}

// images is the exit status where images are what is shown: one that could not be
// read counts, whether nodes have it or not.
func images(v *look.View, shown ...look.Image) int {
	for _, i := range shown {
		if i.Packs() && !i.Packed.ID.Known() {
			return exitUnknown
		}
	}
	return verdict(v)
}
