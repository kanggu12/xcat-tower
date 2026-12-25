//go:build linux

// Package prune deletes images that nobody needs.
//
// xCAT's own rmimage deletes the files, and this package decides whether it is called.
// All that it decides from is read twice, and compared with what somebody was shown
// before they said yes.
package prune

import (
	"cmp"
	"context"
	"errors"
	"io"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/kanggu12/xcat-tower/internal/core/cluster"
	"github.com/kanggu12/xcat-tower/internal/core/fact"
	"github.com/kanggu12/xcat-tower/internal/core/image"
	"github.com/kanggu12/xcat-tower/internal/core/nodes"
	"github.com/kanggu12/xcat-tower/internal/core/reason"
	"github.com/kanggu12/xcat-tower/internal/core/settings"
	"github.com/kanggu12/xcat-tower/internal/core/spare"
	"github.com/kanggu12/xcat-tower/internal/core/state"
	"github.com/kanggu12/xcat-tower/internal/core/task"
	"github.com/kanggu12/xcat-tower/internal/machine/disk"
	"github.com/kanggu12/xcat-tower/internal/machine/store"
	"github.com/kanggu12/xcat-tower/internal/machine/xcat"
)

// Machine is xCAT.
type Machine interface {
	Rmimage(ctx context.Context) error
	Site(ctx context.Context) (map[string]string, error)
	Images(ctx context.Context) ([]cluster.Image, error)
	Others(ctx context.Context, site map[string]string) ([]spare.Other, error)
	Definition(ctx context.Context, name string) (map[string]string, error)
	Given(ctx context.Context) ([]spare.Given, error)
	Nodes(ctx context.Context) ([]cluster.Node, error)
	BootFiles(tftp string, nodes map[string]bool) ([]spare.Boot, error)
	BootsOf(ctx context.Context, server string, tftp []string, nodes map[string]bool) ([]spare.Boot, error)
	Unload(ctx context.Context, server, name, folder string, tftp []string) (left []string, err error)
	Running(ctx context.Context, names []string, heard func(map[string]fact.Of[state.Running])) map[string]fact.Of[state.Running]
	Power(ctx context.Context, nodes []cluster.Node) map[string]fact.Of[bool]
	Here(ctx context.Context, host string) bool
	Packed(i cluster.Image) xcat.Packed
	Remove(ctx context.Context, name string, out io.Writer) (refused bool, err error)
	Undefine(ctx context.Context, name string, out io.Writer) error
}

// Pruner deletes images.
type Pruner struct {
	Machine  Machine
	Store    *store.Store
	Settings *settings.Settings
	Host     string // The name of this machine.
	Task     string // The task that this process works at, or "".
	Out      io.Writer
	Now      func() time.Time
	// Users returns who uses folders of this machine.
	Users func(ctx context.Context, folders ...string) ([]string, error)
	// Stay are folders that have more in them than an image, beside those of xCAT's.
	Stay []string
}

// Order is what somebody wants to have deleted, as they were shown it.
type Order struct {
	Images  []*Item         `json:"images"`
	Without map[string]bool `json:"without,omitempty"` // Nodes that somebody vouches for.
	Stale   bool            `json:"stale,omitempty"`   // Boot files of nodes that are gone do not count.
	NoWay   bool            `json:"no_way,omitempty"`  // Nor does what nodes could go back to.
}

func (o Order) ignore() spare.Ignore { return spare.Ignore{Stale: o.Stale, Ways: o.NoWay} }

// Item is an image that is deleted, or the reason why it is not.
type Item struct {
	image.Deletion
	Named bool      `json:"named,omitempty"` // Somebody has said its name.
	Rest  bool      `json:"rest,omitempty"`  // A part of it is gone already.
	Root  bool      `json:"root,omitempty"`  // Its rootimg is there.
	Size  int64     `json:"size,omitempty"`
	Made  time.Time `json:"made,omitzero"`

	Temps  []string `json:"temps,omitempty"`  // What newer versions of rmimage delete there, too.
	Copies string   `json:"copies,omitempty"` // The folder that nodes load from, when it is there.
	Only   bool     `json:"only,omitempty"`   // It is gone here, and is left on service nodes.

	Record *image.Record `json:"-"` // What is kept about it, when it was made here.
	Why    error         `json:"-"` // Why it stays, or nil.
}

