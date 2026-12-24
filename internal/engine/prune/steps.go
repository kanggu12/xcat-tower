//go:build linux

package prune

import (
	"context"
	"errors"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/kanggu12/xcat-tower/internal/core/cluster"
	"github.com/kanggu12/xcat-tower/internal/core/image"
	"github.com/kanggu12/xcat-tower/internal/core/reason"
	"github.com/kanggu12/xcat-tower/internal/core/spare"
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
	if shown.Only {
		return p.rest(ctx, name, say)
	}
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
	if err := w.tidy(); err != nil {
		return err
	}
	if err := w.ask(ctx); err != nil {
		return err
	}
	if err := w.uses.Unknown(o.Without); err != nil {
		return err
	}
	now, err := w.still(ctx, shown, chosen, o.ignore())
	if err != nil {
		return err
	}

	before := w.deletions[name] // What an earlier process has written down, or nil.
	d := now.Deletion
	d.Task, d.By, d.At = p.Task, shown.By, p.Now().UTC()
	if now.Rest {
		d = *before // What it was before anything of it was gone.
		d.Task = p.Task
	}
	// Nothing new begins with the image once this is there. What has begun before that is
	// seen by reading everything again. An image that is half gone has that already.
	if !before.Half() {
		if err := p.Store.SaveDeletion(&d); err != nil {
			return err
		}
	}
	untouched := func(why error) error {
		if err := p.back(name, before); err != nil {
			return err
		}
		return why
	}
	again, err := p.read(ctx)
	if err != nil {
		return untouched(err)
	}
	again.uses.Nodes = w.uses.Nodes
	last, err := again.still(ctx, shown, chosen, o.ignore())
	if err != nil {
		return untouched(err)
	}
	if ctx.Err() != nil {
		return untouched(ctx.Err())
	}

	// From here on it goes to its end, whoever wants to stop it: an rmimage that is cut
	// off ends with 0 and leaves half an image.
	err = p.finish(context.WithoutCancel(ctx), again, last, before, &d, say)
	var stays *kept
	if err == nil || errors.As(err, &stays) {
		return err
	}
	return work.Stands(err)
}

// back has on record what was there before, for an image that nothing was done to.
func (p *Pruner) back(name string, before *image.Deletion) error {
	if before == nil {
		return p.Store.DropDeletion(name)
	}
	return p.Store.SaveDeletion(before)
}

// tidy forgets what is written down about images that nothing is to be done with any more:
// a process has ended before it did anything, or somebody has made the image again. Nobody
// but this process deletes images now.
func (w *world) tidy() error {
	for name, d := range w.deletions {
		if !d.Gone.IsZero() {
			continue
		}
		if d.Half() {
			i, defined := w.images[name]
			if !defined {
				continue
			}
			rootimg, err := disk.Rootimg(i.RootImgDir)
			if err != nil {
				continue // Something else has its name, so it is not made again.
			}
			now := w.Machine.Packed(i)
			if id, _ := now.ID.Get(); !d.Again(id, now.At, rootimg) {
				continue
			}
		}
		if err := w.Store.DropDeletion(name); err != nil {
			return err
		}
		delete(w.deletions, name)
	}
	return nil
}

