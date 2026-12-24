//go:build linux

// Package build makes images: every build is an osimage of its own, in a folder of its
// own, so that the ones before it stay as they are.
//
// xCAT's own programs do the work. Their exit status says too little: an installation
// that was cut off can end with 0, and so can the one after it that finds half of it
// done. So the files are looked at after each of them, and a folder that something went
// wrong in is never used again.
package build

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"time"

	"github.com/kanggu12/xcat-tower/internal/core/cluster"
	"github.com/kanggu12/xcat-tower/internal/core/image"
	"github.com/kanggu12/xcat-tower/internal/core/reason"
	"github.com/kanggu12/xcat-tower/internal/core/settings"
	"github.com/kanggu12/xcat-tower/internal/core/task"
	"github.com/kanggu12/xcat-tower/internal/engine/hook"
	"github.com/kanggu12/xcat-tower/internal/engine/work"
	"github.com/kanggu12/xcat-tower/internal/machine/disk"
	"github.com/kanggu12/xcat-tower/internal/machine/run"
	"github.com/kanggu12/xcat-tower/internal/machine/store"
	"github.com/kanggu12/xcat-tower/internal/machine/xcat"
)

// The steps, in their order. Before and After are left out where a site has none.
const (
	Define   = "define"     // The folder and the osimage.
	Before   = "before"     // The command of the site.
	Generate = "genimage"   //
	After    = "after"      // The command of the site.
	Pack     = "packimage"  //
	Check    = "check"      // Whether all of it is there, and what it is.
	Hooks    = "build.done" // Whether the site takes it.
)

// Machine is where images are made: xCAT, or what a test has in its place.
type Machine interface {
	Images(ctx context.Context) ([]cluster.Image, error)
	Site(ctx context.Context) (map[string]string, error)
	Definition(ctx context.Context, name string) (map[string]string, error)
	Define(ctx context.Context, name, from, folder string) error
	Generate(ctx context.Context, name, folder string, env map[string]string, out io.Writer) error
	Pack(ctx context.Context, name string, out io.Writer) error
	Packed(i cluster.Image) xcat.Packed
	Free(dir string) (int64, error)
}

// Maker makes one image.
type Maker struct {
	Machine  Machine
	Run      run.Runner // For the commands of the site.
	Env      []string   // Their environment.
	Store    *store.Store
	Settings *settings.Settings
	Host     string
	Out      io.Writer // Gets everything that the programs say.
	Now      func() time.Time

	around *store.Around // While what the site opens for it is needed.
}

// Plan is what a build will be. Nothing has been changed by making one.
type Plan struct {
	Image image.Record
	Need  int64 // The room that it will take, as the last build of the recipe did, or 0.
	Free  int64
	Steps []string
}

// machine is what xCAT calls the processor of this machine.
func machine() string {
	switch runtime.GOARCH {
	case "amd64":
		return "x86_64"
	case "arm64":
		return "aarch64"
	}
	return runtime.GOARCH
}

// Plan finds out whether a build of a recipe can begin, and what it will be called.
func (m *Maker) Plan(ctx context.Context, recipe string) (*Plan, error) {
	images, err := m.Machine.Images(ctx)
	if err != nil {
		return nil, err
	}
	site, err := m.Machine.Site(ctx)
	if err != nil {
		return nil, err
	}
	made, err := m.Store.Images()
	if err != nil {
		return nil, err
	}
	names := map[string]bool{}
	var from *cluster.Image
	for _, i := range images {
		names[i.Name] = true
		if i.Name == recipe {
			from = &i
		}
	}
	switch {
	case from == nil:
		return nil, reason.New(reason.Undefined, recipe)
	case made[recipe] != nil && made[recipe].Recipe != recipe: // Its definition is that of its recipe, with another folder.
		return nil, reason.New(reason.IsBuild, made[recipe].Recipe)
	case from.Provmethod != "netboot":
		return nil, reason.New(reason.NotDiskless, from.Provmethod)
	case from.Arch != machine():
		return nil, reason.New(reason.OtherArch, from.Arch)
	}
	// Beside the folder of the recipe: on the same disk, and where xCAT has images.
	beside := filepath.Dir(xcat.ImageDir(*from, site))
	name := image.Name(recipe, m.Settings.Build.Name, m.Now(), func(n string) bool {
		_, err := os.Lstat(filepath.Join(beside, n))
		return names[n] || made[n] != nil || !errors.Is(err, fs.ErrNotExist)
	})
	p := &Plan{Image: image.Record{Name: name, Recipe: recipe, Kind: task.Build, Folder: filepath.Join(beside, name)}}
	if !image.Plain(name) || !image.Plain(p.Image.Folder) || !filepath.IsAbs(p.Image.Folder) {
		return nil, reason.New(reason.NotPlain, p.Image.Folder)
	}
	if p.Need, err = m.need(ctx, *from, xcat.ImageDir(*from, site), made); err != nil {
		return nil, err
	}
	at := beside
	for { // The first folder on the way that is there tells which disk it will be on.
		if _, err := os.Stat(at); err == nil || at == "/" {
			break
		}
		at = filepath.Dir(at)
	}
	if p.Free, err = m.Machine.Free(at); err != nil {
		return nil, err
	}
	if p.Need > p.Free {
		return nil, reason.New(reason.NoRoom, fmt.Sprintf("%d/%d", p.Need, p.Free))
	}
	p.Steps = m.steps()
	return p, nil
}