// Plan is what can be deleted, and what stays.
type Plan struct {
	Images  []*Item
	Servers []string // The service nodes that can have copies, which go, too.
}

// Plan finds out what can be deleted: of the images with these names, or of all that
// this program has made when there are none. An error means that nothing can be.
func (p *Pruner) Plan(ctx context.Context, names []string, o Order) (*Plan, error) {
	w, err := p.read(ctx)
	if err != nil {
		return nil, err
	}
	if err := w.ask(ctx); err != nil {
		return nil, err
	}
	if err := w.uses.Unknown(o.Without); err != nil {
		return nil, err
	}
	chosen := map[string]bool{}
	for _, n := range names {
		chosen[n] = true
	}
	of := names
	if len(names) == 0 {
		for name := range w.made {
			if w.here(name) {
				of = append(of, name)
			}
		}
		for name, d := range w.deletions {
			if d.Half() && !w.here(name) {
				of = append(of, name)
			}
		}
		slices.SortFunc(of, nodes.Compare)
	}
	for name, d := range w.deletions {
		if w.far(d) && (len(names) == 0 || chosen[name]) && !slices.Contains(of, name) {
			of = append(of, name)
		}
	}
	all := &Plan{Servers: w.copies()}
	for _, name := range of {
		i, err := w.judge(name, chosen, o.ignore())
		if err != nil {
			return nil, err
		}
		if len(names) == 0 && !i.Rest && !i.Only && !w.here(name) {
			continue // Somebody has made it again, and it is theirs.
		}
		if i.Why == nil && i.Size == 0 && i.Root { // Nobody has kept how much room it takes.
			if i.Size, err = disk.Size(ctx, i.Folder); err != nil {
				return nil, err
			}
		}
		all.Images = append(all.Images, i)
	}
	return all, w.busy(ctx, all.Images...)
}

// world is everything that decides whether an image can go, as it was read at one time.
type world struct {
	*Pruner
	site      map[string]string
	images    map[string]cluster.Image
	others    []spare.Other
	nodes     []cluster.Node
	made      map[string]*image.Record
	deletions map[string]*image.Deletion
	uses      spare.Uses
	places    *disk.Places
	servers   []string // The service nodes.
	tftp      []string // The folders that nodes load from.
}

// copies are the service nodes that have files of their own that nodes load.
func (w *world) copies() []string {
	if xcat.SharedInstall(w.site) && xcat.SharedTFTP(w.site) {
		return nil
	}
	return w.servers
}

// far reports whether an image that is gone here is still on service nodes. One that was
// made again by its name has its copies, and nobody knows which they are.
func (w *world) far(d *image.Deletion) bool {
	_, defined := w.images[d.Name]
	return !d.Gone.IsZero() && !defined && slices.ContainsFunc(d.Far, func(s string) bool { return slices.Contains(w.copies(), s) }) &&
		!slices.ContainsFunc(w.others, func(o spare.Other) bool { return filepath.Clean(o.Folder) == filepath.Clean(d.Folder) })
}

