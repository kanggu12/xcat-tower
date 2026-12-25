//go:build linux

package build

import (
	"cmp"
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/kanggu12/xcat-tower/internal/core/cluster"
	"github.com/kanggu12/xcat-tower/internal/core/image"
	"github.com/kanggu12/xcat-tower/internal/core/reason"
	"github.com/kanggu12/xcat-tower/internal/core/task"
	"github.com/kanggu12/xcat-tower/internal/machine/disk"
	"github.com/kanggu12/xcat-tower/internal/machine/inside"
	"github.com/kanggu12/xcat-tower/internal/machine/run"
	"github.com/kanggu12/xcat-tower/internal/machine/xcat"
)

// PlanCopy finds out whether a changed copy of an image can be made, and what it will be
// called: as the next build of the recipe that the image came from.
func (m *Maker) PlanCopy(ctx context.Context, from string, script bool) (*Plan, error) {
	a, err := m.around(ctx, from)
	if err != nil {
		return nil, err
	}
	folder := xcat.ImageDir(a.from, a.site)
	if err := m.whole(a.from, folder); err != nil {
		return nil, err
	}
	size, err := disk.Size(ctx, folder)
	if err != nil {
		return nil, err
	}
	recipe := from
	if r := a.made[from]; r != nil {
		recipe = r.Recipe
	}
	p, err := m.plan(a, image.Record{Recipe: recipe, From: from, Kind: task.Commit}, size/10*11)
	if err != nil {
		return nil, err
	}
	p.Steps = []string{Define, CopyStep}
	if script {
		p.Steps = append(p.Steps, m.Change(true)...)
	}
	return p, nil
}

// Change is what is left to do once an image has been copied: with what is to be run in
// it, or without it when somebody has changed it by hand.
func (m *Maker) Change(script bool) []string {
	var all []string
	if script {
		all = m.brackets(Edit)
	}
	return append(append(all, Initrd), m.finish(task.Commit)...)
}

// Again are the steps of looking at an image once more, and of asking the hooks of the site
// about it. One whose build was stopped in packimage can be whole by now: xCAT's daemon goes
// on with that.
func (m *Maker) Again(_ context.Context, r *image.Record) ([]string, error) {
	if !r.Whole.IsZero() {
		return []string{Hooks}, nil
	}
	if left := run.Using(r.Folder); len(left) > 0 {
		return nil, reason.New(reason.StillUsed, strings.Join(left, ", "))
	}
	now := m.Machine.Packed(cluster.Image{Name: r.Name, Provmethod: "netboot", RootImgDir: r.Folder})
	if now.ID.IsNone() || now.File == "" {
		return nil, reason.New(reason.NotPacked, r.Name)
	}
	return m.finish(r.Kind)[1:], nil
}

// whole makes sure that an image is finished, and that nobody is making it anew.
func (m *Maker) whole(i cluster.Image, folder string) error {
	i.RootImgDir = folder
	p := m.Machine.Packed(i)
	if p.ID.IsNone() {
		return reason.New(reason.NotPacked, i.Name)
	}
	if !p.ID.Known() {
		return p.ID.Why()
	}
	makers := []string{"genimage", "packimage", "dnf", "yum", "rpm", "zypper", "apt-get", "dpkg", "dracut", "cpio", "rsync"}
	left := slices.DeleteFunc(run.Using(folder), func(name string) bool {
		name, _, _ = strings.Cut(name, " ")
		return !slices.Contains(makers, name)
	})
	if len(left) > 0 {
		return reason.New(reason.StillUsed, strings.Join(left, ", "))
	}
	return nil
}

// The files beside the root of an image that belong to its kernel.
var beside = []string{"kernel", "initrd-stateless.gz", "initrd-stateless.gz.rootimgcheck", "initrd-statelite.gz"}

