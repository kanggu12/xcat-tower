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
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"time"

	"github.com/kanggu12/xcat-tower/internal/core/cluster"
	"github.com/kanggu12/xcat-tower/internal/core/fact"
	"github.com/kanggu12/xcat-tower/internal/core/image"
	"github.com/kanggu12/xcat-tower/internal/core/reason"
	"github.com/kanggu12/xcat-tower/internal/core/settings"
	"github.com/kanggu12/xcat-tower/internal/core/task"
	"github.com/kanggu12/xcat-tower/internal/engine/hook"
	"github.com/kanggu12/xcat-tower/internal/engine/work"
	"github.com/kanggu12/xcat-tower/internal/machine/disk"
	"github.com/kanggu12/xcat-tower/internal/machine/inside"
	"github.com/kanggu12/xcat-tower/internal/machine/run"
	"github.com/kanggu12/xcat-tower/internal/machine/store"
	"github.com/kanggu12/xcat-tower/internal/machine/xcat"
)

// The steps. A build has Generate, and a copy has CopyStep, Edit and Initrd in its place.
// Before and After are left out where a site has none.
const (
	Define   = "define"     // The folder and the osimage.
	CopyStep = "copy"       // What is in the image that it is a copy of.
	Edit     = "edit"       // What somebody wants to have changed in it.
	Initrd   = "initrd"     // Where the changes call for another one.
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
	Initrd(ctx context.Context, name, folder, kernel string, env map[string]string, out io.Writer) error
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

	opened *store.Around // While what the site opens for it is needed.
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
	a, err := m.around(ctx, recipe)
	if err != nil {
		return nil, err
	}
	// The definition of a build is that of its recipe, with another folder.
	if r := a.made[recipe]; r != nil && r.Recipe != recipe {
		return nil, reason.New(reason.IsBuild, r.Recipe)
	}
	need, err := m.need(ctx, a.from, xcat.ImageDir(a.from, a.site), a.made)
	if err != nil {
		return nil, err
	}
	p, err := m.plan(a, image.Record{Recipe: recipe, Kind: task.Build}, need)
	if err != nil {
		return nil, err
	}
	p.Steps = m.brackets(Generate)
	p.Steps = append([]string{Define}, append(p.Steps, m.finish(task.Build)...)...)
	return p, nil
}

// all is what a plan is made from.
type all struct {
	from  cluster.Image // What the new image will come from.
	names map[string]bool
	named map[string]bool // The folders that xCAT would take from those names.
	site  map[string]string
	made  map[string]*image.Record
}

// around reads what is there, and makes sure that an image can be made from another one.
func (m *Maker) around(ctx context.Context, from string) (*all, error) {
	a := &all{names: map[string]bool{}, named: map[string]bool{}}
	images, err := m.Machine.Images(ctx)
	if err != nil {
		return nil, err
	}
	if a.site, err = m.Machine.Site(ctx); err != nil {
		return nil, err
	}
	if a.made, err = m.Store.Images(); err != nil {
		return nil, err
	}
	for _, i := range images {
		a.names[i.Name], a.named[xcat.NamedDir(i.Name, a.site)] = true, true
		if i.Name == from {
			a.from = i
		}
	}
	switch {
	case a.from.Name == "":
		return nil, reason.New(reason.Undefined, from)
	case a.from.Provmethod != "netboot":
		return nil, reason.New(reason.NotDiskless, a.from.Provmethod)
	case a.from.Arch != machine():
		return nil, reason.New(reason.OtherArch, a.from.Arch)
	case xcat.ImageDir(a.from, a.site) == "":
		return nil, reason.New(reason.NoFolder, from)
	}
	return a, m.stays(a.from, a.site)
}

// Stays makes sure of the same for an image that somebody has named.
func (m *Maker) Stays(ctx context.Context, name string) error {
	goes, err := m.Store.Deleting(name)
	if err != nil || !goes {
		return err
	}
	i, site, err := m.find(ctx, name)
	if err != nil { // It is only half gone when its definition is still to go.
		return errors.Join(reason.New(reason.BeingDeleted, name), err)
	}
	return m.stays(*i, site)
}

// stays makes sure that nobody deletes an image, and that no part of it is gone.
func (m *Maker) stays(i cluster.Image, site map[string]string) error {
	goes, err := m.Store.Deleting(i.Name)
	if err != nil || !goes {
		return err
	}
	d, err := m.Store.Deletion(i.Name)
	if err != nil {
		return err
	}
	i.RootImgDir = xcat.ImageDir(i, site)
	rootimg, err := disk.Rootimg(i.RootImgDir)
	if err != nil {
		return errors.Join(reason.New(reason.BeingDeleted, i.Name), err)
	}
	now := m.Machine.Packed(i)
	if id, _ := now.ID.Get(); d.Again(id, now.At, rootimg) {
		return nil // Somebody has made it again since, by xCAT's own means.
	}
	if !d.Undefined.IsZero() { // All of its files were gone before that, and it is defined again.
		if busy, err := m.Store.Pruning(); err != nil || !busy {
			return err
		}
	}
	return reason.New(reason.BeingDeleted, i.Name)
}

