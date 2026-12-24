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
		return a.Dev == b.Dev
	}
	return a.Born.Equal(b.Born)
}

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

// Plain reports whether xCAT can work with a name or a folder. It hands both to a
// shell without quotes, where a space makes two of one.
func Plain(s string) bool {
	return s != "" && s[0] != '-' && !strings.ContainsFunc(s, func(r rune) bool {
		return (r < 'a' || r > 'z') && (r < 'A' || r > 'Z') && (r < '0' || r > '9') && !strings.ContainsRune("._-+/@%:", r)
	})
}
