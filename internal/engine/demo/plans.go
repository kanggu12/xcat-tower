//go:build linux

package demo

import (
	"cmp"
	"context"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/kanggu12/xcat-tower/internal/core/boot"
	"github.com/kanggu12/xcat-tower/internal/core/fact"
	"github.com/kanggu12/xcat-tower/internal/core/image"
	"github.com/kanggu12/xcat-tower/internal/core/nodes"
	"github.com/kanggu12/xcat-tower/internal/core/reason"
	"github.com/kanggu12/xcat-tower/internal/core/rollout"
	"github.com/kanggu12/xcat-tower/internal/core/state"
	"github.com/kanggu12/xcat-tower/internal/core/task"
	"github.com/kanggu12/xcat-tower/internal/engine/build"
	"github.com/kanggu12/xcat-tower/internal/engine/diagnose"
	"github.com/kanggu12/xcat-tower/internal/engine/look"
	"github.com/kanggu12/xcat-tower/internal/engine/prune"
	"github.com/kanggu12/xcat-tower/internal/machine/logs"
	"github.com/kanggu12/xcat-tower/internal/machine/store"
)

// This file has what the commands say about the demo that make, compare and delete images and
// look for what is wrong with nodes. A real cluster is asked for it. Here it follows from the
// same nodes and images that everything else of the demo does.

// osimage reports whether the demo has an osimage that nodes can load.
func (r *Records) osimage(name string) error {
	for _, i := range r.c.images {
		if i.Name == name {
			if i.Provmethod != "netboot" {
				return reason.New(reason.NotDiskless, i.Provmethod)
			}
			return nil
		}
	}
	return reason.New(reason.Undefined, name)
}

// plan is a new image of a recipe.
func (r *Records) plan(made image.Record, need int64, steps ...string) *build.Plan {
	made.Name = image.Name(made.Recipe, "{date}-{n}", r.clock(), func(name string) bool {
		return r.images[name] != nil || slices.ContainsFunc(r.tasks, func(k recorded) bool { return slices.Contains(k.plan.Images, name) })
	})
	made.Folder = folder(made.Name)
	free, _ := r.c.Free("")
	return &build.Plan{Image: made, Need: need, Free: free, Steps: steps}
}

// Build is what a build of an osimage would be.
func (r *Records) Build(recipe string) (*build.Plan, error) {
	if err := r.osimage(recipe); err != nil {
		return nil, err
	}
	if k := r.images[recipe]; k != nil {
		return nil, reason.New(reason.IsBuild, k.Recipe)
	}
	return r.plan(image.Record{Recipe: recipe, Kind: task.Build}, 7<<30, build.Define, build.Generate, build.Pack, build.Check), nil
}

// Copy is what a copy of an osimage would be. Without a script somebody changes it by hand.
func (r *Records) Copy(from string, script bool) (*build.Plan, error) {
	if err := r.osimage(from); err != nil {
		return nil, err
	}
	recipe := from
	if k := r.images[from]; k != nil {
		recipe = k.Recipe
	}
	steps := []string{build.Define, build.CopyStep}
	if script {
		steps = append(steps, build.Edit, build.Initrd, build.Pack, build.Check)
	}
	return r.plan(image.Record{Recipe: recipe, From: from, Kind: task.Commit}, 8<<30, steps...), nil
}

// Before is the image that was made of the same osimage before another one.
func (r *Records) Before(_ context.Context, name string) (string, error) {
	k := r.images[name]
	if k == nil {
		return "", cmp.Or(r.osimage(name), error(reason.New(reason.NotOurs, name)))
	}
	last := ""
	for _, o := range r.images {
		if o.Recipe == k.Recipe && o.At.Before(k.At) && (last == "" || o.At.After(r.images[last].At)) {
			last = o.Name
		}
	}
	if last == "" {
		return "", reason.New(reason.NoneBefore, name)
	}
	return last, nil
}

// Describe is what is known about an image. That of an osimage itself is as the first build
// of it was.
func (r *Records) Describe(_ context.Context, name string) (*image.Record, error) {
	if k := r.images[name]; k != nil {
		return k, nil
	}
	if err := r.osimage(name); err != nil {
		return nil, err
	}
	of := map[string]string{compute: r.c.Old, gpu: r.c.GPUBefore}[name]
	return r.images[of], nil
}

// kernels, and packages of which each build has another version. The rest are the same in all.
var kernels = []string{"5.14.0-570.12.1.el9_6.x86_64", "5.14.0-570.17.1.el9_6.x86_64", "5.14.0-570.62.1.el9_6.x86_64"}

