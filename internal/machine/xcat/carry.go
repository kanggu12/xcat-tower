package xcat

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/kanggu12/xcat-tower/internal/core/cluster"
	"github.com/kanggu12/xcat-tower/internal/core/reason"
	"github.com/kanggu12/xcat-tower/internal/machine/run"
)

const (
	// carrying is how long copying an osimage to a service node may take, and summing how
	// long that may take to read it again.
	carrying, summing = 2 * time.Hour, 30 * time.Minute
)

// SharedInstall reports whether service nodes have the osimages of this machine, and none of
// their own.
func SharedInstall(site map[string]string) bool {
	return site["installloc"] != "" || strings.EqualFold(site["sharedinstall"], "all")
}

// Cargo is an osimage that is to be on a service node.
type Cargo struct {
	cluster.Image
	Packed Packed
	// Install has its files copied to the folder that they are in here, and TFTP are the
	// folders that nodes load kernels from there.
	Install bool
	TFTP    []string
	Scripts string // A folder with the postscripts of all nodes, or "".
}

// beside are the files that xCAT keeps beside another one: how nodes check it, or get it
// all together.
var beside = []string{"", ".sha256", ".rootimgcheck", ".uftp"}

// Files are those of an osimage that nodes load, and how much that is.
func (c Cargo) Files() (all []string, size int64, err error) {
	names := loaded(c.Image)
	if c.Packed.File != "" {
		names = append(names, filepath.Base(c.Packed.File))
	}
	for _, name := range names {
		for _, end := range beside {
			path := filepath.Join(c.RootImgDir, name+end)
			st, err := os.Stat(path)
			if errors.Is(err, fs.ErrNotExist) && end != "" {
				continue
			}
			if err != nil {
				return nil, 0, loadErr(err, c.Image)
			}
			all, size = append(all, path), size+st.Size()
		}
	}
	return all, size, nil
}

// Size is how much there is to copy when a service node has nothing of it, or 0 when that is
// not known.
func (c Cargo) Size() int64 {
	_, size, err := c.Files()
	if err != nil {
		return 0
	}
	if !c.Install {
		size = 0
	}
	for _, name := range loaded(c.Image) {
		if st, err := os.Stat(filepath.Join(c.RootImgDir, name)); err == nil {
			size += st.Size() * int64(len(c.TFTP))
		}
	}
	return size
}

// Carry copies an osimage to a service node, and makes sure that what is there then is what
// is here. A node that loads one of the files meanwhile gets all of the old one.
func (x *XCAT) Carry(ctx context.Context, server string, c Cargo) error {
	files, _, err := c.Files()
	if err != nil {
		return err
	}
	for _, name := range loaded(c.Image) { // Nodes would get a kernel without its modules.
		if st, err := os.Stat(filepath.Join(c.RootImgDir, name)); err == nil && !c.Packed.At.IsZero() && st.ModTime().After(c.Packed.At) {
			return reason.New(reason.NewKernel, c.Name)
		}
	}
	made, err := x.copyTo(ctx, server, c, files)
	if err == nil {
		var other string
		if other, err = x.differs(ctx, server, made); err == nil && other != "" {
			// rsync goes by the size and the time of a file, and a disk can have lost some of
			// it. Now it copies all of them, whatever they are like.
			if _, err = x.copyTo(ctx, server, c, files, "--ignore-times"); err == nil {
				if other, err = x.differs(ctx, server, made); err == nil && other != "" {
					err = fmt.Errorf("%s is not what it is here", other)
				}
			}
		}
	}
	if err != nil {
		return reason.New(reason.NotCarried, server+": "+err.Error())
	}
	return nil
}

// pair is a file here and its copy on a service node.
type pair struct{ here, there string }

// copyTo has rsync copy the files of an osimage, and returns which these are.
func (x *XCAT) copyTo(ctx context.Context, server string, c Cargo, files []string, how ...string) ([]pair, error) {
	var made []pair
	if c.Install {
		// The names are given without a "/", from "/" on. Folders on the way there that are
		// missing are made, and those that exist stay as they are.
		names := strings.ReplaceAll(strings.Join(files, "\n"), "\n/", "\n")[1:] + "\n"
		if err := x.sync(ctx, names, append(how, "-aL", "--no-implied-dirs", "--files-from=-", "/", server+":/")...); err != nil {
			return nil, err
		}
		for _, f := range files {
			made = append(made, pair{f, f})
		}
		if c.Scripts != "" { // As the manual of xCAT has it. One that is newer there stays.
			if _, err := os.Stat(c.Scripts); err == nil {
				if err := x.sync(ctx, "", "-au", c.Scripts+"/", server+":"+c.Scripts+"/"); err != nil {
					return nil, err
				}
			}
		}
	}
	for _, tftp := range c.TFTP {
		dir := copies(tftp, c.Name)
		more := append(slices.Clone(how), "--rsync-path=mkdir -p "+Quote(dir)+" && rsync")
		if err := x.kernels(ctx, c.Image, server+":"+dir+"/", more...); err != nil {
			return nil, err
		}
		for _, name := range loaded(c.Image) {
			made = append(made, pair{filepath.Join(c.RootImgDir, name), filepath.Join(dir, name)})
		}
	}
	return made, nil
}

