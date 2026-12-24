//go:build linux

package disk

import (
	"context"
	"encoding/binary"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/kanggu12/xcat-tower/internal/machine/run"
)

func write(t *testing.T, path, text string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(text), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestMake(t *testing.T) {
	dir := t.TempDir()
	at := filepath.Join(dir, "netboot", "os", "i.1")
	made, err := Make(at)
	if err != nil || made.Dev == 0 || made.Ino == 0 {
		t.Fatalf("got %+v, %v", made, err)
	}
	if again, err := Know(at); err != nil || !again.Same(made) || again.Dev != made.Dev {
		t.Errorf("got %+v, %v", again, err)
	}
	if info, err := os.Stat(at); err != nil || info.Mode().Perm() != 0o755 {
		t.Errorf("got %v, %v", info, err)
	}
	// What is there already belongs to somebody.
	if _, err := Make(at); !errors.Is(err, fs.ErrExist) {
		t.Errorf("made twice: %v", err)
	}
	if err := os.Symlink(at, filepath.Join(dir, "link")); err != nil {
		t.Fatal(err)
	}
	if _, err := Know(filepath.Join(dir, "link")); err == nil {
		t.Error("a link was taken for the folder")
	}
}

func TestSize(t *testing.T) {
	dir := t.TempDir()
	write(t, filepath.Join(dir, "a", "file"), strings.Repeat("x", 1<<20))
	before, err := Size(t.Context(), dir)
	if err != nil || before < 1<<20 || before > 1<<20+1<<16 {
		t.Fatalf("got %d, %v", before, err)
	}
	if err := os.Link(filepath.Join(dir, "a", "file"), filepath.Join(dir, "a", "again")); err != nil {
		t.Fatal(err)
	}
	if after, err := Size(t.Context(), dir); err != nil || after != before {
		t.Errorf("a second name for a file: got %d, %v", after, err)
	}
	if _, err := Size(t.Context(), filepath.Join(dir, "none")); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("got %v", err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := Size(ctx, dir); !errors.Is(err, context.Canceled) {
		t.Errorf("got %v", err)
	}
}

func TestSum(t *testing.T) {
	name := filepath.Join(t.TempDir(), "kernel")
	write(t, name, "abc")
	f, err := Sum(t.Context(), name)
	if err != nil || f.Name != "kernel" || f.Size != 3 || f.Sum != "ba7816bf8f01cfea414140de5dae2223b00361a396177a9cb410ff61f20015ad" {
		t.Errorf("got %+v, %v", f, err)
	}
}

func TestKernel(t *testing.T) {
	dir := t.TempDir()
	if got := Kernel(dir); got != "" {
		t.Errorf("an empty folder: got %q", got)
	}
	write(t, filepath.Join(dir, "rootimg", "lib", "modules", "6.1.0-ppc64le", "x"), "")
	write(t, filepath.Join(dir, "kernel"), "\x7fELF")
	if got := Kernel(dir); got != "6.1.0-ppc64le" {
		t.Errorf("by its modules: got %q", got)
	}
	head := make([]byte, 0x4000)
	copy(head[0x202:], "HdrS")
	binary.LittleEndian.PutUint16(head[0x20e:], 0x3000)
	copy(head[0x3200:], "5.14.0-1.el9.x86_64 (builder@example) #1 SMP\x00")
	write(t, filepath.Join(dir, "kernel"), string(head))
	if got := Kernel(dir); got != "5.14.0-1.el9.x86_64" {
		t.Errorf("by its own word: got %q", got)
	}
}

func TestLists(t *testing.T) {
	dir := t.TempDir()
	list, more, third := filepath.Join(dir, "a.pkglist"), filepath.Join(dir, "more", "b.pkglist"), filepath.Join(dir, "more", "c.pkglist")
	write(t, list, "bash\n#INCLUDE:"+more+"#\n")
	write(t, more, "vim\n#INCLUDE:c.pkglist#\n#INCLUDE:"+list+"#\n") // It includes the first one again.
	write(t, third, "nano\n")
	got := Lists(map[string]string{"pkglist": list, "exlist": filepath.Join(dir, "none"), "postinstall": "", "pkgdir": dir})
	if len(got) != 4 || got[list] == "" || got[more] == "" || got[third] != "nano\n" || !strings.Contains(got[filepath.Join(dir, "none")], "no such file") {
		t.Errorf("got %q", got)
	}
}

// says answers with what a test wrote.
type says struct {
	text string
	ran  []string
}

func (s *says) Run(_ context.Context, c run.Cmd) (run.Result, error) {
	s.ran = c.Args
	return run.Result{Stdout: s.text}, nil
}

func TestPackages(t *testing.T) {
	root := t.TempDir()
	r := &says{text: "vim 2:9.1-1 x86_64\ngpg-pubkey 5a6340b3-6229229e (none)\nacl 2.4.0-2.el9 x86_64\nkernel 1-1 x86_64\nkernel 1-2 x86_64\n"}
	got, err := Packages(t.Context(), r, root)
	if want := []string{"acl 2.4.0-2.el9 x86_64", "kernel 1-1 x86_64", "kernel 1-2 x86_64", "vim 2:9.1-1 x86_64"}; err != nil || !reflect.DeepEqual(got, want) {
		t.Errorf("got %q, %v", got, err)
	}
	if r.ran[0] != "chroot" || r.ran[1] != root || r.ran[2] != "rpm" {
		t.Errorf("ran %q", r.ran)
	}
	write(t, filepath.Join(root, "var", "lib", "dpkg", "status"), "")
	if _, err := Packages(t.Context(), r, root); err != nil || r.ran[2] != "dpkg-query" {
		t.Errorf("ran %q, %v", r.ran, err)
	}
}