func (m *Maker) copy(ctx context.Context, r *image.Record) error {
	if _, err := m.ours(ctx, r); err != nil {
		return err
	}
	from, site, err := m.find(ctx, r.From)
	if err != nil {
		return err
	}
	// It was asked before, but this task was not written down then.
	if err := m.stays(*from, site); err != nil {
		return err
	}
	folder := xcat.ImageDir(*from, site)
	if err := m.whole(*from, folder); err != nil {
		return err
	}
	from.RootImgDir = folder
	before := m.Machine.Packed(*from)
	// -a keeps owners, links and capabilities. -x leaves out what somebody has mounted
	// there. Where the disk can share the blocks of two files, it is done in a moment.
	args := []string{"cp", "-ax", "--reflink=auto", "--sparse=auto", "--", filepath.Join(folder, "rootimg")}
	for _, name := range beside {
		if _, err := os.Lstat(filepath.Join(folder, name)); err == nil {
			args = append(args, filepath.Join(folder, name))
		} else if !errors.Is(err, fs.ErrNotExist) {
			return err
		}
	}
	if _, err := m.Run.Run(ctx, run.Cmd{Args: append(args, r.Folder), Env: m.Env, Timeout: long, Also: m.Out}); err != nil {
		return err
	}
	// Somebody can have made it anew meanwhile, and the copy would be half of each.
	if err := m.whole(*from, folder); err != nil {
		return err
	}
	if after := m.Machine.Packed(*from); after.ID != before.ID || !after.At.Equal(before.At) {
		return reason.New(reason.Replaced, r.From)
	}
	r.Copied = m.Now().UTC()
	return m.Store.SaveImage(r)
}

// long is how long something may take that depends on the size of an image and on what
// somebody runs. Whoever waits can abort it.
const long = 24 * time.Hour

// Room is the image as a place to run programs in.
func (m *Maker) Room(ctx context.Context, r *image.Record) (*inside.Room, error) {
	attrs, err := m.ours(ctx, r)
	if err != nil {
		return nil, err
	}
	room := &inside.Room{Root: filepath.Join(r.Folder, "rootimg"), Host: inside.Host(cmp.Or(attrs["profile"], "image"))}
	root, err := disk.Know(room.Root)
	if err != nil {
		return nil, err
	}
	room.Dev, room.Ino = root.Dev, root.Ino
	places := append(strings.Split(attrs["pkgdir"], ","), strings.Split(attrs["otherpkgdir"], ",")...)
	room.Repos = disk.Repos(ctx, places)
	return room, nil
}

// Environ is the environment of what runs in an image. env is this program's own.
func (m *Maker) Environ(env []string) []string { return inside.Environ(env, m.variables()) }

func (m *Maker) edit(ctx context.Context, r *image.Record, o Order) error {
	room, err := m.Room(ctx, r)
	if err != nil {
		return err
	}
	room.Copy, room.Install, room.Script = o.Copy, o.Install, o.Script
	// Before anything runs: what is done half way is in the image, too.
	for _, c := range o.Copy {
		r.Script += "# copied " + c.From + " to " + c.To + "\n"
	}
	if len(o.Install) > 0 {
		r.Script += "# installed " + strings.Join(o.Install, " ") + "\n"
	}
	if o.Script != "" {
		text, err := os.ReadFile(o.Script)
		if err != nil {
			return err
		}
		r.Script += string(text)
	}
	if err := m.Store.SaveImage(r); err != nil {
		return err
	}
	args, err := room.Args()
	if err != nil {
		return err
	}
	_, err = m.Run.Run(ctx, run.Cmd{Args: args, Env: m.Environ(nil), Timeout: long, Also: m.Out, Mounts: true, Own: true})
	var f *run.Failed
	if errors.As(err, &f) && ctx.Err() == nil {
		f.Name = "it"
		return reason.New(reason.ScriptFailed, f.Error())
	}
	return err
}

// initrd makes the kernel file and the initrd fit to what is in the image now.
func (m *Maker) initrd(ctx context.Context, r *image.Record, force bool, say func(string) error) error {
	if _, err := m.ours(ctx, r); err != nil {
		return err
	}
	root := filepath.Join(r.Folder, "rootimg")
	now, err := disk.Installed(ctx, root)
	if err != nil {
		return err
	}
	var before image.Installed // When it cannot be read any more, everything is new.
	if from, site, err := m.find(ctx, r.From); err == nil {
		before, _ = disk.Installed(ctx, filepath.Join(xcat.ImageDir(*from, site), "rootimg"))
	}
	kernel, anew := image.Boots(disk.Kernel(r.Folder), before, now)
	if kernel == "" {
		return reason.New(reason.Incomplete, "kernel")
	}
	if anew || force {
		if err := m.Machine.Initrd(ctx, r.Name, r.Folder, kernel, m.Settings.Build.Env, m.Out); err != nil {
			return err
		}
	}
	return m.look(ctx, r, say)
}
