//go:build linux

package build

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"path/filepath"
	"time"

	"github.com/kanggu12/xcat-tower/internal/core/cluster"
	"github.com/kanggu12/xcat-tower/internal/core/image"
	"github.com/kanggu12/xcat-tower/internal/core/reason"
	"github.com/kanggu12/xcat-tower/internal/machine/store"
	"github.com/kanggu12/xcat-tower/internal/machine/xcat"
)

// Import is the kind of a record that somebody brought along. The image was made by
// other means, so the record says what it is and not that it may be deleted.
const Import = "import"

// known is a line of what is brought along: what another tool, or a person, knows about
// an image.
type known struct {
	Image  string `json:"image"`
	Parent string `json:"parent"`
	Recipe string `json:"recipe"`
	Note   string `json:"note"`
	Date   string `json:"date"` // 2026-12-24T12:00:00Z, or only the day.
	By     string `json:"by"`
	Script string `json:"script"`
}

// Brought is what became of a line. Err is nil when there is a record now, or was one.
type Brought struct {
	Image string
	New   bool
	Err   error
}

// Import reads what is known about images, a JSON object on each line, and keeps it with
// what is on the disk. A line that cannot be read stops it before anything is kept.
func (m *Maker) Import(ctx context.Context, from io.Reader, write bool) ([]Brought, error) {
	var all []known
	by := map[string]known{}
	in := bufio.NewScanner(from)
	in.Buffer(nil, 4<<20) // A script can be long.
	for n := 1; in.Scan(); n++ {
		if len(bytes.TrimSpace(in.Bytes())) == 0 {
			continue
		}
		var k known
		d := json.NewDecoder(bytes.NewReader(in.Bytes()))
		d.DisallowUnknownFields() // A wrong name would lose what is behind it.
		if err := d.Decode(&k); err != nil {
			return nil, fmt.Errorf("line %d: %w", n, err)
		}
		if k.Image == "" {
			return nil, fmt.Errorf("line %d: it names no image", n)
		}
		if _, err := when(k.Date); err != nil {
			return nil, fmt.Errorf("line %d: %w", n, err)
		}
		if by[k.Image].Image != "" {
			return nil, fmt.Errorf("line %d: %s was there before", n, k.Image)
		}
		by[k.Image], all = k, append(all, k)
	}
	if err := in.Err(); err != nil {
		return nil, err
	}
	images, err := m.Machine.Images(ctx)
	if err != nil {
		return nil, err
	}
	site, err := m.Machine.Site(ctx)
	if err != nil {
		return nil, err
	}
	are := map[string]cluster.Image{}
	for _, i := range images {
		are[i.Name] = i
	}
	var out []Brought
	for _, k := range all {
		b := Brought{Image: k.Image}
		i, ok := are[k.Image]
		switch {
		case !ok:
			b.Err = reason.New(reason.Undefined, k.Image)
		case write:
			r := m.record(k, by, i, site)
			err := m.Store.Reserve(r)
			if b.New = err == nil; err != nil && !errors.Is(err, fs.ErrExist) {
				return out, err
			}
			if !b.New {
				if b.New, b.Err, err = m.instead(r); err != nil {
					return out, err
				}
			}
		default:
			_, err := m.Store.Image(k.Image)
			if b.New = errors.Is(err, fs.ErrNotExist); err != nil && !b.New {
				return out, err
			}
			if !b.New {
				if b.New, err = m.over(k.Image); err != nil {
					return out, err
				}
			}
		}
		out = append(out, b)
	}
	return out, nil
}

// instead keeps a record in the place of an earlier one, if that one is over. busy is why
// it did not, when somebody works at the image.
func (m *Maker) instead(r *image.Record) (done bool, busy, err error) {
	lock, err := m.Store.Alone(r.Name) // Whoever deletes it writes in the same place.
	if errors.Is(err, store.ErrHeld) {
		return false, reason.New(reason.Busy, r.Name), nil
	}
	if err != nil {
		return false, nil, err
	}
	defer lock.Release()
	if done, err = m.over(r.Name); err != nil || !done {
		return false, nil, err
	}
	return true, nil, errors.Join(m.Store.SaveImage(r), m.Store.DropDeletion(r.Name))
}

// over reports whether the record of a name is of an earlier image that was brought, too,
// and has been deleted since. The name can be given to another one then.
func (m *Maker) over(name string) (bool, error) {
	before, err := m.Store.Image(name)
	if err != nil {
		return false, err
	}
	d, err := m.Store.Deletion(name)
	return err == nil && before.Kind == Import && d != nil && !d.Gone.IsZero(), err
}

// record is what is kept about one of them.
func (m *Maker) record(k known, by map[string]known, i cluster.Image, site map[string]string) *image.Record {
	at, _ := when(k.Date)
	r := &image.Record{
		Name: k.Image, Recipe: m.root(k, by), From: k.Parent, Kind: Import, At: at, By: k.By, Note: k.Note, Script: k.Script,
		Folder: xcat.ImageDir(i, site),
	}
	i.RootImgDir = r.Folder
	p := m.Machine.Packed(i)
	if id, ok := p.ID.Get(); ok {
		// Somebody has used it, and that was before there was anything to check it.
		r.ID, r.Whole, r.Checked = id, p.At.UTC(), p.At.UTC()
		r.Files = []image.File{{Name: filepath.Base(p.File), Size: p.Size, At: p.At.UTC()}}
	}
	if r.At.IsZero() { // Nobody knows when it was made, but this is when it was packed last.
		r.At = p.At.UTC()
	}
	return r
}

// root is the recipe of an image. Without one it belongs to where its line of images
// begins.
func (m *Maker) root(k known, by map[string]known) string {
	seen := map[string]bool{}
	for {
		seen[k.Image] = true
		up, ok := by[k.Parent]
		switch {
		case k.Recipe != "":
			return k.Recipe
		case k.Parent == "":
			return k.Image
		case !ok: // It may be known from before.
			if r, err := m.Store.Image(k.Parent); err == nil {
				return r.Recipe
			}
			return k.Parent
		case seen[up.Image]: // They name each other.
			return k.Image
		}
		k = up
	}
}

// when reads a date.
func when(s string) (time.Time, error) {
	if s == "" {
		return time.Time{}, nil
	}
	if t, err := time.Parse(time.RFC3339, s); err == nil {
		return t.UTC(), nil
	}
	t, err := time.ParseInLocation(time.DateOnly, s, time.Local)
	return t.UTC(), err
}