// finish deletes an image that nothing speaks for any more. before is what was on record
// about it, and d is what will be.
func (p *Pruner) finish(ctx context.Context, w *world, last *Item, before, d *image.Deletion, say func(string) error) error {
	name := last.Name
	if last.Root {
		if err := say("rmimage"); err != nil {
			return err // Nothing has begun, and the next one forgets it.
		}
		if err := p.files(ctx, w, last, before, d); err != nil {
			return err
		}
	} else if err := p.began(before, d); err != nil {
		return err
	}
	var others *kept // Why its definition stays, though nothing else of it does.
	if _, defined := w.images[name]; defined {
		if err := say("rmdef"); err != nil {
			return err
		}
		if err := p.undefine(ctx, last, d); err != nil && !errors.As(err, &others) {
			return err
		}
	}
	var left []string
	if last.Ino != 0 { // Otherwise there was no folder.
		var err error
		if left, err = disk.Drop(last.Folder, last.Ident); err != nil {
			return err
		}
	}
	if err := disk.Settle(filepath.Dir(last.Folder), filepath.Dir(xcat.Copies(w.site, name))); err != nil {
		return err
	}
	d.Gone, d.Far = p.Now().UTC(), w.copies()
	if others != nil { // The copies belong to that one, too.
		d.Far = nil
	}
	if err := p.Store.SaveDeletion(d); err != nil {
		return err
	}
	if len(d.Far) > 0 {
		if err := say(strings.Join(d.Far, ", ")); err != nil {
			return err
		}
	}
	stay, copied := p.unload(ctx, w, d)
	if len(left) > 0 {
		stay = append([]string{last.Folder + ": " + strings.Join(left, ", ")}, stay...)
	}
	if err := say(strings.Join(stay, ", ")); err != nil { // In the place of the last command.
		return err
	}
	if others != nil {
		return others
	}
	if err := p.late(ctx, w, last); err != nil {
		return err
	}
	return copied
}

// rest deletes what is left on service nodes of an image that is gone here.
func (p *Pruner) rest(ctx context.Context, name string, say func(string) error) error {
	w, err := p.read(ctx)
	if err != nil {
		return err
	}
	d := w.deletions[name]
	if d == nil || !w.far(d) { // Somebody has made it again since.
		return &kept{reason.New(reason.Replaced, name)}
	}
	use, err := w.uses.Of(spare.Image{Image: cluster.Image{Name: name, RootImgDir: d.Folder}, Folder: d.Folder, ID: d.ID}, spare.Ignore{Ways: true}, w.places.In)
	if err != nil {
		return err
	}
	if use != nil {
		return &kept{use}
	}
	if err := say(strings.Join(d.Far, ", ")); err != nil {
		return err
	}
	left, why := p.unload(ctx, w, d)
	if err := say(strings.Join(left, ", ")); err != nil {
		return err
	}
	return why
}

// unload deletes the copies that service nodes have of an image that is gone here, and
// returns what else is in their folders. Those that do not do it stay on record for the next
// time.
func (p *Pruner) unload(ctx context.Context, w *world, d *image.Deletion) (stay []string, why error) {
	var servers []string
	for _, s := range d.Far {
		if slices.Contains(w.copies(), s) { // Others are none any more.
			servers = append(servers, s)
		}
	}
	folder, tftp := filepath.Clean(d.Folder), w.tftp
	if xcat.SharedInstall(w.site) {
		folder = ""
	}
	if xcat.SharedTFTP(w.site) {
		tftp = nil
	}
	left, errs := make([][]string, len(servers)), make([]error, len(servers))
	each(servers, func(i int, s string) { left[i], errs[i] = p.Machine.Unload(ctx, s, d.Name, folder, tftp) })
	had := d.Far
	d.Far = nil
	var bad []string
	for i, s := range servers {
		if errs[i] != nil {
			d.Far = append(d.Far, s)
			bad = append(bad, s+": "+say(errs[i]))
		}
		for _, l := range left[i] {
			stay = append(stay, s+":"+l)
		}
	}
	if len(had) > 0 {
		if err := p.Store.SaveDeletion(d); err != nil {
			return stay, err
		}
	}
	if len(bad) > 0 {
		return stay, work.Pass(reason.New(reason.CopiesStay, strings.Join(bad, ", ")))
	}
	return stay, nil
}

