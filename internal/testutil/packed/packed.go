// Package packed makes for tests what packimage makes of the folder of an image.
package packed

import (
	"compress/gzip"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
)

// Write packs a folder into a file as "find . | cpio -H newc -o | gzip" does, less the paths
// that are to be left out.
func Write(file, folder string, out ...string) (err error) {
	f, err := os.Create(file)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, f.Close()) }()
	z := gzip.NewWriter(f)
	leave := map[string]bool{}
	for _, name := range out {
		leave[name] = true
	}
	err = filepath.WalkDir(folder, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(folder, path)
		if err != nil || leave[rel] {
			return err
		}
		var text []byte
		if d.Type().IsRegular() {
			if text, err = os.ReadFile(path); err != nil {
				return err
			}
		}
		return entry(z, rel, text)
	})
	return errors.Join(err, entry(z, "TRAILER!!!", nil), z.Close())
}

// entry writes the head of one file, its name and what is in it. Only the sizes in the head
// are right: the other numbers say whose it is, and when it was changed.
func entry(w io.Writer, name string, text []byte) error {
	_, err := fmt.Fprintf(w, "070701%048X%08X%032X%08X%08X%s\x00", 0, len(text), 0, len(name)+1, 0, name)
	return errors.Join(err, fill(w, 110+len(name)+1), write(w, text), fill(w, len(text)))
}

func write(w io.Writer, b []byte) error {
	_, err := w.Write(b)
	return err
}

// fill has the next thing begin at a multiple of 4.
func fill(w io.Writer, n int) error { return write(w, make([]byte, (4-n%4)%4)) }