var moving = []struct {
	name, arch string
	versions   [3]string
}{
	{"glibc", "x86_64", [3]string{"2.34-168.el9_6.14", "2.34-168.el9_6.20", "2.34-168.el9_6.23"}},
	{"kernel-core", "x86_64", [3]string{"5.14.0-570.12.1.el9_6", "5.14.0-570.17.1.el9_6", "5.14.0-570.62.1.el9_6"}},
	{"kernel-modules", "x86_64", [3]string{"5.14.0-570.12.1.el9_6", "5.14.0-570.17.1.el9_6", "5.14.0-570.62.1.el9_6"}},
	{"kmod-lustre-client", "x86_64", [3]string{"2.15.6-1.el9", "2.15.7-1.el9", "2.16.1-1.el9"}},
	{"lustre-client", "x86_64", [3]string{"2.15.6-1.el9", "2.15.7-1.el9", "2.16.1-1.el9"}},
	{"openssh-server", "x86_64", [3]string{"8.7p1-45.el9", "8.7p1-45.el9", "8.7p1-46.el9_6"}},
	{"openssl-libs", "x86_64", [3]string{"3.2.2-6.el9_5.1", "3.2.2-6.el9_5.1", "3.2.2-6.el9_6.1"}},
	{"slurm", "x86_64", [3]string{"24.05.4-1.el9", "24.05.8-1.el9", "24.05.8-1.el9"}},
	{"slurm-slurmd", "x86_64", [3]string{"24.05.4-1.el9", "24.05.8-1.el9", "24.05.8-1.el9"}},
}

// contents fills in what is in an image. step says how new it is, from 0 on.
func contents(k *image.Record, packages, step int) {
	gpus := k.Recipe == gpu
	k.Kernel = kernels[step]
	for _, p := range moving {
		k.Packages = append(k.Packages, p.name+" "+p.versions[step]+" "+p.arch)
	}
	if gpus {
		driver := [3]string{"", "570.133.20-1.el9", "580.95.05-1.el9"}[step]
		k.Packages = append(k.Packages, "kmod-nvidia-open "+driver+" x86_64", "nvidia-driver "+driver+" x86_64")
	}
	if step == 2 && !gpus {
		k.Packages = append(k.Packages, "perftest 24.10.0-1.el9 x86_64")
	}
	for i := range packages - len(k.Packages) {
		k.Packages = append(k.Packages, fmt.Sprintf("package-%03d 1.0-1.el9 noarch", i))
	}
	profile := strings.TrimPrefix(k.Recipe, "rocky9.6-x86_64-netboot-")
	list := "/install/custom/netboot/rocky/" + profile + ".pkglist"
	k.Attrs = map[string]string{"kernelcmdline": "quiet", "osarch": "x86_64", "osvers": "rocky9.6", "profile": profile, "provmethod": "netboot", "pkglist": list, "rootimgdir": k.Folder}
	text := "bash\nchrony\nkernel\nlustre-client\nopenssh-server\nrsync\nslurm-slurmd\n"
	if step == 2 && !gpus {
		text += "perftest\n"
	}
	k.Lists = map[string]string{list: text}
}

// Prune is what would be deleted: of the images with these names, or of all that were made
// here when there are none. The last ones of each osimage stay, as many as keep says. without
// are nodes that need not say what they run: while others do not, nothing can be deleted.
func (r *Records) Prune(ctx context.Context, names []string, keep int, without map[string]bool) (*prune.Plan, error) {
	all, err := r.c.Nodes(ctx)
	if err != nil {
		return nil, err
	}
	at := make([]string, len(all))
	for i, n := range all {
		at[i] = n.Name
	}
	running, power := r.c.Running(ctx, at, nil), r.c.Power(ctx, all)
	var silent []string
	for _, name := range at {
		if !running[name].Known() && !fact.Is(power[name], false) && !without[name] {
			silent = append(silent, name)
		}
	}
	if len(silent) > 0 {
		return nil, reason.New(reason.NodesUnseen, strings.Join(silent, ","))
	}
	named := len(names) > 0
	if !named {
		for name := range r.images {
			names = append(names, name)
		}
	}
	names = slices.Clone(names)
	slices.SortFunc(names, nodes.Compare)
	p := &prune.Plan{}
	for _, name := range names {
		i := &prune.Item{Deletion: image.Deletion{Name: name, Folder: folder(name)}, Named: named}
		p.Images = append(p.Images, i)
		if i.Why = r.osimage(name); i.Why != nil {
			continue
		}
		i.Size, i.Made, i.Root, i.Files = 1_640_000_000, r.c.made(name), true, []string{"rootimg.cpio.gz", "kernel", "initrd-stateless.gz"}
		if k := r.images[name]; k != nil {
			i.Record, i.Size = k, k.Unpacked+k.Packed()
		}
		var given, runs []string
		for _, n := range all {
			if n.Assigned == name {
				given = append(given, n.Name)
			}
			if up, _ := running[n.Name].Get(); up.Image == name {
				runs = append(runs, n.Name)
			}
		}
		newer := 0
		for _, o := range r.images {
			if i.Record != nil && o.Recipe == i.Record.Recipe && o.At.After(i.Made) {
				newer++
			}
		}
		switch {
		case len(given) > 0:
			i.Why = reason.New(reason.GivenTo, strings.Join(nodes.Fold(given), ","))
		case len(runs) > 0:
			i.Why = reason.New(reason.RunsOn, strings.Join(nodes.Fold(runs), ","))
		case !named && newer < keep:
			i.Why = reason.New(reason.IsNewest, "")
		}
	}
	return p, nil
}

