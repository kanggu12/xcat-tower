//go:build linux

// Package disk reads what the files of an image are. It writes only the folder that
// an image is to be made in.
package disk

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"time"

	"golang.org/x/sys/unix"

	"github.com/kanggu12/xcat-tower/internal/core/image"
	"github.com/kanggu12/xcat-tower/internal/core/reason"
	"github.com/kanggu12/xcat-tower/internal/machine/run"
)

// Make makes a folder that was not there.
// Only the last part of the path has to be new.
func Make(folder string) (image.Ident, error) {
	if err := os.MkdirAll(filepath.Dir(folder), 0o755); err != nil {
		return image.Ident{}, err
	}
	if err := os.Mkdir(folder, 0o755); err != nil {
		return image.Ident{}, err
	}
	// The web server has to get in, whatever the umask of who asked for the image.
	if err := os.Chmod(folder, 0o755); err != nil {
		return image.Ident{}, err
	}
	return Know(folder)
}

// Know returns what the system knows a folder by. A link to one is not that folder.
func Know(folder string) (image.Ident, error) {
	info, err := os.Lstat(folder)
	if err != nil {
		return image.Ident{}, err
	}
	if !info.IsDir() {
		return image.Ident{}, reason.New(reason.NoRealFolder, folder)
	}
	return ident(folder)
}

// ident is what the system knows anything by that has a name.
func ident(path string) (image.Ident, error) {
	var st unix.Statx_t
	if err := unix.Statx(unix.AT_FDCWD, path, unix.AT_SYMLINK_NOFOLLOW, unix.STATX_INO|unix.STATX_BTIME, &st); err != nil {
		return image.Ident{}, &fs.PathError{Op: "statx", Path: path, Err: err}
	}
	i := image.Ident{Dev: unix.Mkdev(st.Dev_major, st.Dev_minor), Ino: st.Ino}
	if st.Mask&unix.STATX_BTIME != 0 {
		i.Born = time.Unix(st.Btime.Sec, int64(st.Btime.Nsec)).UTC()
	}
	return i, nil
}

// Size is the room that a folder takes on its disk. What is mounted in it is left out.
func Size(ctx context.Context, folder string) (int64, error) {
	own, err := Know(folder)
	if err != nil {
		return 0, err
	}
	var all int64
	type file struct{ dev, ino uint64 }
	linked := map[file]bool{} // Files with several names take their room once.
	err = filepath.WalkDir(folder, func(path string, d fs.DirEntry, err error) error {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if errors.Is(err, fs.ErrNotExist) {
			return nil // It went away meanwhile.
		}
		if err != nil {
			return err
		}
		info, err := d.Info()
		if errors.Is(err, fs.ErrNotExist) {
			return nil
		}
		if err != nil {
			return err
		}
		st := info.Sys().(*syscall.Stat_t)
		if uint64(st.Dev) != own.Dev { //nolint:unconvert // As above.
			if d.IsDir() {
				return fs.SkipDir
			}
			return nil
		}
		if st.Nlink > 1 && !d.IsDir() {
			f := file{uint64(st.Dev), st.Ino} //nolint:unconvert // As above.
			if linked[f] {
				return nil
			}
			linked[f] = true
		}
		all += st.Blocks * 512
		return nil
	})
	return all, err
}

// Sum reads a file and returns its size, time and SHA-256.
func Sum(ctx context.Context, path string) (image.File, error) {
	f, err := os.Open(path)
	if err != nil {
		return image.File{}, err
	}
	defer func() { _ = f.Close() }()
	before, err := f.Stat()
	if err != nil {
		return image.File{}, err
	}
	h := sha256.New()
	for buf := make([]byte, 1<<20); ; {
		if ctx.Err() != nil {
			return image.File{}, ctx.Err()
		}
		n, err := f.Read(buf)
		h.Write(buf[:n])
		if err == io.EOF {
			break
		}
		if err != nil {
			return image.File{}, err
		}
	}
	after, err := f.Stat()
	if err != nil {
		return image.File{}, err
	}
	if !after.ModTime().Equal(before.ModTime()) || after.Size() != before.Size() {
		return image.File{}, fmt.Errorf("%s changed while it was read", path)
	}
	return image.File{Name: filepath.Base(path), Size: after.Size(), At: after.ModTime().UTC(), Sum: hex.EncodeToString(h.Sum(nil))}, nil
}