// kernels copies the kernel and the initrd of an osimage to where nodes load them, which a
// web server has to be able to read.
func (x *XCAT) kernels(ctx context.Context, i cluster.Image, to string, how ...string) error {
	args := append(slices.Clone(how), "-rLp", "--chmod=D755,F644")
	for _, name := range loaded(i) {
		args = append(args, filepath.Join(i.RootImgDir, name))
	}
	return x.sync(ctx, "", append(args, to)...)
}

// Place makes sure that this machine has the kernel of an osimage where nodes load it, also
// when only service nodes have nodes load it: nodeset looks for it on every machine, and says
// that it has failed where there is none. It is not nodeset that copies it, since that would
// write over the kernel on all of them while nodes load it.
func (x *XCAT) Place(ctx context.Context, i cluster.Image, tftp string, packed time.Time) error {
	x.placing.Lock() // Two of them would be in the way of each other.
	defer x.placing.Unlock()
	if x.Loads(tftp, i, packed) == nil {
		return nil
	}
	dir := copies(tftp, i.Name)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	return x.kernels(ctx, i, dir+"/")
}

// differs returns the first copy on a service node that has not what the file here has.
func (x *XCAT) differs(ctx context.Context, server string, made []pair) (string, error) {
	if len(made) == 0 {
		return "", nil
	}
	there := make([]string, len(made))
	for i, m := range made {
		there[i] = Quote(m.there)
	}
	limit := strconv.Itoa(int(summing.Seconds()))
	said, silent := x.dsh(ctx, []string{server}, "timeout "+limit+" sha256sum "+strings.Join(there, " "), summing+10*time.Second)
	if len(said[server]) == 0 {
		return "", silent(server)
	}
	sums := map[string]string{}
	for _, l := range said[server] {
		if sum, path, ok := strings.Cut(l, "  "); ok {
			sums[path] = sum
		}
	}
	for _, m := range made {
		sum, err := x.sum(ctx, m.here)
		if err != nil {
			return "", err
		}
		if sums[m.there] != sum {
			return m.there, nil
		}
	}
	return "", nil
}

// sync runs rsync. What it writes gets its name when all of it is there.
func (x *XCAT) sync(ctx context.Context, stdin string, args ...string) error {
	line := append([]string{"rsync", "--delay-updates", "-e", strings.TrimSpace("ssh " + strings.TrimSpace(x.SSHOptions+" "+sshOptions))}, args...)
	r, err := x.Run.Run(ctx, run.Cmd{Args: line, Env: x.Env, Stdin: stdin, Timeout: carrying, Also: x.Also})
	if err == nil {
		return nil
	}
	if ctx.Err() == nil {
		for l := range strings.Lines(r.Stderr) { // The first one says what went wrong, and the rest what came of it.
			if l = strings.TrimSpace(l); l != "" && !strings.HasPrefix(l, "Warning: ") {
				return errors.New(l)
			}
		}
	}
	return err
}

// sums has the hashes of files, by their name, size and time: several service nodes get the
// same ones.
type sums struct {
	mu  sync.Mutex
	all map[string]string
}

func (x *XCAT) sum(ctx context.Context, path string) (string, error) {
	x.sums.mu.Lock() // One after the other: they are on one disk.
	defer x.sums.mu.Unlock()
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer func() { _ = f.Close() }()
	st, err := f.Stat()
	if err != nil {
		return "", err
	}
	key := fmt.Sprintf("%s %d %d", path, st.Size(), st.ModTime().UnixNano())
	if s, ok := x.sums.all[key]; ok {
		return s, nil
	}
	h := sha256.New()
	for {
		if ctx.Err() != nil {
			return "", ctx.Err()
		}
		if _, err := io.CopyN(h, f, 64<<20); errors.Is(err, io.EOF) {
			break
		} else if err != nil {
			return "", err
		}
	}
	if x.sums.all == nil {
		x.sums.all = map[string]string{}
	}
	x.sums.all[key] = hex.EncodeToString(h.Sum(nil))
	return x.sums.all[key], nil
}
