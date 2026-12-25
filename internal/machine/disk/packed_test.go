//go:build linux

package disk

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/kanggu12/xcat-tower/internal/core/image"
	"github.com/kanggu12/xcat-tower/internal/testutil/packed"
)

func TestWhatWasPacked(t *testing.T) {
	dir := t.TempDir()
	root, file := filepath.Join(dir, "rootimg"), filepath.Join(dir, Listed)
	for name, text := range map[string]string{"bin/sh": "#", "boot/vmlinuz": "kernel", "etc/passwd": "root", "etc/hosts": "", "usr/lib/libc.so.6": strings.Repeat("x", 5000)} {
		if err := os.MkdirAll(filepath.Dir(filepath.Join(root, name)), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(root, name), []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Symlink("bin", filepath.Join(root, "sbin")); err != nil {
		t.Fatal(err)
	}
	// It is of no use to anybody after a start, so nobody packs it.
	if err := syscall.Mkfifo(filepath.Join(root, "pipe"), 0o644); err != nil {
		t.Fatal(err)
	}
	out := image.Exlist("./boot*\n").Out
	lacks := func(at time.Time, left ...string) (int, string) {
		t.Helper()
		if err := packed.Write(file, root, append(left, "boot", "boot/vmlinuz", "pipe")...); err != nil {
			t.Fatal(err)
		}
		in, err := Packed(t.Context(), file)
		if err != nil {
			t.Fatal(err)
		}
		n, one, err := Lacks(t.Context(), root, in, out, at)
		if err != nil {
			t.Fatal(err)
		}
		return n, one
	}
	later := time.Now().Add(time.Hour)
	if n, one := lacks(later); n != 0 {
		t.Errorf("lacks %d, %s", n, one)
	}
	if n, one := lacks(later, "usr", "usr/lib", "usr/lib/libc.so.6"); n != 3 || one != "usr/lib/libc.so.6" {
		t.Errorf("lacks %d, %s", n, one)
	}
	// What came after it was packed is no fault of packimage's.
	if n, one := lacks(time.Now().Add(-time.Hour), "sbin"); n != 0 {
		t.Errorf("lacks %d, %s", n, one)
	}
	whole, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	for what, text := range map[string][]byte{"half": whole[:len(whole)/2], "nothing": nil, "something else": []byte("packed")} {
		if err := os.WriteFile(file, text, 0o644); err != nil {
			t.Fatal(err)
		}
		if in, err := Packed(t.Context(), file); err == nil {
			t.Errorf("%s: %v", what, slices.Collect(func(yield func(string) bool) {
				for name := range in {
					yield(name)
				}
			}))
		}
	}
}
