package spare

import (
	"path"
	"strings"

	"github.com/kanggu12/xcat-tower/internal/core/reason"
)

// Other is the definition of another osimage, with where its files are.
type Other struct {
	Name     string
	Installs bool              // Nodes install it on a disk, and it has no folder of its own.
	Folder   string            // Its folder, or "".
	Attrs    map[string]string // What it is defined with.
}

// Files are the attributes of an osimage that name files.
var Files = []string{"exlist", "otherpkgdir", "otherpkglist", "partitionfile", "pkgdir", "pkglist", "postinstall", "synclists", "template"}

// Loads are the files in the folder of an image that nodes load. They can be links to
// those of another image.
var Loads = append([]string{"rootimg", "kernel", "initrd-stateless.gz", "initrd-statelite.gz"}, packed...)

// Shares returns the other osimages that need something in the folder of one, or nil.
func Shares(i Image, others []Other, in In) (use, err error) {
	var names []string
	for _, o := range others {
		if o.Name == i.Name {
			continue
		}
		yes, err := o.needs(i.Folder, in)
		if err != nil {
			return nil, err
		}
		if yes {
			names = append(names, o.Name)
		}
	}
	return used(reason.SharedWith, names), nil
}

func (o Other) needs(folder string, in In) (bool, error) {
	var paths []string
	if o.Folder != "" && !o.Installs {
		paths = append(paths, o.Folder)
		for _, f := range Loads {
			paths = append(paths, path.Join(o.Folder, f))
		}
		// Theirs is the outer one: it would lose a part.
		if yes, err := in(folder, o.Folder); err != nil || yes {
			return yes, err
		}
	}
	for _, a := range Files {
		for _, p := range strings.FieldsFunc(o.Attrs[a], func(r rune) bool { return r == ',' || r == ' ' }) {
			if a == "partitionfile" { // "s:/install/custom/part.sh" is a script, and "d:..." names the disk.
				p = strings.TrimPrefix(strings.TrimPrefix(p, "s:"), "d:")
			}
			if path.IsAbs(p) {
				paths = append(paths, p)
			}
		}
	}
	for _, p := range paths {
		if yes, err := in(p, folder); err != nil || yes {
			return yes, err
		}
	}
	return false, nil
}

// Above reports whether a folder is one that has much more than an image in it, or is
// above such a one. all are the folders that must stay. Both without links.
func Above(folder string, all []string) bool {
	for _, a := range all {
		if a == folder || folder == "/" || strings.HasPrefix(a, folder+"/") {
			return true
		}
	}
	return false
}
