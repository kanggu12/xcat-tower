//go:build unix

package xcat

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/kanggu12/xcat-tower/internal/core/cluster"
	"github.com/kanggu12/xcat-tower/internal/core/fact"
	"github.com/kanggu12/xcat-tower/internal/core/state"
	"github.com/kanggu12/xcat-tower/internal/machine/run"
)

// Two nodes answered and the third hung.
func TestRunning(t *testing.T) {
	x, f := with(map[string]string{"xdsh": recorded(t, "probe.txt")})
	errors := recorded(t, "probe-errors.txt")
	f.stderr = errors
	f.fails["xdsh"] = &run.Failed{Name: "xdsh", Exit: 1, Stderr: errors}
	before := time.Now()
	got := x.Running(t.Context(), []string{"cn1", "cn2", "cn3"}, nil)
	r, ok := got["cn1"].Get()
	if !ok || r.Image != "rocky9.9-x86_64-netboot-compute" || r.ID != "282c7d8a-b568-4cfd-9330-99ca1b6cbda5" ||
		r.BootID != "9c5155a8-2fd1-4dff-ad57-de40fbdb3bcb" || r.Disk || !strings.HasPrefix(r.Args, "imgurl=http://") {
		t.Errorf("got %+v, %v", r, got["cn1"].Why())
	}
	if up := before.Sub(r.Since); up < 347*time.Second || up > 349*time.Second {
		t.Errorf("it has been up for %s", up)
	}
	if !got["cn2"].Known() {
		t.Errorf("cn2: %v", got["cn2"].Why())
	}
	if got["cn3"].Known() || got["cn3"].Why().Error() != "ssh: Connection timed out" {
		t.Errorf("cn3: %v", got["cn3"].Why())
	}
}

// answered is a whole answer of one node.
func answered(node string) string {
	s := ""
	for l := range strings.Lines("xt-image\nIMAGENAME='i'\nIMAGEUUID='u'\n\nxt-boot\nb-1\nxt-up\n60.00 1.00\nxt-args\nquiet\nxt-root\nrootfs / rootfs rw 0 0\ntmpfs / tmpfs rw 0 0\nxt-end\n") {
		s += node + ": " + l
	}
	return s
}

func TestANodeThatDidNotAnswerInFullIsUnknown(t *testing.T) {
	whole := answered("n1")
	for name, c := range map[string]struct{ out, err, why string }{
		"cut short":               {whole[:len(whole)-14], "", "cut-short"},
		"nothing and no reason":   {"", "", "silent"},
		"no such user":            {"", "[mn1]: n1: Permission denied (publickey).\n", "refused: Permission denied (publickey)."},
		"another node's answer":   {answered("n10"), "", "silent"},
		"its host key is new":     {"", "n1: @ WARNING: REMOTE HOST IDENTIFICATION HAS CHANGED! @\nn1: Host key verification failed.\n", "host-key"},
		"only warnings":           {"", "n1: Warning: Permanently added 'n1' to the list of known hosts.\n", "silent"},
		"an answer of other text": {"n1: Authorized use only\nn1: xt-end\n", "", `unreadable: up "", boot ""`},
	} {
		x, f := with(map[string]string{"xdsh": c.out})
		f.stderr = c.err
		got := x.Running(t.Context(), []string{"n1"}, nil)["n1"]
		if got.Known() || got.Why().Error() != c.why {
			t.Errorf("%s: known %v, %v", name, got.Known(), got.Why())
		}
	}
}

// When xdsh itself did not run, every node without an answer says so.
func TestABrokenXdshIsTheReason(t *testing.T) {
	x, f := with(map[string]string{"xdsh": answered("n1")})
	f.fails["xdsh"] = &run.Failed{Name: "xdsh", Exit: -1, TimedOut: true, Limit: time.Second}
	got := x.Running(t.Context(), []string{"n1", "n2"}, nil)
	if !got["n1"].Known() || got["n2"].Known() || got["n2"].Why().Error() != "xdsh did not finish in 1s" {
		t.Errorf("n1 %v, n2 %v", got["n1"].Why(), got["n2"].Why())
	}
}

func TestManyNodesAreAskedInParts(t *testing.T) {
	x, f := with(map[string]string{"xdsh": ""})
	var names []string
	for i := range 2 * batch {
		names = append(names, fmt.Sprintf("n%d", i))
	}
	heard := 0
	got := x.Running(t.Context(), append(names, "last"), func(m map[string]fact.Of[state.Running]) { heard += len(m) })
	if len(f.calls) != 3 || len(got) != 2*batch+1 || heard != len(got) {
		t.Errorf("%d calls, %d answers, heard %d", len(f.calls), len(got), heard)
	}
}

func TestPower(t *testing.T) {
	x, f := with(map[string]string{"rpower": "n1: on\nn2: off\nn4: operating\n"})
	f.stderr = "n3: [mn01]: Error: ERROR: timeout\n"
	f.fails["rpower"] = &run.Failed{Name: "rpower", Exit: 1}
	got := x.Power(t.Context(), []string{"n1", "n2", "n3", "n4", "n5"}, nil)
	if !fact.Is(got["n1"], true) || !fact.Is(got["n2"], false) {
		t.Errorf("n1 %+v, n2 %+v", got["n1"], got["n2"])
	}
	for _, n := range []string{"n3", "n4", "n5"} {
		if got[n].Known() {
			t.Errorf("%s: got %+v", n, got[n])
		}
	}
}

