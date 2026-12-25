package slurm

import (
	"context"
	"maps"
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/kanggu12/xcat-tower/internal/machine/run"
)

// daemon answers for Slurm's own, which does not know some nodes.
type daemon struct {
	unknown []string
	gone    bool
	calls   []string
	kept    int
}

func (d *daemon) Run(_ context.Context, c run.Cmd) (run.Result, error) {
	line := strings.Join(c.Args, " ")
	d.calls = append(d.calls, line)
	if c.Keep != nil {
		d.kept++
	}
	if d.gone {
		return run.Result{}, &run.Failed{Name: "scontrol", Exit: 1, Stderr: "slurm_load_ctl_conf error: Unable to contact slurm controller (connect failure)\n"}
	}
	for _, n := range d.unknown {
		if strings.Contains(line, n) {
			return run.Result{}, &run.Failed{Name: "scontrol", Exit: 1, Stderr: "slurm_update error: Invalid node name specified\n"}
		}
	}
	return run.Result{}, nil
}

func TestOutAndBack(t *testing.T) {
	d := &daemon{}
	s := &Slurm{Run: d, Keep: os.Stderr}
	if got := s.Out(t.Context(), []string{"cn1", "cn2"}, "xcat-tower t47: new image"); len(got) != 0 {
		t.Errorf("got %v", got)
	}
	if got := s.Back(t.Context(), []string{"cn1"}); len(got) != 0 {
		t.Errorf("got %v", got)
	}
	for _, was := range []string{"xcat-tower t40: deploy", "Not responding"} {
		if got := s.Restore(t.Context(), []string{"cn2"}, was); len(got) != 0 {
			t.Errorf("got %v", got)
		}
	}
	want := []string{
		"scontrol --local update NodeName=cn1,cn2 State=DRAIN Reason=xcat-tower t47: new image",
		"scontrol --local update NodeName=cn1 State=RESUME",
		"scontrol --local update NodeName=cn2 State=DRAIN Reason=xcat-tower t40: deploy",
		"scontrol --local update NodeName=cn2 State=UNDRAIN Reason=Not responding",
	}
	for i := range d.calls { // It can be anywhere on the machine of the test.
		d.calls[i] = d.calls[i][strings.Index(d.calls[i], "scontrol"):]
	}
	if !slices.Equal(d.calls, want) || d.kept != 4 {
		t.Errorf("called %q, %d with the lock", d.calls, d.kept)
	}
}

// Slurm does not say which of the nodes it does not have, and has changed the others.
func TestWhichOneWasRefused(t *testing.T) {
	d := &daemon{unknown: []string{"cn2"}}
	got := (&Slurm{Run: d}).Out(t.Context(), []string{"cn1", "cn2", "cn3"}, "x")
	if names := slices.Collect(maps.Keys(got)); !slices.Equal(names, []string{"cn2"}) || !strings.Contains(got["cn2"].Error(), "Invalid node name") {
		t.Errorf("got %v", got)
	}
}

// With no daemon there is nothing to be learned from asking for each one.
func TestNoDaemon(t *testing.T) {
	d := &daemon{gone: true}
	if got := (&Slurm{Run: d}).Back(t.Context(), []string{"cn1", "cn2", "cn3"}); len(got) != 3 || len(d.calls) != 1 {
		t.Errorf("got %v after %d calls", got, len(d.calls))
	}
	// Elsewhere there may be one.
	d = &daemon{gone: true}
	if got := (&Slurm{Run: d, Hosts: []string{"a", "b"}}).Back(t.Context(), []string{"cn1"}); len(got) != 1 || len(d.calls) != 2 {
		t.Errorf("got %v after %d calls", got, len(d.calls))
	}
	// But one that says no is the one for all of them.
	d = &daemon{unknown: []string{"cn1"}}
	if got := (&Slurm{Run: d, Hosts: []string{"a", "b"}}).Back(t.Context(), []string{"cn1"}); len(got) != 1 || len(d.calls) != 1 {
		t.Errorf("got %v after %d calls", got, len(d.calls))
	}
}
