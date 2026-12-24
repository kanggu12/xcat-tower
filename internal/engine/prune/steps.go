//go:build linux

package prune

import (
	"context"
	"errors"
	"path/filepath"
	"slices"
	"strings"

	"github.com/kanggu12/xcat-tower/internal/core/image"
	"github.com/kanggu12/xcat-tower/internal/core/reason"
	"github.com/kanggu12/xcat-tower/internal/engine/work"
	"github.com/kanggu12/xcat-tower/internal/machine/disk"
	"github.com/kanggu12/xcat-tower/internal/machine/store"
	"github.com/kanggu12/xcat-tower/internal/machine/xcat"
)

// Steps are the images of an order, one after the other.
func (p *Pruner) Steps(o Order) []work.Step {
	var all []work.Step
	for _, i := range o.Images {
		all = append(all, work.Step{Name: i.Name, Do: func(ctx context.Context, say func(string) error) error {
			err := p.delete(ctx, o, i, say)
			var stays *kept
			if errors.As(err, &stays) { // It is as it was, so the next one can still go.
				return work.Pass(stays.why)
			}
			return err
		}})
	}
	return all
}

// kept is why an image stays that nothing was done to.
type kept struct{ why error }

func (k *kept) Error() string { return k.why.Error() }

// delete deletes one image.
func (p *Pruner) delete(ctx context.Context, o Order, shown *Item, say func(string) error) error {
	name := shown.Name
	lock, err := p.Store.Alone(name)
	if errors.Is(err, store.ErrHeld) { // Somebody changes it by hand just now.
		return &kept{reason.New(reason.Busy, name)}
	}
	if err != nil {
		return err
	}
	defer lock.Release()
	chosen := map[string]bool{}
	for _, i := range o.Images {
		if i.Named {
			chosen[i.Name] = true
		}
	}

	// The nodes are asked once for each image. One that comes to run it since then can
	// only do so by a boot file, and those are read before the nodes and again after.
	w, err := p.read(ctx)
	if err != nil {
		return err
	}
	if err := w.ask(ctx); err != nil {
		return err
	}
	if err := w.uses.Unknown(o.Without); err != nil {
		return err
	}
	now, err := w.still(ctx, shown, chosen, o.Stale)
	if err != nil {
		return err
	}

	d := now.Deletion
	d.Task, d.By, d.At = p.Task, shown.By, p.Now().UTC()
	if now.Rest {
		d = *w.deletions[name] // What it was before anything of it was gone.
		d.Task = p.Task
	}
	// Nothing new begins with the image once this is there. What has begun before that is
	// seen by reading everything again.
	if err := p.Store.SaveDeletion(&d); err != nil {
		return err
	}
	// untouched takes it back, for an image that nothing was done to.
	untouched := func(why error) error {
		if !d.Began.IsZero() {
			return why
		}
		if err := p.Store.DropDeletion(name); err != nil {
			return err
		}
		return why
	}
	again, err := p.read(ctx)
	if err != nil {
		return untouched(err)
	}
	again.uses.Nodes = w.uses.Nodes
	last, err := again.still(ctx, shown, chosen, o.Stale)
	if err != nil {
		return untouched(err)
	}
	if ctx.Err() != nil {
		return untouched(ctx.Err())
	}

	// From here on it goes to its end, whoever wants to stop it: an rmimage that is cut
	// off ends with 0 and leaves half an image.
	ctx = context.WithoutCancel(ctx)
	if last.Root {
		if err := say("rmimage"); err != nil {
			return untouched(err)
		}
		if err := p.files(ctx, again, last, &d); err != nil {
			return err
		}
	} else if err := p.began(&d); err != nil {
		return err
	}
	if _, defined := again.images[name]; defined {
		if err := say("rmdef"); err != nil {
			return err
		}
		if err := p.undefine(ctx, name); err != nil {
			return err
		}
	}
	var left []string
	if last.Ino != 0 { // Otherwise there was no folder.
		if left, err = disk.Drop(last.Folder, last.Ident); err != nil {
			return err
		}
	}
	d.Gone = p.Now().UTC()
	if err := p.Store.SaveDeletion(&d); err != nil {
		return err
	}
	stays := "" // Or what is still in the folder.
	if len(left) > 0 {
		stays = last.Folder + ": " + strings.Join(left, ", ")
	}
	if err := say(stays); err != nil { // In the place of the last command.
		return err
	}
	return p.late(ctx, name)
}