// need is the room that a build will take: that of the last one of its recipe, or of
// the image that is in the folder of the recipe, and a tenth more.
func (m *Maker) need(ctx context.Context, from cluster.Image, folder string, made map[string]*image.Record) (int64, error) {
	var last *image.Record
	for _, r := range made {
		if r.Recipe == from.Name && r.Unpacked > 0 && (last == nil || r.At.After(last.At)) {
			last = r
		}
	}
	if last != nil {
		return (last.Unpacked + last.Packed()) / 10 * 11, nil
	}
	size, err := disk.Size(ctx, folder)
	if errors.Is(err, fs.ErrNotExist) {
		return 0, nil // It was never made, and nobody knows.
	}
	return size / 10 * 11, err
}

// steps are the names of what is done.
func (m *Maker) steps() []string {
	all := []string{Define, Generate, Pack, Check}
	if len(m.Settings.Build.Before) > 0 {
		all = []string{Define, Before, Generate, After, Pack, Check}
	}
	if len(hook.Set(m.Settings.Hook, hook.BuildDone, task.Build)) > 0 {
		all = append(all, Hooks)
	}
	return all
}

// Steps returns the work on the image that a record was reserved for.
func (m *Maker) Steps(r *image.Record) []work.Step {
	do := map[string]func(context.Context, func(string) error) error{
		Define:   func(ctx context.Context, _ func(string) error) error { return m.define(ctx, r) },
		Before:   func(ctx context.Context, _ func(string) error) error { return m.enter(ctx, r) },
		Generate: func(ctx context.Context, say func(string) error) error { return m.generate(ctx, r, say) },
		After:    func(context.Context, func(string) error) error { return m.around.Leave() },
		Pack:     func(ctx context.Context, _ func(string) error) error { return m.pack(ctx, r) },
		Check:    func(ctx context.Context, _ func(string) error) error { return m.check(ctx, r) },
		Hooks:    func(ctx context.Context, say func(string) error) error { return m.hooks(ctx, r, say) },
	}
	var all []work.Step
	for _, name := range m.steps() {
		all = append(all, work.Step{Name: name, Do: do[name]})
	}
	return all
}

// Recheck returns the work of asking the hooks of the site about a whole image again.
func (m *Maker) Recheck(r *image.Record) []work.Step {
	return []work.Step{{Name: Hooks, Do: func(ctx context.Context, say func(string) error) error { return m.hooks(ctx, r, say) }}}
}

// Close closes what the site has opened, when the work ended before its turn came.
func (m *Maker) Close() error { return m.around.Leave() }

func (m *Maker) define(ctx context.Context, r *image.Record) error {
	var err error
	if r.Dev, r.Ino, err = disk.Make(r.Folder); err != nil {
		return err
	}
	// Written down before xCAT knows the name, so that the folder can be told from one
	// that somebody else puts there.
	if err := m.Store.SaveImage(r); err != nil {
		return err
	}
	if err := m.Machine.Define(ctx, r.Name, r.Recipe, r.Folder); err != nil {
		return err
	}
	if r.Attrs, err = m.Machine.Definition(ctx, r.Name); err != nil {
		return err
	}
	r.Lists = disk.Lists(r.Attrs) // As they are now, not as they are when somebody asks.
	return m.Store.SaveImage(r)
}

func (m *Maker) enter(ctx context.Context, r *image.Record) error {
	// What closes it has to run also after somebody has aborted the task.
	call := func(ctx context.Context, args []string) error {
		if len(args) == 0 {
			return nil
		}
		env := slices.Clone(m.Env)
		for k, v := range m.Settings.Build.Env {
			env = append(env, k+"="+v)
		}
		put := make([]string, len(args))
		for i, a := range args {
			put[i] = strings.ReplaceAll(a, "{image}", r.Name)
		}
		_, err := m.Run.Run(ctx, run.Cmd{Args: put, Env: env, Timeout: 10 * time.Minute, Also: m.Out})
		return err
	}
	var err error
	m.around, err = m.Store.Enter(
		func() error { return call(ctx, m.Settings.Build.Before) },
		func() error { return call(context.WithoutCancel(ctx), m.Settings.Build.After) })
	return err
}