// read reads all but what the nodes say.
func (p *Pruner) read(ctx context.Context) (*world, error) {
	w := &world{Pruner: p, images: map[string]cluster.Image{}}
	// Each time: somebody can have brought xCAT up to date since.
	err := p.Machine.Rmimage(ctx)
	if err != nil {
		return nil, err
	}
	if w.site, err = p.Machine.Site(ctx); err != nil {
		return nil, err
	}
	w.places = &disk.Places{Install: xcat.InstallDir(w.site)}
	if w.nodes, err = p.Machine.Nodes(ctx); err != nil {
		return nil, err
	}
	if w.uses.Given, err = p.Machine.Given(ctx); err != nil {
		return nil, err
	}
	here := map[string]bool{}
	mine := func(s string) bool {
		if _, ok := here[s]; !ok {
			here[s] = p.Machine.Here(ctx, s)
		}
		return here[s]
	}
	known, tftp := map[string]bool{}, map[string]bool{xcat.TFTPDir(w.site): true}
	for _, n := range w.nodes {
		known[n.Name] = true
		if n.TFTPDir != "" {
			tftp[n.TFTPDir] = true
		}
	}
	for _, n := range w.nodes {
		servers := xcat.Servers(n, w.site, mine)
		// Mostly this is an address of its service node. Where it is another machine that xCAT
		// has, that one has boot files, too.
		if s := n.TFTPServer; known[s] && !mine(s) {
			servers = append(servers, s)
		}
		for _, s := range servers {
			if !slices.Contains(w.servers, s) {
				w.servers = append(w.servers, s)
			}
		}
	}
	slices.SortFunc(w.servers, nodes.Compare)
	w.tftp = slices.Sorted(maps.Keys(tftp))
	for _, dir := range w.tftp {
		boots, err := p.Machine.BootFiles(dir, known)
		if err != nil {
			return nil, err
		}
		w.uses.Boots = append(w.uses.Boots, boots...)
	}
	if !xcat.SharedTFTP(w.site) {
		boots, err := w.served(ctx, known)
		if err != nil {
			return nil, err
		}
		w.uses.Boots = append(w.uses.Boots, boots...)
	}
	tasks, err := p.Store.Tasks()
	if err != nil {
		return nil, err
	}
	for _, t := range tasks {
		// These are not gone on with once their process has ended. What it has left running
		// shows by itself.
		over := !t.Running && (t.Kind == task.Build || t.Kind == task.Commit || t.Kind == task.Prune)
		if t.Alive() && !over && t.ID != p.Task {
			images := append(slices.Clone(t.Images), t.From)
			nodes, err := p.Store.Nodes(t.ID)
			if err != nil {
				return nil, err
			}
			if nodes != nil {
				for i := range nodes.Nodes { // It may still give a node back what it had.
					images = append(images, nodes.Nodes[i].To, nodes.Nodes[i].Had, nodes.Nodes[i].Ran)
				}
			}
			slices.Sort(images)
			w.uses.Tasks = append(w.uses.Tasks, spare.Task{ID: t.ID, Images: slices.Compact(images)})
		}
	}
	past, err := p.Store.Past()
	if err != nil {
		return nil, err
	}
	for _, n := range w.nodes {
		if b := past[n.Name]; b.Task != "" {
			// It gets one of them, by what the task has done to it.
			for _, image := range slices.Compact([]string{cmp.Or(b.Ran, b.Had), cmp.Or(b.Had, b.Ran)}) {
				w.uses.Ways = append(w.uses.Ways, spare.Way{Node: n.Name, Task: b.Task, Image: image})
			}
		}
	}
	if w.made, err = p.Store.Images(); err != nil {
		return nil, err
	}
	if w.deletions, err = p.Store.Deletions(); err != nil {
		return nil, err
	}
	// What a definition says is read last, since rmimage goes by that.
	if w.others, err = p.Machine.Others(ctx, w.site); err != nil {
		return nil, err
	}
	images, err := p.Machine.Images(ctx)
	if err != nil {
		return nil, err
	}
	for _, i := range images {
		w.images[i.Name] = i
	}
	return w, nil
}

// served reads the boot files that service nodes have for themselves. One that says nothing
// may start nodes with any image.
func (w *world) served(ctx context.Context, known map[string]bool) ([]spare.Boot, error) {
	boots, errs := make([][]spare.Boot, len(w.servers)), make([]error, len(w.servers))
	each(w.servers, func(i int, s string) { boots[i], errs[i] = w.Machine.BootsOf(ctx, s, w.tftp, known) })
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	for i, err := range errs {
		if err != nil {
			return nil, reason.New(reason.ServersUnseen, w.servers[i]+": "+say(err))
		}
	}
	return slices.Concat(boots...), nil
}

// say is an error as it goes into the text of another one.
func say(err error) string {
	var r *reason.Reason
	if errors.As(err, &r) && r.About != "" {
		return r.About
	}
	return err.Error()
}

// each does something with each service node, a few at the same time.
func each(servers []string, do func(i int, s string)) {
	var wg sync.WaitGroup
	slots := make(chan struct{}, 16)
	for i, s := range servers {
		wg.Go(func() {
			slots <- struct{}{}
			defer func() { <-slots }()
			do(i, s)
		})
	}
	wg.Wait()
}

