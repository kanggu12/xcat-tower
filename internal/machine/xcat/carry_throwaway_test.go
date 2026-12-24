//go:build linux && throwaway

package xcat

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/kanggu12/xcat-tower/internal/core/cluster"
	"github.com/kanggu12/xcat-tower/internal/machine/run"
	"github.com/kanggu12/xcat-tower/internal/testutil/throwaway"
)

func TestMain(m *testing.M) { throwaway.Main(m) }

// ssh stands for the real one: a machine is a folder of this one, and what it is told gets
// that before every path.
const ssh = `#!/bin/sh
while [ "$1" = -o ]; do shift 2; done
host=$1; shift
[ -d "ROOT/$host" ] || { echo "ssh: connect to host $host port 22: No route to host" >&2; exit 255; }
[ ! -e "ROOT/$host.slow" ] || sleep 5
exec sh -c "$(printf '%s' "$*" | sed "s# /# ROOT/$host/#g; s#'/#'ROOT/$host/#g")"
`

// far runs programs as they are, and xdsh by that ssh.
type far struct {
	run.Local
	root  string
	lines []string // The arguments of each rsync.
	cut   bool     // The last line of an answer gets lost.
}

func (f *far) Run(ctx context.Context, c run.Cmd) (run.Result, error) {
	if filepath.Base(c.Args[0]) != "xdsh" {
		f.lines = append(f.lines, strings.Join(c.Args, " "))
		return f.Local.Run(ctx, c)
	}
	host := c.Args[1]
	r, err := f.Local.Run(ctx, run.Cmd{Args: []string{filepath.Join(f.root, "bin/ssh"), host, c.Args[len(c.Args)-1]}, Timeout: time.Minute})
	var b strings.Builder
	for l := range strings.Lines(r.Stdout) {
		b.WriteString(host + ": " + strings.ReplaceAll(l, filepath.Join(f.root, host), ""))
	}
	if r.Stderr != "" {
		r.Stderr = "[mn]: " + host + ": " + r.Stderr
	}
	r.Stdout = b.String()
	if f.cut {
		r.Stdout = r.Stdout[:strings.LastIndex(strings.TrimSuffix(r.Stdout, "\n"), "\n")+1]
	}
	return r, err
}

