package spare

import (
	"cmp"
	"slices"
	"strings"
	"time"

	"github.com/kanggu12/xcat-tower/internal/core/image"
	"github.com/kanggu12/xcat-tower/internal/core/task"
)

// Found is an image as it is on the disk now.
type Found struct {
	Folder string // Its rootimgdir, as it is defined.
	image.Ident
	ID     string // "" where there is none, or it cannot be read.
	Packed bool   // It has a packed file.
	Files  []string

	Defined bool        // xCAT has a definition of it.
	Rootimg image.Ident // Of the folder that is packed, when it is there.
	In      int         // How many things there are right in that.
	Changed time.Time   // When something was last done to one of the files.
}

// Rest reports whether what is there is what a deletion has left that did not get to its
// end. It goes on by itself then. But somebody can have made the image again since, by the
// same name and in the same folder, which rmimage leaves where it is.
func Rest(d *image.Deletion, now Found) bool {
	switch {
	case !d.Half() || now.Folder != d.Folder:
		return false
	case now.Defined && !d.Undefined.IsZero(): // The definition that it had is gone, or nobody knows.
		return false
	case now.Ident.Ino == 0: // The folder goes last, so a definition without one is a new one.
		return !now.Defined || d.Ino == 0
	case !now.Same(d.Ident), now.Rootimg.Ino != 0 && !now.Rootimg.Same(d.Rootimg), now.In > d.In:
		return false
	case now.ID != "" && d.ID != "" && now.ID != d.ID, now.Changed.After(d.Changed):
		return false
	}
	return !slices.ContainsFunc(now.Files, func(f string) bool { return !slices.Contains(d.Files, f) })
}

// packed are the names that packimage and liteimg give to what they make.
var packed = append(slices.Clone(image.PackedAs), image.Statelite)

// Ours reports whether an image is one that this program made, and that nobody has done
// anything to since. Only such ones may be deleted without somebody saying their name.
func Ours(r *image.Record, now Found) bool {
	if r == nil || r.Kind != task.Build && r.Kind != task.Commit || r.Folder != now.Folder || !r.Same(now.Ident) {
		return false // One that was brought has a record, too, and it was not made here.
	}
	// One of which only a part was packed has no number of its own, and nobody can use it.
	if id := cmp.Or(r.ID, r.Lacking); id != now.ID || id == "" && now.Packed { // Somebody has packed it by hand, and may want it.
		return false
	}
	return !slices.ContainsFunc(now.Files, func(f string) bool {
		if !strings.HasPrefix(f, "rootimg.") && !strings.HasPrefix(f, "rootimg-") {
			return false
		}
		return !slices.ContainsFunc(packed, func(p string) bool { return f == p || f == p+".sha256" || f == p+".metainfo" })
	})
}

// Goes reports whether somebody can go on with an image that is not finished. What they
// have done in it by hand is nowhere else.
func Goes(r *image.Record) bool {
	return r != nil && r.Whole.IsZero() && !r.Copied.IsZero()
}

// Newest returns the images that are kept because nothing newer has shown yet that it
// works: of each recipe as many as keep says. there tells whether one still is what its
// record says, and chosen are those that are to be deleted by their names.
func Newest(made map[string]*image.Record, keep int, there func(*image.Record) bool, chosen map[string]bool) map[string]bool {
	of := map[string][]*image.Record{}
	for name, r := range made {
		// One that the hooks of the site have not judged yet counts, too: it may be the best.
		if !r.Whole.IsZero() && r.Rejected == "" && !chosen[name] && there(r) {
			of[r.Recipe] = append(of[r.Recipe], r)
		}
	}
	all := map[string]bool{}
	for _, some := range of {
		slices.SortFunc(some, func(a, b *image.Record) int { return b.At.Compare(a.At) })
		for _, r := range some[:min(keep, len(some))] {
			all[r.Name] = true
		}
	}
	return all
}
