// Package image is what is kept about the images that this program makes, and how
// they are named.
//
// A recipe is an osimage that somebody defined, as copycds or an administrator does. A
// build is an image made from it, and an osimage of its own: "<recipe>.20261224-1".
package image

import (
	"strconv"
	"strings"
	"time"
)

// Record is what is kept about one build. It is the proof that this program made the
// image: nothing without one is ever deleted by itself.
type Record struct {
	Format int       `json:"format"`
	Name   string    `json:"name"` // Of the osimage.
	Recipe string    `json:"recipe"`
	From   string    `json:"from,omitempty"`   // The image that it is a changed copy of.
	Script string    `json:"script,omitempty"` // What was run in that copy.
	Kind   string    `json:"kind"`             // Of the task that made it.
	Task   string    `json:"task"`
	At     time.Time `json:"at"`
	By     string    `json:"by"`
	Note   string    `json:"note,omitempty"`

	// The folder that was made for it, and what the system knows that folder by. Another
	// folder that has its name later is not the one that was made.
	Folder string `json:"folder"`
	Ident

	Copied time.Time `json:"copied,omitzero"` // What it is a copy of is in its folder, to be changed.

	// The rest is there once the image is whole.
	Whole    time.Time         `json:"whole,omitzero"`
	ID       string            `json:"id,omitempty"` // IMAGEUUID.
	Files    []File            `json:"files,omitempty"`
	Unpacked int64             `json:"unpacked,omitempty"` // Bytes on the disk.
	Kernel   string            `json:"kernel,omitempty"`   // Its version.
	Attrs    map[string]string `json:"attrs,omitempty"`    // The definition.
	Lists    map[string]string `json:"lists,omitempty"`    // What was in the files that the definition names, by their paths.
	Packages []string          `json:"packages,omitempty"`

	// Lacking is the IMAGEUUID of a packed file that was found to have only a part of the image.
	Lacking string `json:"lacking,omitempty"`

	Checked  time.Time `json:"checked,omitzero"`   // The hooks of build.done took it, or there were none.
	Rejected string    `json:"rejected,omitempty"` // Why they did not.
}

// Ident is what the system knows a folder by, whatever its name is.
type Ident struct {
	Dev  uint64    `json:"dev,omitempty"` // Of the disk. It can be another one after a restart.
	Ino  uint64    `json:"ino,omitempty"` // Of the folder on it. That of a deleted one is given away again.
	Born time.Time `json:"born,omitzero"` // When it was made, or zero where the disk does not keep that.
}

// Same reports whether both are the same folder.
func (a Ident) Same(b Ident) bool {
	if a.Ino == 0 || a.Ino != b.Ino {
		return false
	}
	if a.Born.IsZero() || b.Born.IsZero() {
		return a.Dev == b.Dev || counted(a.Dev) && counted(b.Dev)
	}
	return a.Born.Equal(b.Born)
}

// counted reports whether a disk has its number only by the order in which it was mounted, as
// one on the network does. After a restart, and on another machine, it has another one.
func counted(dev uint64) bool { return dev>>8&0xfff == 0 && dev>>44 == 0 }

// Deletion is what is kept about an image while it is deleted, and after. It is written
// before anything is done to the image, with what somebody was shown of it. It is no
// part of the Record: that one is the proof that this program made an image, and other
// images are deleted, too.
type Deletion struct {
	Format int    `json:"format"`
	Name   string `json:"name"`
	Folder string `json:"folder"` // Its rootimgdir.
	Ident
	ID      string   `json:"id,omitempty"` // IMAGEUUID. It is in one of the first files that go.
	Files   []string `json:"files,omitempty"`
	Rootimg Ident    `json:"rootimg,omitzero"` // The folder in it that is packed, when it is there.
	In      int      `json:"in,omitempty"`     // How many things there were right in that.
	// When something was last done to one of the files. The disk can be on another machine,
	// and this is by the clock of that one, as all the times of its files are.
	Changed   time.Time `json:"changed,omitzero"`
	Task      string    `json:"task,omitempty"`
	By        string    `json:"by,omitempty"`
	At        time.Time `json:"at,omitzero"`
	Began     time.Time `json:"began,omitzero"`     // From here on, files of it can be missing.
	Undefined time.Time `json:"undefined,omitzero"` // From here on, a definition can be a new one.
	Gone      time.Time `json:"gone,omitzero"`
	Far       []string  `json:"far,omitempty"` // The service nodes that can still have copies of its files.
}

// Half reports whether an image can be neither used nor taken for deleted.
func (d *Deletion) Half() bool { return d != nil && !d.Began.IsZero() && d.Gone.IsZero() }

// Again reports whether somebody has made an image again after a part of it was gone. id is
// the number that it has now, at when it was packed, and rootimg the folder that was
// packed. The one that rmimage has begun with does not get whole again: genimage installs
// into it, and leaves out every package that is on record there.
func (d *Deletion) Again(id string, at time.Time, rootimg Ident) bool {
	return d.Half() && rootimg.Ino != 0 && !rootimg.Same(d.Rootimg) &&
		id != "" && (d.ID != "" && id != d.ID || at.After(d.Changed))
}

// PackedAs are the files that packimage makes, in the order that xCAT looks for them. It
// takes the first that is there, also when one of the others is newer.
var PackedAs = []string{"rootimg.cpio.gz", "rootimg.cpio.xz", "rootimg.tar.gz", "rootimg.tar.xz", "rootimg.sfs", "rootimg.gz"}

// Statelite is the one that liteimg makes.
const Statelite = "rootimg-statelite.gz"

// File is one of the files that nodes load.
type File struct {
	Name string    `json:"name"`
	Size int64     `json:"size"`
	At   time.Time `json:"at"`
	Sum  string    `json:"sha256"`
}

// Fit reports whether nodes may be given the image: it is whole, and it was checked.
func (r *Record) Fit() bool { return !r.Whole.IsZero() && !r.Checked.IsZero() && r.Rejected == "" }

// Packed is the size of the packed file, which every node loads. The kernel and the
// initrd are small beside it, and xCAT's own listings leave them out, too.
func (r *Record) Packed() int64 {
	for _, f := range r.Files {
		if strings.HasPrefix(f.Name, "rootimg.") {
			return f.Size
		}
	}
	return 0
}

// Name is the name of the next build of a recipe, by the pattern of the settings:
// "{date}" is the day, and "{n}" the first number for which the name is not taken.
func Name(recipe, pattern string, now time.Time, taken func(string) bool) string {
	for n := 1; ; n++ {
		name := recipe + "." + strings.NewReplacer("{date}", now.Format("20060102"), "{n}", strconv.Itoa(n)).Replace(pattern)
		if !taken(name) {
			return name
		}
	}
}

// Simple reports whether a name is one with which every command of xCAT's does what it should.
// rmimage does not with some that others take.
func Simple(name string) bool {
	return Plain(name) && name[0] != '.' && !strings.ContainsAny(name, "/+@%:")
}

// Plain reports whether xCAT can work with a name or a folder. It hands both to a
// shell without quotes, where a space makes two of one.
func Plain(s string) bool {
	return s != "" && s[0] != '-' && !strings.ContainsFunc(s, func(r rune) bool {
		return (r < 'a' || r > 'z') && (r < 'A' || r > 'Z') && (r < '0' || r > '9') && !strings.ContainsRune("._-+/@%:", r)
	})
}