// still judges an image again. It returns a kept when it cannot go any more, or is not
// what somebody was shown.
func (w *world) still(ctx context.Context, shown *Item, chosen map[string]bool, stale bool) (*Item, error) {
	now, err := w.judge(shown.Name, chosen, stale)
	if err == nil {
		err = w.busy(ctx, now)
	}
	switch {
	case err != nil:
		return nil, err
	case now.Why != nil:
		return nil, &kept{now.Why}
	case !same(now, shown):
		return nil, &kept{reason.New(reason.Replaced, shown.Name)}
	}
	return now, nil
}

// began writes down that files of an image can be missing from now on.
func (p *Pruner) began(d *image.Deletion) error {
	if d.Began.IsZero() {
		d.Began = p.Now().UTC()
	}
	return p.Store.SaveDeletion(d)
}

// files has xCAT delete the files of an image, and finds out whether they are gone.
func (p *Pruner) files(ctx context.Context, w *world, i *Item, d *image.Deletion) error {
	fresh := d.Began.IsZero()
	if err := p.began(d); err != nil {
		return err
	}
	// untouched is for an image that was whole, and still is.
	untouched := func(why error) error {
		if !fresh {
			return why
		}
		if err := p.Store.DropDeletion(i.Name); err != nil {
			return err
		}
		return &kept{why}
	}
	// The last look, at what rmimage goes by.
	if err := p.is(ctx, i); err != nil {
		return untouched(err)
	}
	refused, ended := p.Machine.Remove(ctx, i.Name, p.Out)
	left, err := disk.Left(i.Folder, i.Files)
	if err != nil {
		return err
	}
	copies := xcat.Copies(w.site, i.Name)
	there, err := disk.There(copies)
	if err != nil {
		return err
	}
	if there {
		left = append(left, copies)
	}
	if len(left) == 0 { // Whatever it said.
		return nil
	}
	if refused {
		now, err := disk.Look(i.Folder, xcat.Stage(p.Host))
		if err == nil && now.Root && now.Ident.Same(i.Ident) && now.In == i.In && slices.Equal(now.Loads, i.Files) {
			return untouched(ended)
		}
	}
	return failed(reason.HalfGone, strings.Join(left, ", "), ended)
}

// failed is what is wrong after a program has ended, with what it said about it.
func failed(code, about string, ended error) error {
	if ended != nil {
		about += " (" + ended.Error() + ")"
	}
	return reason.New(code, about)
}

// is makes sure that rmimage will take the folder that was looked at.
func (p *Pruner) is(ctx context.Context, i *Item) error {
	attrs, err := p.Machine.Definition(ctx, i.Name)
	if err != nil {
		return err
	}
	if attrs["rootimgdir"] != i.Folder || attrs["osarch"] == "s390x" || attrs["osarch"] == "" {
		return reason.New(reason.Replaced, i.Name)
	}
	id, err := disk.Know(i.Folder)
	if err != nil {
		return err
	}
	if !id.Same(i.Ident) {
		return reason.New(reason.Replaced, i.Name)
	}
	// Without it every mount of this machine would go.
	_, err = disk.Know(filepath.Join(i.Folder, "rootimg"))
	return err
}

// undefine deletes the definition of an image, and makes sure that it is gone.
func (p *Pruner) undefine(ctx context.Context, name string) error {
	ended := p.Machine.Undefine(ctx, name, p.Out)
	images, err := p.Machine.Images(ctx)
	if err != nil {
		return err
	}
	for _, i := range images {
		if i.Name == name {
			return failed(reason.NotGone, name, ended)
		}
	}
	return nil
}

// late finds out whether somebody has assigned an image in the last moment: nodes would
// not start any more.
func (p *Pruner) late(ctx context.Context, name string) error {
	given, err := p.Machine.Given(ctx)
	if err != nil {
		return work.Pass(err)
	}
	var to []string
	for _, g := range given {
		if g.Image == name && !slices.Contains(to, g.To) {
			to = append(to, g.To)
		}
	}
	if len(to) > 0 {
		return work.Pass(reason.New(reason.GivenLate, strings.Join(to, ",")))
	}
	return nil
}

// same reports whether an image is what somebody was shown.
func same(now, shown *Item) bool {
	if now.Folder != shown.Folder || now.Rest != shown.Rest {
		return false
	}
	if now.Rest { // It was compared with what was there in the beginning, and less can be left.
		return true
	}
	if now.Ino == 0 || shown.Ino == 0 { // There is no folder.
		return now.Ino == shown.Ino
	}
	return now.Same(shown.Ident) && now.ID == shown.ID && now.Root == shown.Root && slices.Equal(now.Files, shown.Files)
}
