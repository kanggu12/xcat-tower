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
		case n.State == state.Unknown, listed && !q.Jobs.Known():
			return exitUnknown
		case n.State.NeedsLook():
			exit = exitSome
		}
	}
	return exit
}