// plan finds a name and a folder for a new image, and the room.
func (m *Maker) plan(a *all, r image.Record, need int64) (*Plan, error) {
	// Beside the folder of what it comes from: on the same disk, and where xCAT has images.
	beside := filepath.Dir(xcat.ImageDir(a.from, a.site))
	var bad error
	r.Name = image.Name(r.Recipe, m.Settings.Build.Name, m.Now(), func(n string) bool {
		there := func(path string) bool {
			_, err := os.Lstat(path)
			if err != nil && !errors.Is(err, fs.ErrNotExist) {
				bad = err // It would be so for every other number, too.
				return false
			}
			return err == nil
		}
		own, other := filepath.Join(beside, n), xcat.NamedDir(n, a.site)
		// Without its definition xCAT takes the folder of an image from its name. It must
		// not come to that of another one, nor another one to this.
		return a.names[n] || a.made[n] != nil || there(own) || other != "" && there(other) || a.named[own]
	})
	if bad != nil {
		return nil, bad
	}
	r.Folder = filepath.Join(beside, r.Name)
	p := &Plan{Image: r, Need: need}
	if !image.Simple(r.Name) {
		return nil, reason.New(reason.NotPlain, r.Name)
	}
	if !image.Plain(r.Folder) || !filepath.IsAbs(r.Folder) {
		return nil, reason.New(reason.NotPlain, r.Folder)
	}
	at := beside
	for { // The first folder on the way that is there tells which disk it will be on.
		if _, err := os.Stat(at); err == nil || at == "/" {
			break
		}
		at = filepath.Dir(at)
	}
	var err error
	if p.Free, err = m.Machine.Free(at); err != nil {
		return nil, err
	}
	if p.Need > p.Free {
		return nil, reason.New(reason.NoRoom, fmt.Sprintf("%d/%d", p.Need, p.Free))
	}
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

// brackets puts the commands of the site around a step that may need what they open.
func (m *Maker) brackets(step string) []string {
	if len(m.Settings.Build.Before) == 0 {
		return []string{step}
	}
	return []string{Before, step, After}
}

// finish is what every image goes through at the end.
func (m *Maker) finish(kind string) []string {
	all := []string{Pack, Check}
	if len(hook.Set(m.Settings.Hook, hook.BuildDone, kind)) > 0 {
		all = append(all, Hooks)
	}
	return all
}

// Order is what the process of a task has to do, beside what the record of its image says.
type Order struct {
	Steps   []string      `json:"steps"`
	Copy    []inside.Copy `json:"copy,omitempty"`    // Files that are put into the image.
	Install []string      `json:"install,omitempty"` // Packages, after that.
	Initrd  bool          `json:"initrd,omitempty"`  // Make it anew, whether anything calls for it or not.
	Script  string        `json:"-"`                 // The file with what is run in the image last, or "".
}

// Steps returns the work on an image.
func (m *Maker) Steps(r *image.Record, o Order) []work.Step {
	do := map[string]func(context.Context, func(string) error) error{
		Define:   func(ctx context.Context, _ func(string) error) error { return m.define(ctx, r) },
		CopyStep: func(ctx context.Context, _ func(string) error) error { return m.copy(ctx, r) },
		Before:   func(ctx context.Context, _ func(string) error) error { return m.Open(ctx, r.Name) },
		Edit:     func(ctx context.Context, _ func(string) error) error { return m.edit(ctx, r, o) },
		Generate: func(ctx context.Context, say func(string) error) error { return m.generate(ctx, r, say) },
		After:    func(context.Context, func(string) error) error { return m.Close() },
		Initrd:   func(ctx context.Context, say func(string) error) error { return m.initrd(ctx, r, o.Initrd, say) },
		Pack:     func(ctx context.Context, _ func(string) error) error { return m.pack(ctx, r) },
		Check:    func(ctx context.Context, _ func(string) error) error { return m.check(ctx, r) },
		Hooks:    func(ctx context.Context, say func(string) error) error { return m.hooks(ctx, r, say) },
	}
	var all []work.Step
	for _, name := range o.Steps {
		all = append(all, work.Step{Name: name, Do: do[name]})
	}
	return all
}

// Close closes what the site has opened. It can be called again.
func (m *Maker) Close() error { return m.opened.Leave() }

func (m *Maker) define(ctx context.Context, r *image.Record) error {
	var err error
	if r.Ident, err = disk.Make(r.Folder); err != nil {
		return err
	}
	// Written down before xCAT knows the name, so that the folder can be told from one
	// that somebody else puts there.
	if err := m.Store.SaveImage(r); err != nil {
		return err
	}
	if err := m.Machine.Define(ctx, r.Name, cmp.Or(r.From, r.Recipe), r.Folder); err != nil {
		return err
	}
	if r.Attrs, err = m.Machine.Definition(ctx, r.Name); err != nil {
		return err
	}
	r.Lists = disk.Lists(r.Attrs) // As they are now, not as they are when somebody asks.
	if r.From != "" {
		// What is in a copy came from the lists of that time.
		if from, err := m.Store.Image(r.From); err == nil && from.Lists != nil {
			r.Lists = from.Lists
		}
	}
	return m.Store.SaveImage(r)
}

// variables are the environment that the settings give to what makes an image.
func (m *Maker) variables() []string {
	var all []string
	for _, k := range slices.Sorted(maps.Keys(m.Settings.Build.Env)) {
		all = append(all, k+"="+m.Settings.Build.Env[k])
	}
	return all
}

// Open opens what the site has set for it, such as a way to the packages.
func (m *Maker) Open(ctx context.Context, name string) error {
	if len(m.Settings.Build.Before) == 0 {
		return nil
	}
	// What closes it has to run also after somebody has aborted the task.
	call := func(ctx context.Context, args []string) error {
		if len(args) == 0 {
			return nil
		}
		env := append(slices.Clone(m.Env), m.variables()...)
		put := make([]string, len(args))
		for i, a := range args {
			put[i] = strings.ReplaceAll(a, "{image}", name)
		}
		_, err := m.Run.Run(ctx, run.Cmd{Args: put, Env: env, Timeout: 10 * time.Minute, Also: m.Out})
		return err
	}
	var err error
	m.opened, err = m.Store.Enter(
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
	return m.look(ctx, r, say)
}

// look finds out what is in an image that is to be packed.
func (m *Maker) look(ctx context.Context, r *image.Record, say func(string) error) error {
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
	now, err := disk.Know(r.Folder)
	if err != nil {
		return nil, err
	}
	if !now.Same(r.Ident) {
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
	if err := m.all(ctx, r, attrs, p); err != nil {
		var no *reason.Reason
		if errors.As(err, &no) && no.Code == reason.HalfPacked { // It is no good to anybody as it is.
			r.Lacking = id
			err = errors.Join(err, m.Store.SaveImage(r))
		}
		return err
	}
	if len(r.Packages) == 0 { // The process that knew them was stopped.
		if err := m.look(ctx, r, func(string) error { return nil }); err != nil {
			return err
		}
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
	r.ID, r.Attrs, r.Whole, r.Lacking = id, attrs, m.Now().UTC(), ""
	if len(hook.Set(m.Settings.Hook, hook.BuildDone, r.Kind)) == 0 {
		r.Checked = r.Whole
	}
	return m.Store.SaveImage(r)
}

// all makes sure that packimage has packed all of an image. Some versions end with 0 when the
// disk with their list of files is full, and nodes would start with a part of the system.
func (m *Maker) all(ctx context.Context, r *image.Record, attrs map[string]string, p xcat.Packed) error {
	if filepath.Base(p.File) != disk.Listed {
		return nil
	}
	in, err := disk.Packed(ctx, p.File)
	if err != nil {
		return err
	}
	// Somebody can have changed the list for the next image since this one was packed. What it
	// left out when this one was begun is not missing either.
	list := map[string]string{"exlist": attrs["exlist"]}
	now := image.Exlist(slices.Collect(maps.Values(disk.Lists(list)))...)
	then := image.Exlist(slices.Collect(maps.Values(disk.Then(list, r.Lists)))...)
	out := func(path string) bool { return now.Out(path) || then.Out(path) }
	n, one, err := disk.Lacks(ctx, filepath.Join(r.Folder, "rootimg"), in, out, p.At)
	if err != nil || n == 0 {
		return err
	}
	return reason.New(reason.HalfPacked, fmt.Sprintf("%d, such as /%s", n, one))
}

func (m *Maker) hooks(ctx context.Context, r *image.Record, say func(string) error) error {
	// They judge what is there, and that can be another image by now, or none. Of one that was
	// brought here with import only the name of its folder and its number are known.
	if r.Ino != 0 {
		if _, err := m.ours(ctx, r); err != nil {
			return err
		}
	} else if attrs, err := m.Machine.Definition(ctx, r.Name); err != nil {
		return err
	} else if at := attrs["rootimgdir"]; at != "" && at != r.Folder {
		return reason.New(reason.Replaced, r.Name)
	}
	if now := m.Machine.Packed(cluster.Image{Name: r.Name, Provmethod: "netboot", RootImgDir: r.Folder}); !fact.Is(now.ID, r.ID) {
		return cmp.Or(now.ID.Why(), error(reason.New(reason.Replaced, r.Name)))
	}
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
