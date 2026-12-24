//go:build linux

package build

import (
	"context"
	"path/filepath"

	"github.com/kanggu12/xcat-tower/internal/core/cluster"
	"github.com/kanggu12/xcat-tower/internal/core/image"
	"github.com/kanggu12/xcat-tower/internal/core/reason"
	"github.com/kanggu12/xcat-tower/internal/machine/disk"
	"github.com/kanggu12/xcat-tower/internal/machine/xcat"
)

// Describe returns what an image is: from the records when it was made here, and else as
// it is on the disk now.
func (m *Maker) Describe(ctx context.Context, name string) (*image.Record, error) {
	made, err := m.Store.Images()
	if err != nil {
		return nil, err
	}
	if r := made[name]; r != nil && len(r.Packages) > 0 {
		return r, nil
	}
	i, site, err := m.find(ctx, name)
	if err != nil {
		return nil, err
	}
	r := &image.Record{Name: name, Folder: xcat.ImageDir(*i, site)}
	if r.Folder == "" {
		return nil, reason.New(reason.NoFolder, name)
	}
	if r.Attrs, err = m.Machine.Definition(ctx, name); err != nil {
		return nil, err
	}
	if _, err := disk.Know(filepath.Join(r.Folder, "rootimg")); err != nil {
		return nil, reason.New(reason.Incomplete, "rootimg")
	}
	if r.Packages, err = disk.Packages(ctx, m.Run, filepath.Join(r.Folder, "rootimg")); err != nil {
		return nil, err
	}
	r.Kernel, r.Lists = disk.Kernel(r.Folder), disk.Lists(r.Attrs)
	return r, nil
}

// find returns an osimage, and xCAT's table of the whole cluster.
func (m *Maker) find(ctx context.Context, name string) (*cluster.Image, map[string]string, error) {
	images, err := m.Machine.Images(ctx)
	if err != nil {
		return nil, nil, err
	}
	site, err := m.Machine.Site(ctx)
	if err != nil {
		return nil, nil, err
	}
	for _, i := range images {
		if i.Name == name {
			return &i, site, nil
		}
	}
	return nil, nil, reason.New(reason.Undefined, name)
}

// Before returns the image that was made of the same recipe before another one.
func (m *Maker) Before(name string) (string, error) {
	made, err := m.Store.Images()
	if err != nil {
		return "", err
	}
	r := made[name]
	if r == nil {
		return "", reason.New(reason.NotOurs, name)
	}
	last := ""
	for _, o := range made {
		if o.Recipe == r.Recipe && !o.Whole.IsZero() && o.At.Before(r.At) && (last == "" || o.At.After(made[last].At)) {
			last = o.Name
		}
	}
	if last == "" {
		return "", reason.New(reason.NoneBefore, name)
	}
	return last, nil
}
