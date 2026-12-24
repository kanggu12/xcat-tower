package xcat

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"syscall"
	"time"

	"golang.org/x/sys/unix"

	"github.com/kanggu12/xcat-tower/internal/core/cluster"
	"github.com/kanggu12/xcat-tower/internal/core/fact"
	"github.com/kanggu12/xcat-tower/internal/core/image"
	"github.com/kanggu12/xcat-tower/internal/core/reason"
	"github.com/kanggu12/xcat-tower/internal/core/visible"
	"github.com/kanggu12/xcat-tower/internal/machine/run"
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
	Args  string          // The kernel command line, "" where it is not known how to read it.
}

// argsOf finds the kernel command line in a boot file: xNBA's "imgargs kernel ...",
// petitboot's and PXELINUX's "append ...", and GRUB's "linux FILE ...".
var argsOf = regexp.MustCompile(`(?mi)^\s*(?:imgargs\s+kernel|append|linux\S*\s+\S+)\s+(.*)$`)

// args reads it.
func args(text []byte) string {
	m := argsOf.FindSubmatch(text)
	if m == nil {
		return ""
	}
	line := strings.TrimSpace(string(m[1]))
	if len(line) > 1 && line[0] == '"' && line[len(line)-1] == '"' { // All of it in quotes, by petitboot's file.
		line = line[1 : len(line)-1] // The last argument can end in a quote of its own.
	}
	if strings.Contains(line, `\`) {
		return "" // Written for GRUB's own shell, which reads it in another way.
	}
	return line
}

// bootDir is the folder with the boot file of a node, below the one that xCAT writes to.
func bootDir(n cluster.Node) (string, error) {
	// A name is never a path. xCAT allows none with a slash either.
	if n.Name != filepath.Base(n.Name) {
		return "", reason.New(reason.BootUnread, n.Name)
	}
	switch {
	case n.Netboot == "xnba":
		return "xcat/xnba/nodes", nil
	case n.Netboot == "petitboot":
		return "petitboot", nil
	case strings.HasPrefix(n.Netboot, "grub2"):
		return "boot/grub2", nil
	case n.Netboot == "pxe":
		return "pxelinux.cfg", nil
	}
	return "", reason.New(reason.Netboot, n.Netboot)
}

// BootFile reads what a node gets at its next boot. tftp is the folder that xCAT
// writes the files to: the node's own tftpdir, or that of the site table.
func (x *XCAT) BootFile(tftp string, n cluster.Node) Boot {
	dir, err := bootDir(n)
	if err != nil {
		return Boot{Image: fact.Unknown[string](err)}
	}
	text, st, err := read(func() (*os.File, error) { return os.Open(filepath.Join(tftp, dir, n.Name)) })
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return Boot{Image: fact.None[string]()}
	case err != nil:
		return Boot{Image: fact.Unknown[string](reason.New(reason.BootUnread, err.Error()))}
	}
	return bootOf(text, st.ModTime())
}

// bootOf reads a boot file that was written at some time.
func bootOf(text []byte, at time.Time) Boot {
	names := map[string]bool{}
	for _, m := range kernelOf.FindAllSubmatch(text, -1) {
		names[string(m[1])] = true
	}
	switch len(names) {
	case 0: // "Boot from the disk", as after an installation.
		return Boot{Image: fact.None[string](), At: at}
	case 1:
		for name := range names {
			return Boot{Image: fact.Some(name), At: at, Args: args(text)}
		}
	}
	return Boot{Image: fact.Unknown[string](reason.New(reason.BootsTwo, "")), At: at}
}

// Loads compares what the next boot of a node puts together: a kernel and an initrd,
// which nodes load from copies, and the packed files of the image. genimage and
// nodeset make the copies, each in its own cases, and neither packs. packed is when
// the image was packed, or zero for one that is not.
//
// nil means that they belong together, a Reason of OldKernel, NewKernel or NoKernel
// that they do not, and any other error that it cannot be told.
func (x *XCAT) Loads(tftp string, i cluster.Image, packed time.Time) error {
	for _, name := range loaded(i) {
		made, copied := filepath.Join(i.RootImgDir, name), filepath.Join(copies(tftp, i.Name), name)
		from, err := os.Stat(made)
		if err != nil {
			return loadErr(err, i)
		}
		to, err := os.Stat(copied)
		if err != nil {
			return loadErr(err, i)
		}
		again := !packed.IsZero() && from.ModTime().After(packed) // Made again, and not packed yet.
		if again && to.ModTime().Before(from.ModTime()) {
			// genimage copies what it made, so this is the kernel from before, which was
			// packed. An osimage that shares its folder with another is often like that.
			continue
		}
		same, err := sameFile(made, copied, from, to)
		switch {
		case err != nil:
			return err
		case !same:
			return reason.New(reason.OldKernel, i.Name)
		case again:
			return reason.New(reason.NewKernel, i.Name)
		}
	}
	return nil
}

// loaded are the files of an image that nodes load before its packed ones.
func loaded(i cluster.Image) []string {
	if i.Mounted() {
		return []string{"kernel", "initrd-statelite.gz"}
	}
	return []string{"kernel", "initrd-stateless.gz"}
}

// Copies returns why a node could not start an image even after nodeset has copied what it
// loads: a kernel or an initrd that was made after the image was packed. It is no matter
// where the copy that is there already belongs to what is packed, since that stays then.
func (x *XCAT) Copies(tftp string, i cluster.Image, packed time.Time) error {
	if packed.IsZero() || x.Loads(tftp, i, packed) == nil {
		return nil
	}
	for _, name := range loaded(i) {
		if made, err := os.Stat(filepath.Join(i.RootImgDir, name)); err == nil && made.ModTime().After(packed) {
			return reason.New(reason.NewKernel, i.Name)
		}
	}
	return nil // Copying puts it right.
}

func loadErr(err error, i cluster.Image) error {
	if errors.Is(err, fs.ErrNotExist) {
		return reason.New(reason.NoKernel, i.Name)
	}
	return err
}

// sameFile reports whether a copy still is what it was made from.
func sameFile(from, copied string, a, b fs.FileInfo) (bool, error) {
	// These are 100 MB for each image. One that was copied after the other was last
	// written needs no reading.
	if a.Size() != b.Size() || b.ModTime().After(a.ModTime()) {
		return a.Size() == b.Size(), nil
	}
	f, err := os.Open(from)
	if err != nil {
		return false, err
	}
	defer f.Close()
	g, err := os.Open(copied)
	if err != nil {
		return false, err
	}
	defer g.Close()
	const piece = 1 << 20
	p, q := make([]byte, piece), make([]byte, piece)
	for {
		n, err := io.ReadFull(f, p)
		m, err2 := io.ReadFull(g, q)
		if !bytes.Equal(p[:n], q[:m]) {
			return false, nil
		}
		end := func(err error) bool { return err == io.EOF || err == io.ErrUnexpectedEOF }
		switch {
		case end(err) && end(err2):
			return true, nil
		case err != nil && !end(err):
			return false, err
		case err2 != nil && !end(err2):
			return false, err2
		}
	}
}

// Packed is an image as packimage or liteimg left it.
type Packed struct {
	ID   fact.Of[string] // IMAGEUUID. None: nothing is packed.
	At   time.Time       // When it was packed.
	Size int64           // Of the packed file, which every node loads.
	File string          // Its path, or "".
	Name string          // The osimage that it was packed for, as its own files have it, or "".
}

// info is where an image has its number.
const info = "opt/xcat/xcatinfo"

// listed reports whether a file is one of those that liteimg put aside, for nodes to
// have a copy of their own that they can write to. It keeps a list of them, a line
// for each file or folder: "IMAGE: tmpfs  /etc/ssh/". A node has the number that was
// put aside then, and liteimg writes the new one only after that.
func listed(list, file string) bool {
	for line := range strings.Lines(list) {
		f := strings.Fields(line)
		if len(f) == 0 {
			continue
		}
		if path := f[len(f)-1]; path == file || strings.HasPrefix(file, strings.TrimSuffix(path, "/")+"/") {
			return true
		}
	}
	return false
}

// changed is when a file was put where it is. A copy has the time of what it was
// copied from, and this one of its own.
func changed(st fs.FileInfo) time.Time {
	return time.Unix(st.Sys().(*syscall.Stat_t).Ctim.Unix())
}

// Packed reads what is in the folder of an image that is packed.
func (x *XCAT) Packed(i cluster.Image) Packed {
	if !filepath.IsAbs(i.RootImgDir) {
		return Packed{ID: fact.Unknown[string](reason.New(reason.ImageFolder, i.RootImgDir))}
	}
	names := image.PackedAs
	if i.Statelite() { // It can be in the same folder as an image that is not.
		names = []string{image.Statelite}
	}
	var p Packed
	open := false // Whether the web server can read it.
	for _, name := range names {
		st, err := os.Stat(filepath.Join(i.RootImgDir, name))
		if err != nil {
			if errors.Is(err, fs.ErrNotExist) {
				continue
			}
			return Packed{ID: fact.Unknown[string](reason.New(reason.ImageUnread, err.Error()))}
		}
		p.At, p.Size, open = st.ModTime(), st.Size(), st.Mode()&0o004 != 0
		p.File = filepath.Join(i.RootImgDir, name)
		break
	}
	switch {
	case p.At.IsZero():
		p.ID = fact.None[string]()
		return p
	case !open:
		// Up to xCAT 2.18 packimage writes the file in its place, and lets others read it
		// when it is whole. Nodes get it from the web server, which is one of them.
		p.ID = fact.Unknown[string](reason.New(reason.Packing, ""))
		return p
	}
	// The files of the image come from anywhere, and a link in them may point out of
	// it, to a file of this machine. OpenInRoot does not follow such a link.
	inside := func(name string) func() (*os.File, error) {
		return func() (*os.File, error) { return os.OpenInRoot(filepath.Join(i.RootImgDir, "rootimg"), name) }
	}
	name, written := info, fs.FileInfo.ModTime
	if i.Statelite() {
		list, _, err := read(inside(".statelite/litefile.save"))
		if err != nil && !errors.Is(err, fs.ErrNotExist) {
			p.ID = fact.Unknown[string](reason.New(reason.ImageUnread, err.Error()))
			return p
		}
		if listed(string(list), "/"+info) {
			name, written = ".default/"+info, changed
		}
	}
	text, st, err := read(inside(name))
	if err != nil {
		// Packed, and its folder was deleted to save room: which build it is cannot be
		// told from outside.
		p.ID = fact.Unknown[string](reason.New(reason.ImageUnread, err.Error()))
		return p
	}
	// packimage writes the new number first, and the packed file minutes later. In
	// between, after a failure, and after liteimg in the same folder, the number is
	// not that of what nodes load.
	if written(st).After(p.At) {
		p.ID = fact.Unknown[string](reason.New(reason.Packing, ""))
		return p
	}
	vars := variables(strings.Split(string(text), "\n"))
	id := vars["IMAGEUUID"]
	p.Name = vars["IMAGENAME"]
	if id == "" {
		p.ID = fact.Unknown[string](reason.New(reason.ImageNoID, ""))
		return p
	}
	p.ID = fact.Some(id)
	return p
}

// Folder is the folder that a path leads to with every link followed, or "" when
// it leads to none.
func (x *XCAT) Folder(dir string) string {
	real, err := filepath.EvalSymlinks(dir)
	if err != nil {
		return ""
	}
	return real
}

// Here reports whether a name or an address is this machine's. xCAT may have the
// management node itself as the server of a node. Without an answer it is not: the
// files of that server are then said to be on it, and not taken for these.
func (x *XCAT) Here(ctx context.Context, host string) bool {
	if name, err := os.Hostname(); err == nil {
		short, _, _ := strings.Cut(name, ".")
		if host == name || host == short {
			return true
		}
	}
	// getent looks where xCAT does: in /etc/hosts first, on most systems.
	found, err := x.Run.Run(ctx, run.Cmd{Args: []string{"getent", "ahosts", host}, Timeout: 10 * time.Second})
	if err != nil {
		return false
	}
	own, err := x.Run.Run(ctx, run.Cmd{Args: []string{"ip", "-o", "addr", "show"}, Timeout: 10 * time.Second})
	if err != nil {
		return false
	}
	mine := map[string]bool{}
	for line := range strings.Lines(own.Stdout) { // "2: eth0    inet 10.0.0.1/24 brd ..."
		if f := strings.Fields(line); len(f) > 3 {
			address, _, _ := strings.Cut(f[3], "/")
			mine[address] = true
		}
	}
	for line := range strings.Lines(found.Stdout) { // "10.0.0.1        STREAM mn1"
		if f := strings.Fields(line); len(f) > 0 && mine[f[0]] {
			return true
		}
	}
	return false
}

// read returns the text of a small regular file, and what is known about the file.
func read(open func() (*os.File, error)) ([]byte, fs.FileInfo, error) {
	f, err := open()
	if err != nil {
		return nil, nil, err
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return nil, nil, err
	}
	if !st.Mode().IsRegular() || st.Size() > maxFile {
		return nil, nil, fmt.Errorf("%s is not a small file", f.Name())
	}
	text, err := io.ReadAll(io.LimitReader(f, maxFile))
	if err != nil {
		return nil, nil, err
	}
	return []byte(visible.Text(string(text))), st, nil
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

// Stamps tells the files of an image apart from those that somebody puts in their place:
// what nodes load, by the name of each file. One that is not there is an error.
func (x *XCAT) Stamps(i cluster.Image) (map[string]string, error) {
	names := []string{"kernel", "initrd-stateless.gz"}
	if i.Mounted() {
		names[1] = "initrd-statelite.gz"
	} else {
		p := x.Packed(i)
		if id, ok := p.ID.Get(); !ok || id == "" {
			if p.ID.IsNone() {
				return nil, reason.New(reason.NotPacked, i.Name)
			}
			return nil, p.ID.Why()
		}
		names = append(names, filepath.Base(p.File))
	}
	all := map[string]string{}
	for _, name := range names {
		st, err := os.Stat(filepath.Join(i.RootImgDir, name))
		if errors.Is(err, fs.ErrNotExist) {
			return nil, reason.New(reason.Incomplete, filepath.Join(i.RootImgDir, name))
		}
		if err != nil {
			return nil, err
		}
		all[name] = fmt.Sprintf("%d %d %d", st.Size(), st.ModTime().UnixNano(), st.Sys().(*syscall.Stat_t).Ino)
	}
	return all, nil
}