// still judges an image again. It returns a kept when it cannot go any more, or is not
// what somebody was shown.
func (w *world) still(ctx context.Context, shown *Item, chosen map[string]bool, not spare.Ignore) (*Item, error) {
	now, err := w.judge(shown.Name, chosen, not)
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
func (p *Pruner) began(before, d *image.Deletion) error {
	d.Began = p.Now().UTC()
	err := p.Store.SaveDeletion(d)
	if err != nil { // Nothing is done without that, so the image is as it was.
		_ = p.back(d.Name, before)
	}
	return err
}

// files has xCAT delete the files of an image, and finds out whether they are gone.
func (p *Pruner) files(ctx context.Context, w *world, i *Item, before, d *image.Deletion) error {
	if err := p.began(before, d); err != nil {
		return err
	}
	untouched := func(why error) error {
		if err := p.back(i.Name, before); err != nil {
			return err
		}
		if before.Half() { // It is no more whole than it was.
			return why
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
	if refused { // That is only what it says, so all of the image has to be there.
		now, err := disk.Look(i.Folder, xcat.Stage(p.Host))
		if err == nil && now.Ident.Same(i.Ident) && now.Rootimg.Same(i.Rootimg) && now.In >= i.In &&
			!slices.ContainsFunc(i.Files, func(f string) bool { return !slices.Contains(now.Loads, f) }) {
			if now.Changed.Equal(i.Changed) && now.In == i.In && len(now.Loads) == len(i.Files) {
				return untouched(ended)
			}
			return untouched(reason.New(reason.Replaced, i.Name)) // By whoever has the lock.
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

// undefine deletes the definition of an image, and makes sure that it is gone. It returns
// a kept for one that is not of this image any more.
func (p *Pruner) undefine(ctx context.Context, i *Item, d *image.Deletion) error {
	name := i.Name
	attrs, err := p.Machine.Definition(ctx, name)
	if err != nil {
		return err
	}
	if attrs["rootimgdir"] != i.Folder { // rmimage can take long, and somebody has another use for the name.
		return &kept{reason.New(reason.Replaced, name)}
	}
	// Whoever goes on after this process has ended must not take away a new one.
	d.Undefined = p.Now().UTC()
	if err := p.Store.SaveDeletion(d); err != nil {
		return err
	}
	ended := p.Machine.Undefine(ctx, name, p.Out)
	images, err := p.Machine.Images(ctx)
	if err != nil {
		return err
	}
	if !slices.ContainsFunc(images, func(i cluster.Image) bool { return i.Name == name }) {
		return nil
	}
	if ended != nil { // It is still the old one.
		d.Undefined = time.Time{}
		if err := p.Store.SaveDeletion(d); err != nil {
			return err
		}
	}
	return failed(reason.NotGone, name, ended)
}

// late finds out whether somebody has assigned an image in the last moment: nodes would
// not start any more.
func (p *Pruner) late(ctx context.Context, w *world, last *Item) error {
	given, err := p.Machine.Given(ctx)
	if err != nil {
		return work.Pass(reason.New(reason.GoneUnseen, err.Error()))
	}
	i := w.images[last.Name]
	i.Name = last.Name // It can have been left without a definition.
	use, err := (&spare.Uses{Given: given}).Of(spare.Image{Image: i, Folder: last.Folder}, spare.Ignore{Stale: true}, w.places.In)
	if err != nil {
		return work.Pass(reason.New(reason.GoneUnseen, err.Error()))
	}
	var to *reason.Reason
	if errors.As(use, &to) {
		return work.Pass(reason.New(reason.GivenLate, to.About))
	}
	return nil
}

// same reports whether an image is what somebody was shown.
func same(now, shown *Item) bool {
	if now.Folder != shown.Folder || now.Rest != shown.Rest {
		return false
	}
	if now.Rest { // It is what is left of what was there in the beginning.
		return true
	}
	if now.Ino == 0 || shown.Ino == 0 { // There is no folder.
		return now.Ino == shown.Ino
	}
	return now.Same(shown.Ident) && now.Rootimg.Same(shown.Rootimg) && now.In == shown.In &&
		now.ID == shown.ID && now.Changed.Equal(shown.Changed) && slices.Equal(now.Files, shown.Files)
}
