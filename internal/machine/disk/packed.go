//go:build linux

package disk

import (
	"bufio"
	"compress/gzip"
	"context"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"
)

// Listed is what packimage makes when nobody tells it otherwise, and what can be listed here.
const Listed = "rootimg.cpio.gz"

// Packed lists what is in such a file. The paths are from the root of the image, without a
// slash at the start.
func Packed(ctx context.Context, name string) (map[string]bool, error) {
	f, err := os.Open(name)
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }()
	z, err := gzip.NewReader(bufio.NewReaderSize(f, 1<<20))
	if err != nil {
		return nil, fmt.Errorf("%s: %w", name, err)
	}
	all := map[string]bool{}
	r := bufio.NewReaderSize(z, 1<<20)
	for head := make([]byte, 110); ; {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		// Each entry has a head of numbers with 8 digits, its name, and what is in it. Both of
		// these are filled up to a multiple of 4.
		if _, err := io.ReadFull(r, head); err != nil {
			return nil, fmt.Errorf("%s ends in the middle: %w", name, err)
		}
		if magic := string(head[:6]); magic != "070701" && magic != "070702" {
			return nil, fmt.Errorf("%s is no archive of cpio's", name)
		}
		size, err1 := strconv.ParseUint(string(head[54:62]), 16, 32)
		length, err2 := strconv.ParseUint(string(head[94:102]), 16, 16)
		if err1 != nil || err2 != nil || length == 0 {
			return nil, fmt.Errorf("%s is no archive of cpio's", name)
		}
		text := make([]byte, length+up(110+length))
		if _, err := io.ReadFull(r, text); err != nil {
			return nil, fmt.Errorf("%s ends in the middle: %w", name, err)
		}
		entry := string(text[:length-1]) // It ends with a zero.
		if entry == "TRAILER!!!" {
			return all, nil
		}
		all[path.Clean(entry)] = true
		if _, err := io.CopyN(io.Discard, r, int64(size+up(size))); err != nil {
			return nil, fmt.Errorf("%s ends in the middle: %w", name, err)
		}
	}
}

// up is how much is missing to a multiple of 4.
func up(n uint64) uint64 { return (4 - n%4) % 4 }

// Lacks tells how many files of a folder are not in what was packed from it, and one of them.
// out are those that are left out on purpose. What was changed after the file was there, which
// was at some time, is not in it either.
func Lacks(ctx context.Context, rootimg string, packed map[string]bool, out func(string) bool, at time.Time) (n int, one string, err error) {
	own, err := Know(rootimg)
	if err != nil {
		return 0, "", err
	}
	dir := false
	err = filepath.WalkDir(rootimg, func(name string, d fs.DirEntry, err error) error {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(rootimg, name)
		if err != nil {
			return err
		}
		if d.IsDir() {
			info, err := d.Info()
			if err != nil {
				return err
			}
			if uint64(info.Sys().(*syscall.Stat_t).Dev) != own.Dev { //nolint:unconvert // Another type on other machines.
				return fs.SkipDir // find stays on the disk.
			}
		}
		// A list has one path in each line, so one with a line in it cannot be packed.
		if packed[rel] || !d.IsDir() && !d.Type().IsRegular() && d.Type() != fs.ModeSymlink || strings.Contains(rel, "\n") || out(rel) {
			return nil
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		st := info.Sys().(*syscall.Stat_t)
		if time.Unix(st.Ctim.Sec, st.Ctim.Nsec).After(at) { //nolint:unconvert // As above.
			return nil
		}
		if n++; one == "" || dir && !d.IsDir() { // A file says more than the folder that it is in.
			one, dir = rel, d.IsDir()
		}
		return nil
	})
	return n, one, err
}