// ask asks the nodes what they run.
func (w *world) ask(ctx context.Context) error {
	var names []string
	var nodes []cluster.Node
	for _, n := range w.nodes {
		if !n.Device() { // A switch starts no image.
			names, nodes = append(names, n.Name), append(nodes, n)
		}
	}
	running := w.Machine.Running(ctx, names, nil)
	var silent []cluster.Node
	for _, n := range nodes {
		if !running[n.Name].Known() {
			silent = append(silent, n)
		}
	}
	power := w.Machine.Power(ctx, silent)
	if ctx.Err() != nil { // All of them would look silent.
		return ctx.Err()
	}
	here := map[string]bool{"": true, w.site["master"]: true}
	for _, n := range nodes {
		r, _ := running[n.Name].Get()
		on := r.Root.Server
		if _, ok := here[on]; !ok {
			here[on] = w.Machine.Here(ctx, on)
		}
		w.uses.Nodes = append(w.uses.Nodes, spare.Node{Name: n.Name, Running: running[n.Name], Power: power[n.Name], Away: !here[on]})
	}
	return nil
}

// busy finds out who works in the folders of images that could go.
func (w *world) busy(ctx context.Context, all ...*Item) error {
	of := map[*Item][]string{}
	var folders []string
	for _, i := range all {
		if i.Why == nil {
			of[i] = []string{i.Folder, xcat.Copies(w.site, i.Name)}
			folders = append(folders, of[i]...)
		}
	}
	if len(folders) == 0 {
		return nil
	}
	// To look through all processes takes long, and mostly there is nobody.
	users, err := w.Users(ctx, folders...)
	if err != nil || len(users) == 0 {
		return err
	}
	for i, own := range of {
		if len(of) > 1 {
			if users, err = w.Users(ctx, own...); err != nil {
				return err
			}
		}
		if len(users) > 0 {
			i.Why = reason.New(reason.StillUsed, strings.Join(users, ", "))
		}
	}
	return nil
}

// here reports whether an image was made here, and is still defined.
func (w *world) here(name string) bool {
	r, ok := w.images[name], w.made[name]
	return ok != nil && r.Name != "" && (ok.Kind == task.Build || ok.Kind == task.Commit)
}

// judge finds out whether an image can go, but for who works in its folder. An error
// means that something is not known.
func (w *world) judge(name string, chosen map[string]bool, not spare.Ignore) (*Item, error) {
	d := w.deletions[name]
	i, defined := w.images[name]
	if d != nil && w.far(d) {
		return &Item{Deletion: *d, Named: chosen[name], Only: true}, nil
	}
	it := &Item{Deletion: image.Deletion{Name: name, Folder: i.RootImgDir}, Named: chosen[name]}
	if r := w.made[name]; r != nil {
		it.Record, it.Made = r, r.At
		if r.Unpacked > 0 {
			it.Size = r.Unpacked + r.Packed()
		}
	}
	stays := func(code, about string) (*Item, error) { it.Why = reason.New(code, about); return it, nil }
	if !defined && !d.Half() {
		return stays(reason.Undefined, name)
	}
	if !defined { // It was the last thing to go but for the folder.
		it.Folder, i.Name, i.RootImgDir = d.Folder, name, d.Folder
	} else if why := removable(i); why != nil {
		it.Why = why
		return it, nil
	}
	copies := xcat.Copies(w.site, name)

	files, err := disk.Look(it.Folder, xcat.Stage(w.Host))
	var why *reason.Reason
	switch {
	case errors.Is(err, fs.ErrNotExist):
		// Its folder is gone. If the one around it is, too, a disk may just not be there.
		if _, err := os.ReadDir(filepath.Dir(it.Folder)); err != nil {
			it.Why = err
			return it, nil
		}
		files = &disk.Files{}
	case errors.As(err, &why):
		it.Why = why
		return it, nil
	case err != nil:
		return nil, err
	default:
		above, err := w.above(files.Real)
		if err != nil {
			return nil, err
		}
		if above {
			return stays(reason.WideFolder, files.Real)
		}
	}
	it.Ident, it.Files, it.In, it.Root = files.Ident, files.Loads, files.In, files.Root
	it.Rootimg, it.Changed, it.Temps = files.Rootimg, files.Changed, files.Temps
	if there, err := disk.There(copies); err != nil {
		return nil, err
	} else if there {
		it.Copies = copies
	}
	packed := w.Machine.Packed(i)
	it.ID, _ = packed.ID.Get()
	if it.Made.IsZero() {
		it.Made = packed.At
	}
	now := spare.Found{Folder: it.Folder, Ident: files.Ident, ID: it.ID, Packed: !packed.ID.IsNone(), Files: files.Loads,
		Defined: defined, Rootimg: files.Rootimg, In: files.In, Changed: files.Changed}
	left := files.Loads
	if it.Rest = spare.Rest(d, now); it.Rest {
		it.ID = d.ID
		// Some versions leave files behind that are of no use without the others.
		if left, err = disk.Left(it.Folder, files.Loads); err != nil {
			return nil, err
		}
	}
	if !defined && (files.Root || len(left) > 0 || !it.Rest) {
		return stays(reason.Orphan, it.Folder) // rmimage would make another folder from its name.
	}
	if !files.Root {
		// rmimage would take away every mount of this machine. What is left has to be nothing
		// that nodes load, and then only the definition goes.
		if it.Copies != "" {
			left = append(slices.Clone(left), copies)
		}
		if len(left) > 0 {
			return stays(reason.NoRootimg, left[0])
		}
	}

	use, err := w.uses.Of(spare.Image{Image: i, Folder: it.Folder, ID: it.ID}, not, w.places.In)
	if err != nil {
		return nil, err
	}
	if use == nil {
		use, err = spare.Shares(spare.Image{Image: i, Folder: it.Folder}, w.others, w.places.In)
	}
	if err != nil {
		return nil, err
	}
	if use != nil {
		it.Why = use
		return it, nil
	}
	if !it.Named && !it.Rest {
		// Where a deletion has not come to its end, somebody has done something since.
		if r := w.made[name]; r != nil && r.Whole.IsZero() && now.Packed && r.Same(now.Ident) && (now.ID == "" || now.ID != r.Lacking) {
			return stays(reason.PackedLate, "") // By the daemon, or by a person who wants it.
		}
		if d.Half() || !spare.Ours(w.made[name], now) {
			return stays(reason.Touched, "")
		}
		if spare.Goes(w.made[name]) {
			return stays(reason.Continues, "")
		}
		if spare.Newest(w.made, w.Settings.Prune.Keep, w.there, chosen)[name] {
			return stays(reason.IsNewest, "")
		}
	}
	return it, nil
}