// The files that a node needs and that genimage makes.
var made = []string{"kernel", "initrd-stateless.gz"}

func (m *Maker) generate(ctx context.Context, r *image.Record, say func(string) error) error {
	if err := m.Machine.Generate(ctx, r.Name, r.Folder, m.Settings.Build.Env, m.Out); err != nil {
		return err
	}
	for _, name := range made {
		if info, err := os.Stat(filepath.Join(r.Folder, name)); err != nil || info.Size() == 0 {
			return reason.New(reason.Incomplete, name)
		}
	}
	var err error
	if r.Packages, err = disk.Packages(ctx, m.Run, filepath.Join(r.Folder, "rootimg")); err != nil {
		return err
	}
	if len(r.Packages) == 0 {
		return reason.New(reason.Incomplete, "rootimg")
	}
	if r.Kernel = disk.Kernel(r.Folder); r.Kernel != "" {
		return say(r.Kernel)
	}
	return nil
}

// patience is how long the programs of xCAT's daemon may take to go when the command
// that they work for has ended.
const patience = time.Minute

// ours makes sure that the osimage and its folder are still those that were made here.
// It is asked before anything is written or believed.
func (m *Maker) ours(ctx context.Context, r *image.Record) (attrs map[string]string, err error) {
	if attrs, err = m.Machine.Definition(ctx, r.Name); err != nil {
		return nil, err
	}
	if attrs["rootimgdir"] != r.Folder {
		return nil, reason.New(reason.Replaced, r.Name)
	}
	dev, ino, err := disk.Know(r.Folder)
	if err != nil {
		return nil, err
	}
	if dev != r.Dev || ino != r.Ino {
		return nil, reason.New(reason.Replaced, r.Name)
	}
	return attrs, nil
}

func (m *Maker) pack(ctx context.Context, r *image.Record) error {
	if _, err := m.ours(ctx, r); err != nil {
		return err
	}
	err := m.Machine.Pack(ctx, r.Name, m.Out)
	if err == nil {
		return nil
	}
	// They belong to the daemon, so they are waited for and not ended.
	for end := time.Now().Add(patience); ; time.Sleep(time.Second) {
		left := run.Using(r.Folder)
		if len(left) == 0 {
			return err
		}
		if time.Now().After(end) {
			return errors.Join(err, reason.New(reason.StillUsed, strings.Join(left, ", ")))
		}
	}
}

// check finds out whether the image is whole, and keeps what it is.
func (m *Maker) check(ctx context.Context, r *image.Record) error {
	attrs, err := m.ours(ctx, r)
	if err != nil {
		return err
	}
	p := m.Machine.Packed(cluster.Image{Name: r.Name, Provmethod: "netboot", RootImgDir: r.Folder})
	id, ok := p.ID.Get()
	switch {
	case p.ID.IsNone():
		return reason.New(reason.NotPacked, r.Name)
	case !ok:
		return p.ID.Why()
	case p.Name != r.Name:
		return reason.New(reason.OtherImage, p.Name)
	}
	r.Files = nil
	for _, path := range []string{filepath.Join(r.Folder, made[0]), filepath.Join(r.Folder, made[1]), p.File} {
		f, err := disk.Sum(ctx, path)
		if err != nil {
			return err
		}
		if f.Size == 0 {
			return reason.New(reason.Incomplete, f.Name)
		}
		r.Files = append(r.Files, f)
	}
	if r.Unpacked, err = disk.Size(ctx, filepath.Join(r.Folder, "rootimg")); err != nil {
		return err
	}
	r.ID, r.Attrs, r.Whole = id, attrs, m.Now().UTC()
	if len(hook.Set(m.Settings.Hook, hook.BuildDone, r.Kind)) == 0 {
		r.Checked = r.Whole
	}
	return m.Store.SaveImage(r)
}

func (m *Maker) hooks(ctx context.Context, r *image.Record, say func(string) error) error {
	err := hook.Run(ctx, m.Run, m.Env, hook.Set(m.Settings.Hook, hook.BuildDone, r.Kind),
		hook.Call{On: hook.BuildDone, Host: m.Host, Task: r.Task, Kind: r.Kind, By: r.By, Image: r.Name}, m.Out, say)
	if ctx.Err() != nil {
		return ctx.Err() // Nobody has judged it.
	}
	var no *reason.Reason
	switch {
	case errors.As(err, &no) && no.Code == reason.Refusal:
		r.Checked, r.Rejected = time.Time{}, no.About
	case err != nil:
		return err
	default:
		r.Checked, r.Rejected = m.Now().UTC(), ""
	}
	return errors.Join(err, m.Store.SaveImage(r))
}