// panics is what the console of the node that does not answer has.
var panics = []string{
	"[93412.518830] mce: [Hardware Error]: CPU 41: Machine Check Exception: 5 Bank 7: be00000000800400",
	"[93412.518836] mce: [Hardware Error]: PROCESSOR 0:606a6 TIME 1766 SOCKET 1 APIC 92 microcode d0003f5",
	"[93412.518841] mce: [Hardware Error]: Machine check: Processor context corrupt",
	"[93412.518843] Kernel panic - not syncing: Fatal machine check",
	"[93412.519207] ---[ end Kernel panic - not syncing: Fatal machine check ]---",
}

// Diagnose is what is wrong with some nodes.
func (r *Records) Diagnose(ctx context.Context, noderange string) (*look.View, []diagnose.Finding, error) {
	v, err := look.Look(ctx, r.c, look.Options{Range: noderange, Power: true})
	if err != nil {
		return nil, nil, err
	}
	nodes, err := r.c.Nodes(ctx)
	if err != nil {
		return nil, nil, err
	}
	address := map[string]string{}
	for i, n := range nodes {
		address[n.Name] = fmt.Sprintf("10.0.%d.%d", 1+i/250, 1+i%250)
	}
	now, touched := r.clock(), r.touched()
	var all []diagnose.Finding
	for _, n := range v.Nodes {
		f := diagnose.Finding{Node: n, Since: now.AddDate(0, 0, -7), Touch: touched[n.Name]}
		up, runs := n.Running.Get()
		w := r.c.rolling[n.Name]
		at := r.c.now.Add(-26 * time.Hour) // When it was started last.
		switch {
		case w != nil && !now.Before(w.boots):
			at = w.boots
		case runs:
			at = up.Since.Add(-startTook)
		}
		if at.After(f.Since) && !up.Disk && n.State != state.Off {
			f.Start = start(cmp.Or(n.Runs, n.Assigned), address[n.Name], at, now)
		}
		add := func(why error) {
			if why != nil {
				f.Causes = append(f.Causes, why)
			}
		}
		switch {
		case n.State == state.Different || n.State == state.Misplaced:
			add(n.Why)
		case w != nil && w.fails && !now.Before(w.ends):
			add(reason.New(reason.NotReady, scratch))
		case n.State == state.NoAnswer:
			last := r.c.now.Add(-2 * time.Hour)
			f.Console = &logs.Console{Path: "/var/log/consoles/" + n.Name, At: last, Lines: panics}
			f.Heard = []boot.Heard{{Line: panics[3]}}
			add(reason.New(reason.ConsoleSays, panics[3]))
			add(reason.New(reason.WentSilent, f.Start.Heard().Local().Format("Jan 2 15:04")))
		}
		all = append(all, f)
	}
	return v, all, nil
}

// startTook is how long a node takes from the switch to the end of its postscripts.
const startTook = 84 * time.Second

// start is what the logs have about a start with an image that began at some time, up to now.
func start(image, address string, at, now time.Time) boot.Start {
	from := folder(image)
	var s boot.Start
	for _, e := range []struct {
		after time.Duration
		step  boot.Step
		what  string
	}{
		{0, boot.On, ""}, {31, boot.Asks, ""}, {31, boot.Address, address}, {35, boot.Loader, "xcat/xnba.kpxe"}, {38, boot.File, ""}, {40, boot.Kernel, from + "/kernel"},
		{41, boot.Initrd, from + "/initrd-stateless.gz"}, {52, boot.System, ""}, {54, boot.Root, from + "/rootimg.cpio.gz"}, {66, boot.Leaves, ""}, {69, boot.Services, ""}, {84, boot.Done, ""},
	} {
		if when := at.Add(e.after * time.Second); !when.After(now) {
			s.Events = append(s.Events, boot.Event{At: when, Step: e.step, What: e.what})
		}
	}
	if len(s.Events) > 3 {
		s.Tries = 1
	}
	return s
}

// touched is what a task did last to each node.
func (r *Records) touched() map[string]*store.Touch {
	all := map[string]*store.Touch{}
	for _, k := range r.tasks {
		if k.nodes == nil {
			continue
		}
		t := r.now(k)
		for name, at := range rollout.Fold(k.nodes, r.until(k)).Nodes {
			if at.State != rollout.Waiting {
				all[name] = &store.Touch{Task: t, State: at.State, Why: at.Why, At: at.Since}
			}
		}
	}
	return all
}