// removable tells whether rmimage does what it should with an osimage.
func removable(i cluster.Image) error {
	switch {
	case i.Provmethod != "netboot" && i.Provmethod != "statelite":
		return reason.New(reason.NotLoaded, i.Provmethod)
	case i.Arch == "" || i.Arch == "s390x": // It deletes the whole folder then, with whatever is in it.
		return reason.New(reason.OtherArch, i.Arch)
	case i.RootImgDir == "": // It would make one from other things.
		return reason.New(reason.NoFolder, i.Name)
	case !image.Simple(i.Name):
		return reason.New(reason.NotPlain, i.Name)
	case !image.Plain(i.RootImgDir) || !filepath.IsAbs(i.RootImgDir) || slices.Contains(strings.Split(i.RootImgDir, "/"), ".."):
		return reason.New(reason.NotPlain, i.RootImgDir)
	}
	return nil
}

// above reports whether a folder has more in it than an image.
func (w *world) above(real string) (bool, error) {
	install := xcat.InstallDir(w.site)
	stay := append([]string{"/", install, filepath.Join(install, "netboot"), xcat.TFTPDir(w.site), cmp.Or(w.site["xcatconfdir"], "/etc/xcat"), "/opt/xcat"}, w.Stay...)
	for _, i := range w.images {
		if i.OS != "" {
			stay = append(stay, filepath.Join(install, "netboot", i.OS), filepath.Join(install, "netboot", i.OS, i.Arch))
		}
	}
	var all []string
	for _, dir := range stay {
		at, err := filepath.EvalSymlinks(dir)
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			return false, err
		}
		all = append(all, at)
	}
	return spare.Above(real, all), nil
}

// there reports whether an image is still what its record says, so that it can be what
// somebody falls back on.
func (w *world) there(r *image.Record) bool {
	i, ok := w.images[r.Name]
	if !ok || i.RootImgDir != r.Folder || w.deletions[r.Name].Half() {
		return false
	}
	return fact.Is(w.Machine.Packed(i).ID, r.ID)
}