// Kernel is the version of the kernel in an image, or "" when it cannot be told.
func Kernel(folder string) string {
	// The first file of a PC's kernel has its version written in it.
	if f, err := os.Open(filepath.Join(folder, "kernel")); err == nil {
		defer func() { _ = f.Close() }()
		head := make([]byte, 0x8000)
		n, _ := io.ReadFull(f, head)
		if head = head[:n]; n > 0x210 && string(head[0x202:0x206]) == "HdrS" {
			if at := int(binary.LittleEndian.Uint16(head[0x20e:])) + 0x200; at > 0x200 && at < n {
				text, _, _ := bytes.Cut(head[at:], []byte{0})
				version, _, _ := strings.Cut(string(text), " ")
				return version
			}
		}
	}
	// On others the folder of its modules has the version for its name.
	r, err := os.OpenRoot(filepath.Join(folder, "rootimg"))
	if err != nil {
		return ""
	}
	defer func() { _ = r.Close() }()
	for _, at := range []string{"usr/lib/modules", "lib/modules"} {
		if d, err := r.Open(at); err == nil {
			names, _ := d.Readdirnames(-1)
			_ = d.Close()
			if len(names) == 1 {
				return names[0]
			}
		}
	}
	return ""
}

// most is the size of a list of packages or a script that is kept in the records.
const most = 1 << 20

// Lists reads the files that a definition names, such as its list of packages, with
// those that they include. A file that cannot be read has its error for its text: the
// image was made without it, too.
func Lists(attrs map[string]string) map[string]string { return named(attrs, text) }

// Then are those files as they were when an image was made, out of all that its record has.
func Then(attrs, kept map[string]string) map[string]string {
	return named(attrs, func(path string) string { return kept[path] })
}

// text is what is in a list, or why it cannot be read.
func text(path string) string {
	f, err := os.Open(path)
	if err != nil {
		return err.Error()
	}
	all, err := io.ReadAll(io.LimitReader(f, most))
	if err = errors.Join(err, f.Close()); err != nil {
		return err.Error()
	}
	return string(all)
}

// named finds the files that a definition names, and what they include.
func named(attrs map[string]string, text func(path string) string) map[string]string {
	all := map[string]string{}
	var add func(path string, depth int)
	add = func(path string, depth int) {
		if _, ok := all[path]; ok || !filepath.IsAbs(path) || depth > 8 {
			return
		}
		all[path] = text(path)
		for line := range strings.Lines(all[path]) {
			// As the lists of packages have it: #INCLUDE:/a/file#
			if name, ok := strings.CutPrefix(strings.TrimSpace(line), "#INCLUDE:"); ok {
				name = strings.TrimSuffix(name, "#")
				if !filepath.IsAbs(name) {
					name = filepath.Join(filepath.Dir(path), name)
				}
				add(name, depth+1)
			}
		}
	}
	for _, key := range []string{"pkglist", "otherpkglist", "postinstall", "exlist", "synclists"} {
		for _, path := range strings.Split(attrs[key], ",") {
			if path = strings.TrimSpace(path); path != "" {
				add(path, 0)
			}
		}
	}
	return all
}

// Packages lists what is installed in an image, by its own package manager.
func Packages(ctx context.Context, r run.Runner, root string) ([]string, error) {
	in, err := os.OpenRoot(root)
	if err != nil {
		return nil, err
	}
	defer func() { _ = in.Close() }()
	args := []string{"rpm", "-qa", "--qf", `%{NAME} %|EPOCH?{%{EPOCH}:}:{}|%{VERSION}-%{RELEASE} %{ARCH}\n`}
	if _, err := in.Stat("var/lib/dpkg/status"); err == nil {
		args = []string{"dpkg-query", "-W", "-f", `${Package} ${Version} ${Architecture}\n`}
	}
	// chroot, and not --root: the package manager of this machine may be of another
	// version, and not know the files of this one.
	out, err := r.Run(ctx, run.Cmd{
		Args: append([]string{"chroot", root}, args...), Env: []string{"PATH=/usr/sbin:/usr/bin:/sbin:/bin", "LC_ALL=C"},
		Timeout: 5 * time.Minute, Mounts: true,
	})
	if err != nil {
		return nil, err
	}
	all := strings.Split(strings.TrimSpace(out.Stdout), "\n")
	all = slices.DeleteFunc(all, func(p string) bool { return p == "" || strings.HasPrefix(p, "gpg-pubkey ") })
	slices.Sort(all)
	return slices.Compact(all), nil
}