func TestOnDisk(t *testing.T) {
	for mount, want := range map[string]bool{
		"rootfs / tmpfs rw": false, "tmpfs / tmpfs rw": false, "overlay / overlay rw": false, "10.0.0.1:/nfsroot / nfs ro": false,
		"/dev/loop0 / squashfs ro": false, "/dev/ram0 / ext4 rw": false,
		"/dev/sda3 / xfs rw": true, "/dev/mapper/rl-root / xfs rw": true, "/dev/nvme0n1p2 / ext4 rw": true, "rpool/ROOT / zfs rw": true,
	} {
		f := strings.Fields(mount)
		if got := onDisk(f[0], f[2]); got != want {
			t.Errorf("%s: got %v", mount, got)
		}
	}
}

func TestBootFile(t *testing.T) {
	cn1 := cluster.Node{Name: "cn1", Netboot: "xnba"}
	b := (&XCAT{}).BootFile("testdata/tftpboot", cn1)
	if !fact.Is(b.Image, "rocky9.9-x86_64-netboot-compute") || b.At.IsZero() {
		t.Errorf("got %+v", b)
	}
	if b := (&XCAT{}).BootFile("testdata/tftpboot", cluster.Node{Name: "cn2", Netboot: "xnba"}); !b.Image.IsNone() {
		t.Errorf("no boot file: %+v", b)
	}
	for _, n := range []cluster.Node{{Name: "cn1", Netboot: "nimol"}, {Name: "../nodes/cn1", Netboot: "xnba"}} {
		if b := (&XCAT{}).BootFile("testdata/tftpboot", n); b.Image.Known() {
			t.Errorf("%+v: got %+v", n, b)
		}
	}
	for text, want := range map[string]func(fact.Of[string]) bool{
		"#!gpxe\n#boot\nexit\n": func(o fact.Of[string]) bool { return o.IsNone() },
		"linux http://10.0.0.1/tftpboot/xcat/osimage/a/kernel\ninitrd http://10.0.0.1/tftpboot/xcat/osimage/b/initrd\n": func(o fact.Of[string]) bool { return !o.Known() },
	} {
		dir := t.TempDir()
		write(t, filepath.Join(dir, "petitboot", "n1"), text)
		if b := (&XCAT{}).BootFile(dir, cluster.Node{Name: "n1", Netboot: "petitboot"}); !want(b.Image) {
			t.Errorf("%q: got %+v", text, b)
		}
	}
}

func write(t *testing.T, path, text string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(text), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestPacked(t *testing.T) {
	const info = "IMAGENAME='i'\nIMAGEUUID='u-1'\n"
	dir := t.TempDir()
	image := cluster.Image{Name: "i", RootImgDir: dir}
	if p := (&XCAT{}).Packed(image); !p.ID.IsNone() {
		t.Errorf("an empty folder: %+v", p)
	}
	write(t, filepath.Join(dir, "rootimg", "opt", "xcat", "xcatinfo"), info)
	// genimage ran and packimage did not: no node can load it.
	if p := (&XCAT{}).Packed(image); !p.ID.IsNone() {
		t.Errorf("before packimage: %+v", p)
	}
	write(t, filepath.Join(dir, "rootimg.cpio.gz"), "packed")
	if p := (&XCAT{}).Packed(image); !fact.Is(p.ID, "u-1") || p.Size != 6 || p.At.IsZero() {
		t.Errorf("got %+v", p)
	}
	if p := (&XCAT{}).Packed(cluster.Image{Name: "i", RootImgDir: "relative"}); p.ID.Known() {
		t.Errorf("a relative folder: %+v", p)
	}
	// The folder was deleted after packing.
	if err := os.Rename(filepath.Join(dir, "rootimg"), filepath.Join(t.TempDir(), "gone")); err != nil {
		t.Fatal(err)
	}
	if p := (&XCAT{}).Packed(image); p.ID.Known() || p.At.IsZero() {
		t.Errorf("without its folder: %+v", p)
	}
}

// A link in an image that points to a file of the management node is not followed.
func TestALinkOutOfAnImageIsNotFollowed(t *testing.T) {
	dir, outside := t.TempDir(), filepath.Join(t.TempDir(), "xcatinfo")
	write(t, outside, "IMAGEUUID='not-this-one'\n")
	write(t, filepath.Join(dir, "rootimg.cpio.gz"), "packed")
	if err := os.MkdirAll(filepath.Join(dir, "rootimg", "opt", "xcat"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(dir, "rootimg", "opt", "xcat", "xcatinfo")); err != nil {
		t.Fatal(err)
	}
	if p := (&XCAT{}).Packed(cluster.Image{Name: "i", RootImgDir: dir}); p.ID.Known() {
		t.Errorf("got %+v", p)
	}
}