// carrier is an osimage in a folder like that of xCAT, and service nodes without anything.
func carrier(t *testing.T, servers ...string) (*XCAT, *far, Cargo, func(server, path string) string) {
	t.Helper()
	root := t.TempDir()
	write(t, filepath.Join(root, "bin/ssh"), strings.ReplaceAll(ssh, "ROOT", root))
	if err := os.Chmod(filepath.Join(root, "bin/ssh"), 0o755); err != nil {
		t.Fatal(err)
	}
	for _, s := range servers {
		if err := os.Mkdir(filepath.Join(root, s), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	dir := filepath.Join(root, "install/netboot/r9/x86_64/it's one")
	old := time.Now().Add(-time.Hour)
	for name, text := range map[string]string{"kernel": "a kernel", "initrd-stateless.gz": "an initrd", "initrd-stateless.gz.rootimgcheck": "check", "rootimg.cpio.gz": strings.Repeat("image", 100_000),
		"rootimg.cpio.gz.sha256": "sum", "initrd-statelite.gz": "of another kind", "rootimg/etc/hostname": "x"} {
		write(t, filepath.Join(dir, name), text)
		touch(t, old, dir, name)
	}
	if err := os.Chmod(filepath.Join(dir, "initrd-stateless.gz"), 0o600); err != nil { // As genimage does it.
		t.Fatal(err)
	}
	f := &far{root: root}
	x := &XCAT{Root: "/opt/xcat", Run: f, Env: []string{"PATH=" + filepath.Join(root, "bin") + ":/usr/bin:/bin"}, SSHOptions: "-o Port=22"}
	c := Cargo{Image: cluster.Image{Name: "r9 one", Provmethod: "netboot", RootImgDir: dir}, Install: true, TFTP: []string{filepath.Join(root, "tftpboot")},
		Packed: Packed{File: filepath.Join(dir, "rootimg.cpio.gz"), At: old.Add(time.Second)}, Scripts: filepath.Join(root, "install/postscripts")}
	return x, f, c, func(server, path string) string { return filepath.Join(root, server, path) }
}

func text(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Error(err)
	}
	return string(b)
}

func TestCarry(t *testing.T) {
	x, f, c, on := carrier(t, "sn1")
	copied := filepath.Join(c.TFTP[0], "xcat/osimage/r9 one")
	// What is there already: another image, the folder with rights of its own, and scripts.
	write(t, on("sn1", filepath.Join(c.RootImgDir, "../other/kernel")), "other")
	if err := os.Chmod(on("sn1", filepath.Join(c.RootImgDir, "../..")), 0o711); err != nil {
		t.Fatal(err)
	}
	write(t, filepath.Join(c.Scripts, "syslog"), "new")
	write(t, filepath.Join(c.Scripts, "mounts"), "as it is here")
	touch(t, time.Now().Add(-time.Hour), c.Scripts, "mounts")
	write(t, on("sn1", filepath.Join(c.Scripts, "syslog")), "old")
	touch(t, time.Now().Add(-time.Hour), on("sn1", c.Scripts), "syslog")
	write(t, on("sn1", filepath.Join(c.Scripts, "mounts")), "as it is there")
	write(t, on("sn1", filepath.Join(c.Scripts, "own")), "own")

	errand := Errand{Server: "sn1", Images: []Load{{Image: c.Image, Packed: c.Packed, TFTP: c.TFTP[0]}}}
	by := LoadedBy{c.TFTP[0], c.Name}
	if s := x.Served(t.Context(), errand); s.Why != nil || s.Loads[by] == nil || s.Loads[by].Error() != "server-lacks: sn1" {
		t.Fatalf("before: %+v", s)
	}
	if err := x.Carry(t.Context(), "sn1", c); err != nil {
		t.Fatal(err)
	}
	if s := x.Served(t.Context(), errand); s.Why != nil || s.Loads[by] != nil {
		t.Errorf("after: %+v", s)
	}
	for _, name := range []string{"kernel", "initrd-stateless.gz", "initrd-stateless.gz.rootimgcheck", "rootimg.cpio.gz", "rootimg.cpio.gz.sha256"} {
		if text(t, on("sn1", filepath.Join(c.RootImgDir, name))) != text(t, filepath.Join(c.RootImgDir, name)) {
			t.Errorf("%s is another one", name)
		}
	}
	for _, name := range []string{"kernel", "initrd-stateless.gz"} { // The web server has to be able to read them.
		if st, err := os.Stat(on("sn1", filepath.Join(copied, name))); err != nil || st.Mode().Perm() != 0o644 || text(t, on("sn1", filepath.Join(copied, name))) != text(t, filepath.Join(c.RootImgDir, name)) {
			t.Errorf("%s for the nodes: %v, %v", name, st, err)
		}
	}
	var all []string
	for _, dir := range []string{c.RootImgDir, copied, c.Scripts} {
		found, err := os.ReadDir(on("sn1", dir))
		if err != nil {
			t.Fatal(err)
		}
		for _, e := range found {
			all = append(all, e.Name())
		}
	}
	if want := []string{"initrd-stateless.gz", "initrd-stateless.gz.rootimgcheck", "kernel", "rootimg.cpio.gz", "rootimg.cpio.gz.sha256", "initrd-stateless.gz", "kernel", "mounts", "own", "syslog"}; !slices.Equal(all, want) {
		t.Errorf("there is\n%v, want\n%v", all, want)
	}
	if got := text(t, on("sn1", filepath.Join(c.Scripts, "syslog"))) + ", " + text(t, on("sn1", filepath.Join(c.Scripts, "mounts"))); got != "new, as it is there" {
		t.Errorf("scripts: %s", got)
	}
	if st, err := os.Stat(on("sn1", filepath.Join(c.RootImgDir, "../.."))); err != nil || st.Mode().Perm() != 0o711 {
		t.Errorf("the folder on the way: %v, %v", st, err)
	}
	for _, l := range f.lines {
		if !strings.Contains(l, "ssh -o Port=22 -o ConnectTimeout=5") {
			t.Errorf("without the options of the site: %s", l)
		}
	}
}

// A node that loads the image while another one comes gets all of the one that it began with.
func TestCarryWhileANodeLoads(t *testing.T) {
	x, _, c, on := carrier(t, "sn1")
	if err := x.Carry(t.Context(), "sn1", c); err != nil {
		t.Fatal(err)
	}
	var open []*os.File
	var was []string
	for _, path := range []string{c.Packed.File, filepath.Join(c.TFTP[0], "xcat/osimage/r9 one/kernel")} {
		f, err := os.Open(on("sn1", path))
		if err != nil {
			t.Fatal(err)
		}
		defer f.Close()
		open, was = append(open, f), append(was, text(t, on("sn1", path)))
	}
	write(t, filepath.Join(c.RootImgDir, "kernel"), "another kernel")
	write(t, c.Packed.File, strings.Repeat("other", 120_000))
	c.Packed.At = time.Now().Add(time.Second)
	if err := x.Carry(t.Context(), "sn1", c); err != nil {
		t.Fatal(err)
	}
	for i, f := range open {
		if got, err := io.ReadAll(f); err != nil || string(got) != was[i] {
			t.Errorf("%s changed under a node that loads it: %v", f.Name(), err)
		}
	}
	if got := text(t, on("sn1", filepath.Join(c.TFTP[0], "xcat/osimage/r9 one/kernel"))); got != "another kernel" {
		t.Errorf("the kernel is %q", got)
	}
}

// The file there has the size and the time of the one here, and something else in it.
func TestCarryMendsWhatADiskHasLost(t *testing.T) {
	x, f, c, on := carrier(t, "sn1")
	if err := x.Carry(t.Context(), "sn1", c); err != nil {
		t.Fatal(err)
	}
	st, err := os.Stat(c.Packed.File)
	if err != nil {
		t.Fatal(err)
	}
	broken := on("sn1", c.Packed.File)
	if err := os.WriteFile(broken, bytes.Repeat([]byte("imagf"), 100_000), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(broken, st.ModTime(), st.ModTime()); err != nil {
		t.Fatal(err)
	}
	f.lines = nil
	if err := x.Carry(t.Context(), "sn1", c); err != nil || text(t, broken) != text(t, c.Packed.File) {
		t.Errorf("%v, and it is as here: %v", err, text(t, broken) == text(t, c.Packed.File))
	}
	if again := slices.ContainsFunc(f.lines, func(l string) bool { return strings.Contains(l, "--ignore-times") }); !again {
		t.Errorf("ran\n%s", strings.Join(f.lines, "\n"))
	}
}

func TestCarryFails(t *testing.T) {
	x, f, c, on := carrier(t, "sn1")
	if err := x.Carry(t.Context(), "sn9", c); err == nil || err.Error() != "not-carried: sn9: ssh: connect to host sn9 port 22: No route to host" {
		t.Errorf("got %v", err)
	}
	// It is stopped on its way, and nothing has the name of a whole file.
	write(t, filepath.Join(f.root, "sn1.slow"), "")
	ctx, stop := context.WithTimeout(t.Context(), time.Second)
	defer stop()
	if err := x.Carry(ctx, "sn1", c); err == nil {
		t.Error("no error")
	}
	if _, err := os.Stat(on("sn1", c.Packed.File)); err == nil {
		t.Error("there is a file")
	}
	// The kernel was made again after the image was packed: they do not belong together.
	write(t, filepath.Join(c.RootImgDir, "kernel"), "newer")
	if err := x.Carry(t.Context(), "sn1", c); err == nil || err.Error() != "new-kernel: r9 one" {
		t.Errorf("got %v", err)
	}
	if err := os.Remove(filepath.Join(c.RootImgDir, "initrd-stateless.gz")); err != nil {
		t.Fatal(err)
	}
	if err := x.Carry(t.Context(), "sn1", c); err == nil || err.Error() != "no-kernel: r9 one" {
		t.Errorf("got %v", err)
	}
}

// This machine has none of its nodes load it, and nodeset looks for it all the same.
func TestPlace(t *testing.T) {
	x, f, c, _ := carrier(t)
	for range 2 {
		if err := x.Place(t.Context(), c.Image, c.TFTP[0], c.Packed.At); err != nil {
			t.Fatal(err)
		}
	}
	if err := x.Loads(c.TFTP[0], c.Image, c.Packed.At); err != nil || len(f.lines) != 1 {
		t.Errorf("%v, ran\n%s", err, strings.Join(f.lines, "\n"))
	}
	if st, err := os.Stat(filepath.Join(c.TFTP[0], "xcat/osimage/r9 one/initrd-stateless.gz")); err != nil || st.Mode().Perm() != 0o644 {
		t.Errorf("%v, %v", st, err)
	}
}

// Only the boot files are its own.
func TestCarryOnlyKernels(t *testing.T) {
	x, f, c, on := carrier(t, "sn1")
	c.Install = false
	if err := x.Carry(t.Context(), "sn1", c); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(on("sn1", c.RootImgDir)); err == nil || len(f.lines) != 1 {
		t.Errorf("%v, ran\n%s", err, strings.Join(f.lines, "\n"))
	}
	c.TFTP, f.lines = nil, nil
	if err := x.Carry(t.Context(), "sn1", c); err != nil || len(f.lines) > 0 {
		t.Errorf("nothing to do: %v, %s", err, fmt.Sprint(f.lines))
	}
}
