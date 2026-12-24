//go:build linux

package disk

import (
	"context"
	"errors"
	"io/fs"
	"path/filepath"
	"slices"

	"golang.org/x/sys/unix"
)

// programs are the folders that programs with privileges of their own are in.
var programs = []string{"usr/bin", "usr/sbin", "usr/libexec", "usr/local/bin", "usr/local/sbin"}

// Capable returns the files of an image that have capabilities, as "/usr/bin/newuidmap":
// each does something that otherwise only root may do.
func Capable(ctx context.Context, root string) ([]string, error) {
	var all []string
	for _, dir := range programs {
		err := filepath.WalkDir(filepath.Join(root, dir), func(p string, d fs.DirEntry, err error) error {
			switch {
			case errors.Is(err, fs.ErrNotExist):
				return nil
			case err != nil:
				return err
			case ctx.Err() != nil:
				return ctx.Err()
			case !d.Type().IsRegular():
				return nil
			}
			// The names of all that a file has beside its text are one call. Most have none.
			names := make([]byte, 4096)
			n, err := unix.Llistxattr(p, names)
			if err != nil || !slices.Contains(split(names[:n]), "security.capability") {
				return nil //nolint:nilerr // Without an answer it is not known to have one.
			}
			inside, err := filepath.Rel(root, p)
			if err == nil {
				all = append(all, "/"+inside)
			}
			return err
		})
		if err != nil {
			return nil, err
		}
	}
	return all, nil
}

// split cuts names with a zero after each.
func split(b []byte) []string {
	var all []string
	for len(b) > 0 {
		i := slices.Index(b, 0)
		if i < 0 {
			break
		}
		all, b = append(all, string(b[:i])), b[i+1:]
	}
	return all
}
