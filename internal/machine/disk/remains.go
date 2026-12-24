//go:build linux

package disk

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"golang.org/x/sys/unix"

	"github.com/kanggu12/xcat-tower/internal/core/image"
	"github.com/kanggu12/xcat-tower/internal/core/reason"
)

// Files is what is in the folder of an image, as far as deleting it goes.
type Files struct {
	Real    string // The folder, without links.
	Ident   image.Ident
	Root    bool        // Its rootimg is there.
	Rootimg image.Ident // Of that.
	In      int         // How many things there are right in that.
	Loads   []string    // The files that rmimage would delete, by their names.
	Changed time.Time   // When one of those was last written, or given another name.
	Temps   []string    // What a packimage has left there. Newer versions of rmimage delete it, too.
	Others  []string    // What else is there.
}

// always are files that every rmimage deletes, beside those that begin with "rootimg.".
var always = []string{"kernel", "initrd-stateless.gz", "initrd-statelite.gz"}

// Look looks at the folder of an image, and refuses one that rmimage would go wrong with.
// The error is fs.ErrNotExist when there is no such folder. stage is how the names of
// folders begin that a packimage on this machine leaves behind.
func Look(folder, stage string) (*Files, error) {
	id, err := Know(folder)
	if err != nil {
		return nil, err
	}
	f := &Files{Ident: id}
	if f.Real, err = filepath.EvalSymlinks(folder); err != nil {
		return nil, err
	}
	found, err := os.ReadDir(folder)
	if err != nil {
		return nil, err
	}
	for _, d := range found {
		name := d.Name()
		at := filepath.Join(folder, name)
		switch {
		case name == "rootimg":
			if d.Type()&fs.ModeSymlink != 0 || !d.IsDir() { // It would follow it, and take mounts away there.
				return nil, reason.New(reason.OddFile, at)
			}
			in, err := os.ReadDir(at)
			if err != nil {
				return nil, err
			}
			f.Root, f.In = true, len(in)
			if f.Rootimg, err = ident(at); err != nil {
				return nil, err
			}
		case strings.HasPrefix(name, ".packimage-"):
			// Its lock is on the machine that packs, and says nothing here.
			if !strings.HasPrefix(name, stage) {
				return nil, reason.New(reason.PackedElsewhere, at)
			}
			f.Temps = append(f.Temps, name)
		case strings.HasPrefix(name, ".rootimg-previous-"):
			f.Temps = append(f.Temps, name)
		case slices.Contains(always, name) || strings.HasPrefix(name, "rootimg.") || strings.HasPrefix(name, image.Statelite) || name == "initrd-stateless.gz.rootimgcheck":
			if st, err := os.Stat(at); errors.Is(err, fs.ErrNotExist) || err == nil && !st.Mode().IsRegular() {
				return nil, reason.New(reason.OddFile, at) // It would stay, and the image be neither there nor gone.
			} else if err != nil {
				return nil, err
			}
			var times unix.Stat_t
			if err := unix.Lstat(at, &times); err != nil {
				return nil, &fs.PathError{Op: "lstat", Path: at, Err: err}
			}
			f.changed(times)
			if d.Type()&fs.ModeSymlink != 0 {
				to, err := filepath.EvalSymlinks(at)
				if err != nil {
					return nil, err
				}
				if filepath.Dir(to) == f.Real { // When that one is gone it leads to nothing, and stays.
					return nil, reason.New(reason.OddFile, at)
				}
				if err := unix.Stat(at, &times); err != nil {
					return nil, &fs.PathError{Op: "stat", Path: at, Err: err}
				}
				f.changed(times)
			}
			f.Loads = append(f.Loads, name)
		default:
			f.Others = append(f.Others, name)
		}
	}
	return f, nil
}

// changed takes note of when something was done to one of the files.
func (f *Files) changed(st unix.Stat_t) {
	if t := time.Unix(st.Ctim.Unix()).UTC(); t.After(f.Changed) {
		f.Changed = t
	}
}

// Rootimg returns what the system knows the rootimg of an image by, or nothing when there
// is none.
func Rootimg(folder string) (image.Ident, error) {
	if !filepath.IsAbs(folder) { // An osimage can be without one.
		return image.Ident{}, nil
	}
	id, err := Know(filepath.Join(folder, "rootimg"))
	if errors.Is(err, fs.ErrNotExist) {
		return image.Ident{}, nil
	}
	return id, err
}

// Left returns which files of an image are still there that every rmimage deletes. loads
// are those that it had. Older versions leave two kinds of files behind.
func Left(folder string, loads []string) ([]string, error) {
	var left []string
	for _, name := range append([]string{"rootimg"}, loads...) {
		if strings.HasPrefix(name, image.Statelite) || name == "initrd-stateless.gz.rootimgcheck" {
			continue
		}
		there, err := There(filepath.Join(folder, name))
		if err != nil {
			return nil, err
		}
		if there {
			left = append(left, name)
		}
	}
	return left, nil
}

// There reports whether there is anything under a name. An error is no answer.
func There(path string) (bool, error) {
	_, err := os.Lstat(path)
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	return err == nil, err
}

// Drop deletes a folder that is empty, when it is the one that is meant. It returns what
// is still in it otherwise.
func Drop(folder string, id image.Ident) (left []string, err error) {
	now, err := Know(folder)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if !now.Same(id) {
		return nil, reason.New(reason.Replaced, folder)
	}
	found, err := os.ReadDir(folder)
	if err != nil {
		return nil, err
	}
	for _, d := range found {
		left = append(left, d.Name())
	}
	if len(left) > 0 {
		return left, nil
	}
	// The system refuses it for one that is not empty, whatever happened since.
	return nil, os.Remove(folder)
}

// Settle has the system write to the disk what was done in the file systems of some
// folders, those that are there. Otherwise a deletion could be on record, and the files be
// back after the power was off.
func Settle(folders ...string) error {
	for _, dir := range folders {
		f, err := os.Open(dir)
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			return err
		}
		err = unix.Syncfs(int(f.Fd()))
		_ = f.Close()
		if err != nil {
			return &fs.PathError{Op: "syncfs", Path: dir, Err: err}
		}
	}
	return nil
}

// Places finds out whether a path is in a folder, by what the folders are and not by
// their names. It remembers what it has looked at.
type Places struct {
	Install string // Where a path begins that does not begin with /.
	seen    map[string]above
}

// above are the folders that a path is in, itself included.
type above struct {
	all []image.Ident
	err error
}

// In reports whether a path is a folder or something in it. What is not there is in no
// folder.
func (p *Places) In(path, folder string) (bool, error) {
	if !filepath.IsAbs(path) {
		path = filepath.Join(p.Install, path)
	}
	a, b := p.above(path), p.above(folder)
	if a.err != nil {
		return false, a.err
	}
	if b.err != nil {
		return false, b.err
	}
	return len(b.all) > 0 && slices.ContainsFunc(a.all, func(i image.Ident) bool { return i.Dev == b.all[0].Dev && i.Same(b.all[0]) }), nil
}

func (p *Places) above(path string) above {
	if a, ok := p.seen[path]; ok {
		return a
	}
	a := above{}
	real, err := filepath.EvalSymlinks(path)
	switch {
	case errors.Is(err, fs.ErrNotExist):
	case err != nil:
		a.err = err
	default:
		for at := real; ; at = filepath.Dir(at) {
			id, err := ident(at)
			if err != nil {
				a = above{err: err}
				break
			}
			a.all = append(a.all, id)
			if at == "/" {
				break
			}
		}
	}
	if p.seen == nil {
		p.seen = map[string]above{}
	}
	p.seen[path] = a
	return a
}
