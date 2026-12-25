package slurm

import (
	"context"
	"errors"
	"slices"
	"strings"

	"github.com/kanggu12/xcat-tower/internal/core/queue"
	"github.com/kanggu12/xcat-tower/internal/machine/run"
)

// batch is how many nodes one scontrol is given.
const batch = 256

// Out takes nodes out: they get no new jobs, and keep those that they have. reason is what
// Slurm shows as the reason. It returns why it did not work, for those nodes.
func (s *Slurm) Out(ctx context.Context, nodes []string, reason string) map[string]error {
	return s.update(ctx, nodes, "State=DRAIN", "Reason="+reason)
}

// Back gives nodes back. Slurm refuses that for one that is not out.
func (s *Slurm) Back(ctx context.Context, nodes []string) map[string]error {
	return s.update(ctx, nodes, "State=RESUME")
}

// Restore has nodes that are drained as they were before, for the reason of then: drained by
// a task, or down by Slurm itself, which takes some of those back when it hears from them.
func (s *Slurm) Restore(ctx context.Context, nodes []string, reason string) map[string]error {
	state := "State=UNDRAIN" // It leaves a node down that is.
	if queue.Ours(reason) {
		state = "State=DRAIN"
	}
	return s.update(ctx, nodes, state, "Reason="+reason)
}

// update changes nodes.
func (s *Slurm) update(ctx context.Context, nodes []string, what ...string) map[string]error {
	failed := map[string]error{}
	for part := range slices.Chunk(nodes, batch) {
		err := s.change(ctx, part, what)
		if err == nil {
			continue
		}
		if len(part) == 1 || !refused(err) {
			for _, n := range part {
				failed[n] = err
			}
			continue
		}
		// Slurm changes what it can and complains about the last one that it cannot, and
		// not by name. Once more, one by one, says which they are.
		for _, n := range part {
			if err := s.change(ctx, []string{n}, what); err != nil {
				failed[n] = err
			}
		}
	}
	return failed
}

func (s *Slurm) change(ctx context.Context, nodes, what []string) error {
	_, err := s.call(ctx, append([]string{"scontrol", "--local", "update", "NodeName=" + strings.Join(nodes, ",")}, what...)...)
	return err
}

// refused reports whether it was Slurm's daemon that said no, and not that it was not
// reached.
func refused(err error) bool {
	var f *run.Failed
	return errors.As(err, &f) && strings.Contains(f.Stderr, "slurm_update error")
}
