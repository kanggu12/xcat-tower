//go:build linux

package disk

import (
	"context"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/kanggu12/xcat-tower/internal/core/image"
	"github.com/kanggu12/xcat-tower/internal/core/nodes"
)

// Installed finds the kernels in an image, each with the SHA-256 of the list of its
// modules. One without its file or its modules is none.
func Installed(ctx context.Context, root string) (image.Installed, error) {
	all := image.Installed{Modules: map[string]string{}}
	in, err := os.OpenRoot(root)
	if err != nil {
		return all, err
	}
	defer func() { _ = in.Close() }()
	entries, err := fs.ReadDir(in.FS(), "usr/lib/modules")
	at := "usr/lib/modules"
	if err != nil {
		at = "lib/modules" // As systems have it that keep / and /usr apart.
		if entries, err = fs.ReadDir(in.FS(), at); err != nil {
			return all, err
		}
	}
	for _, e := range entries {
		v := e.Name()
		there := false
		for _, name := range []string{"boot/vmlinuz-" + v, "boot/vmlinux-" + v, "boot/image-" + v, at + "/" + v + "/vmlinuz"} {
			if _, err := in.Stat(name); err == nil {
				there = true
			}
		}
		if _, err := in.Stat(at + "/" + v + "/modules.dep"); err != nil || !there {
			continue
		}
		f, err := Sum(ctx, filepath.Join(root, at, v, "modules.dep"))
		if err != nil {
			return all, err
		}
		all.Versions, all.Modules[v] = append(all.Versions, v), f.Sum
	}
	slices.SortFunc(all.Versions, func(a, b string) int { return nodes.Compare(b, a) }) // Not as text: 503 is after 70.
	return all, nil
}

// Repos finds the folders with packages below others, as genimage does. A URL is one
// itself.
func Repos(ctx context.Context, places []string) []string {
	var all []string
	for _, p := range places {
		if strings.Contains(p, "://") {
			all = append(all, p)
			continue
		}
		if !filepath.IsAbs(p) {
			continue
		}
		p, err := filepath.EvalSymlinks(p) // /install/rocky9 is often a link to the newest one.
		if err != nil {
			continue
		}
		_ = filepath.WalkDir(p, func(path string, d fs.DirEntry, err error) error {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			if err != nil || !d.IsDir() {
				return nil //nolint:nilerr // What cannot be read has no packages to give.
			}
			if _, err := os.Stat(filepath.Join(path, "repodata", "repomd.xml")); err == nil {
				all = append(all, path)
				return fs.SkipDir
			}
			if strings.Count(strings.TrimPrefix(path, p), "/") >= 4 {
				return fs.SkipDir
			}
			return nil
		})
	}
	return all
}
