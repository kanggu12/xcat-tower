package doctor_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/kanggu12/xcat-tower/internal/core/cluster"
	"github.com/kanggu12/xcat-tower/internal/core/fact"
	"github.com/kanggu12/xcat-tower/internal/core/reason"
	"github.com/kanggu12/xcat-tower/internal/core/state"
	"github.com/kanggu12/xcat-tower/internal/engine/demo"
	"github.com/kanggu12/xcat-tower/internal/engine/doctor"
	"github.com/kanggu12/xcat-tower/internal/machine/xcat"
)

// odd is the demo without its faults, and with some of its answers changed.
type odd struct {
	kept error
	*demo.Cluster
	off, silent bool  // Every node is.
	asking      error // Why none of them could be asked.
	device      bool  // There is a switch, which nobody asks.
	behind      bool  // They have service nodes.
	gone        error // Why the second one of these says nothing.
	boot        fact.Of[string]
	packed      *xcat.Packed
	loads       error
	free        int64
	profiles    error
	missing     []string
	version     error
}

func (o odd) Nodes(ctx context.Context) ([]cluster.Node, error) {
	all, err := o.Cluster.Nodes(ctx)
	var some []cluster.Node
	for _, n := range all {
		if n.Name == "c001" || n.Name == "c002" {
			some = append(some, n)
		}
	}
	if o.behind {
		some[0].ServiceNode, some[1].ServiceNode = "s001", "s002"
		some = append(some, cluster.Node{Name: "s001", Mgt: "ipmi", Arch: "x86_64"}, cluster.Node{Name: "s002", Mgt: "ipmi", Arch: "x86_64"})
	}
	if o.device {
		some = append(some, cluster.Node{Name: "sw1", NodeType: "switch"})
	}
	return some, err
}

func (o odd) Running(ctx context.Context, names []string, heard func(map[string]fact.Of[state.Running])) map[string]fact.Of[state.Running] {
	all := o.Cluster.Running(ctx, names, heard)
	why := o.asking
	if o.off || o.silent {
		why = reason.New(reason.CutShort, "")
	}
	for n := range all {
		if why != nil {
			all[n] = fact.Unknown[state.Running](why)
		}
	}
	return all
}

func (o odd) Power(_ context.Context, nodes []cluster.Node) map[string]fact.Of[bool] {
	all := map[string]fact.Of[bool]{}
	for _, n := range nodes {
		all[n.Name] = fact.Some(!o.off)
	}
	return all
}

func (o odd) BootFile(tftp string, n cluster.Node) xcat.Boot {
	b := o.Cluster.BootFile(tftp, n)
	if o.boot != (fact.Of[string]{}) {
		b.Image = o.boot
	}
	return b
}

func (o odd) Served(ctx context.Context, e xcat.Errand) xcat.Served {
	if e.Server == "s002" && o.gone != nil {
		return xcat.Served{Why: o.gone}
	}
	return o.Cluster.Served(ctx, e)
}

func (o odd) Packed(i cluster.Image) xcat.Packed {
	if o.packed != nil {
		return *o.packed
	}
	return o.Cluster.Packed(i)
}

func (o odd) Loads(string, cluster.Image, time.Time) error { return o.loads }
func (o odd) Free(string) (int64, error)                   { return o.free, nil }
func (o odd) Profiles(context.Context) error               { return o.profiles }
func (o odd) Missing() []string                            { return o.missing }
func (o odd) Kept(context.Context) (string, error)         { return "/records", o.kept }
func (o odd) Version(ctx context.Context) (string, error)  { return "2.20.1", o.version }

func TestEachCheck(t *testing.T) {
	refused := errors.New("permission denied")
	const plenty = 100 << 30
	for _, c := range []struct {
		what string
		src  odd
		name string
		want string // "yes", "no", or "?" for what could not be found out.
		say  string // What it found, or why it could not.
	}{
		{"all is well", odd{free: plenty}, "", "yes", ""},
		{"with a switch among the nodes", odd{free: plenty, device: true}, "", "yes", ""},
		{"no room", odd{free: 1 << 30}, doctor.Space, "no", "/install 1073741824"},
		{"the records are there", odd{free: plenty}, doctor.Records, "yes", "/records"},
		{"the records cannot be used", odd{free: plenty, kept: errors.New("open to other users")}, doctor.Records, "no", "open to other users"},
		{"a command is missing", odd{free: plenty, missing: []string{"xdsh"}}, doctor.Commands, "no", "xdsh"},
		{"no daemon", odd{free: plenty, version: refused}, doctor.XCAT, "?", "permission denied"},
		{"a profile that is wrong", odd{free: plenty, profiles: reason.New(reason.CutShort, "")}, doctor.Profiles, "no", "cut-short"},
		{"xCAT did not say which nodes it has", odd{free: plenty, profiles: refused}, doctor.Profiles, "?", "permission denied"},
		{"all service nodes answer", odd{free: plenty, behind: true}, doctor.Servers, "yes", "2"},
		{"one does not", odd{free: plenty, behind: true, gone: errors.New("timed out")}, doctor.Servers, "no", "s002"},
		{"nobody answers", odd{free: plenty, silent: true}, doctor.Nodes, "no", "0/2/2"},
		{"every node is off", odd{free: plenty, off: true, device: true}, doctor.Nodes, "?", "0/0/2"},
		{"the nodes were not asked", odd{free: plenty, asking: reason.New(reason.AskFailed, "no key")}, doctor.Nodes, "?", "ask-failed: no key"},
		{"nothing is packed", odd{free: plenty, packed: &xcat.Packed{ID: fact.None[string]()}}, doctor.Images, "no", "rocky9.6-x86_64-netboot-compute.20261218-1"},
		{"an image cannot be read", odd{free: plenty, packed: &xcat.Packed{ID: fact.Unknown[string](refused)}}, doctor.Images, "?", "permission denied"},
		{"a boot file starts another image", odd{free: plenty, boot: fact.Some("other")}, doctor.Boot, "no", "c001, c002"},
		{"the same, and every node is off", odd{free: plenty, off: true, boot: fact.Some("other")}, doctor.Boot, "no", "c001, c002"},
		{"the same, and none answers", odd{free: plenty, silent: true, boot: fact.Some("other")}, doctor.Boot, "no", "c001, c002"},
		{"a boot file cannot be read", odd{free: plenty, boot: fact.Unknown[string](refused)}, doctor.Boot, "?", "permission denied"},
		{"a kernel is an old one", odd{free: plenty, loads: reason.New(reason.OldKernel, "i")}, doctor.Boot, "no", "c001, c002"},
		{"a kernel cannot be read", odd{free: plenty, loads: refused}, doctor.Boot, "?", "permission denied"},
	} {
		c.src.Cluster = demo.New(time.Now(), 40)
		found := false
		for _, check := range doctor.Run(t.Context(), c.src) {
			got := "?"
			if ok, known := check.OK.Get(); known && ok {
				got = "yes"
			} else if known {
				got = "no"
			}
			if check.Name != c.name {
				// Only what the case is about is not well.
				if c.name == "" && got != "yes" {
					t.Errorf("%s: %s is %s, %q, %v", c.what, check.Name, got, check.About, check.Err)
				}
				continue
			}
			found = true
			say := check.About
			if check.Err != nil {
				say = check.Err.Error()
			}
			if got != c.want || say != c.say {
				t.Errorf("%s: %s, %q", c.what, got, say)
			}
		}
		if !found && c.name != "" {
			t.Errorf("%s: %s was not checked", c.what, c.name)
		}
	}
}
