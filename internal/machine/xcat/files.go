package xcat

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"golang.org/x/sys/unix"

	"github.com/kanggu12/xcat-tower/internal/core/cluster"
	"github.com/kanggu12/xcat-tower/internal/core/fact"
	"github.com/kanggu12/xcat-tower/internal/core/reason"
)

// maxFile is more than any file read here has. What is larger is not one of them.
const maxFile = 1 << 20

// kernelOf finds the osimage in a boot file. nodeset copies every osimage's
// kernel to a folder of its name and has the node load it from there.
var kernelOf = regexp.MustCompile(`xcat/osimage/([^/\s]+)/`)

// Boot is what a node's boot file tells it to load.
type Boot struct {
	Image fact.Of[string] // None: there is no file, or it starts no osimage.
	At    time.Time       // When nodeset wrote it.
}

// BootFile reads what a node gets at its next boot. tftp is the site table's
// tftpdir.
func (x *XCAT) BootFile(tftp string, n cluster.Node) Boot {
	var dir string
	switch {
	case n.Netboot == "xnba":
		dir = "xcat/xnba/nodes"
	case n.Netboot == "petitboot":
		dir = "petitboot"
	case strings.HasPrefix(n.Netboot, "grub2"):
		dir = "boot/grub2"
	case n.Netboot == "pxe":
		dir = "pxelinux.cfg"
	default:
		return Boot{Image: fact.Unknown[string](reason.New(reason.Netboot, n.Netboot))}
	}
	// A name is never a path. xCAT allows none with a slash either.
	if n.Name != filepath.Base(n.Name) {
		return Boot{Image: fact.Unknown[string](reason.New(reason.BootUnread, n.Name))}
	}
	text, at, err := read(func() (*os.File, error) { return os.Open(filepath.Join(tftp, dir, n.Name)) })
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return Boot{Image: fact.None[string]()}
	case err != nil:
		return Boot{Image: fact.Unknown[string](reason.New(reason.BootUnread, err.Error()))}
	}
	names := map[string]bool{}
	for _, m := range kernelOf.FindAllSubmatch(text, -1) {
		names[string(m[1])] = true
	}
	switch len(names) {
	case 0: // "Boot from the disk", as after an installation.
		return Boot{Image: fact.None[string](), At: at}
	case 1:
		for name := range names {
			return Boot{Image: fact.Some(name), At: at}
		}
	}
	return Boot{Image: fact.Unknown[string](reason.New(reason.BootsTwo, "")), At: at}
}

// Packed is a diskless image as packimage left it.
type Packed struct {
	ID   fact.Of[string] // IMAGEUUID. None: nothing is packed.
	At   time.Time       // When it was packed.
	Size int64           // Of the packed file, which every node loads.
}

// packedNames are the files packimage makes, with those of older versions.
var packedNames = []string{"rootimg.cpio.gz", "rootimg.cpio.xz", "rootimg.tar.gz", "rootimg.tar.xz", "rootimg.sfs", "rootimg.gz"}

// Packed reads what is in a diskless image's folder.
func (x *XCAT) Packed(i cluster.Image) Packed {
	if !filepath.IsAbs(i.RootImgDir) {
		return Packed{ID: fact.Unknown[string](reason.New(reason.ImageFolder, i.RootImgDir))}
	}
	var p Packed
	for _, name := range packedNames {
		st, err := os.Stat(filepath.Join(i.RootImgDir, name))
		if err != nil {
			if errors.Is(err, fs.ErrNotExist) {
				continue
			}
			return Packed{ID: fact.Unknown[string](reason.New(reason.ImageUnread, err.Error()))}
		}
		// packimage leaves the other forms from before in place; the newest is in use.
		if st.ModTime().After(p.At) {
			p.At, p.Size = st.ModTime(), st.Size()
		}
	}
	if p.At.IsZero() {
		p.ID = fact.None[string]()
		return p
	}
	// The files of the image come from anywhere, and a link in them may point out of
	// it, to a file of this machine. OpenInRoot does not follow such a link.
	text, _, err := read(func() (*os.File, error) {
		return os.OpenInRoot(filepath.Join(i.RootImgDir, "rootimg"), "opt/xcat/xcatinfo")
	})
	if err != nil {
		// Packed, and its folder was deleted to save room: which build it is cannot be
		// told from outside.
		p.ID = fact.Unknown[string](reason.New(reason.ImageUnread, err.Error()))
		return p
	}
	id := variables(strings.Split(string(text), "\n"))["IMAGEUUID"]
	if id == "" {
		p.ID = fact.Unknown[string](reason.New(reason.ImageNoID, ""))
		return p
	}
	p.ID = fact.Some(id)
	return p
}

// read returns the text of a small regular file and when it was written.
func read(open func() (*os.File, error)) ([]byte, time.Time, error) {
	f, err := open()
	if err != nil {
		return nil, time.Time{}, err
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return nil, time.Time{}, err
	}
	if !st.Mode().IsRegular() || st.Size() > maxFile {
		return nil, time.Time{}, fmt.Errorf("%s is not a small file", f.Name())
	}
	text, err := io.ReadAll(io.LimitReader(f, maxFile))
	if err != nil {
		return nil, time.Time{}, err
	}
	return bytes.ToValidUTF8(text, nil), st.ModTime(), nil
}

// Missing returns the commands of xCAT's that this program calls and that are not
// where they should be.
func (x *XCAT) Missing() []string {
	var missing []string
	for _, name := range []string{"lsdef", "lsxcatd", "nodels", "rpower", "tabdump", "xdsh"} {
		if st, err := os.Stat(x.path(name)); err != nil || st.Mode().Perm()&0o111 == 0 {
			missing = append(missing, name)
		}
	}
	return missing
}

// Free is the free space of the filesystem a folder is on, in bytes.
func (x *XCAT) Free(dir string) (int64, error) {
	var st unix.Statfs_t
	if err := unix.Statfs(dir, &st); err != nil {
		return 0, &fs.PathError{Op: "statfs", Path: dir, Err: err}
	}
	return int64(st.Bavail) * st.Bsize, nil //nolint:unconvert // Bsize has another type on other machines.
}
