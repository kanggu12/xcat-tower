//go:build unix

package xcat

import (
	"errors"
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
	if !ok || r.Image != "rocky9.9-x86_64-netboot-compute" || r.ID != "b39f1935-f2dd-4883-a28b-278a68d0a051" ||
		r.BootID != "78fe0487-01dd-4754-af88-abe9886115f1" || r.Disk || !strings.HasPrefix(r.Args, "imgurl=http://") {
		t.Errorf("got %+v, %v", r, got["cn1"].Why())
	}
	if !r.Slurmd || r.Root != (state.Root{Folder: "/install/netboot/rocky9.9/x86_64/compute"}) {
		t.Errorf("slurmd %v, root %+v", r.Slurmd, r.Root)
	}
	if up := before.Sub(r.Since); up < 164*time.Second || up > (164+1)*time.Second {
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
		"nothing and no reason":   {"", "", "ask-failed: xdsh: no answer"},
		"no such user":            {"", "[mn1]: n1: Permission denied (publickey).\n", "refused: Permission denied (publickey)."},
		"another node's answer":   {answered("n10"), "", "ask-failed: xdsh: no answer"},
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

// When something is wrong with xdsh itself, a node without an answer was perhaps
// never asked. It must not look as if it had been silent.
func TestABrokenXdshIsTheReason(t *testing.T) {
	refused := func(text string) error { return &run.Failed{Name: "xdsh", Exit: 1, Stderr: text} }
	for name, c := range map[string]struct {
		out, stderr string
		err         error
		why         string // Of n2.
	}{
		"it hangs": {answered("n1"), "", &run.Failed{Name: "xdsh", Exit: -1, TimedOut: true, Limit: time.Second}, "ask-failed: xdsh did not finish in 1s"},
		"xCAT does not let this user": {"", "Error: Permission denied for request\n", refused("Error: Permission denied for request\n"),
			"ask-failed: Error: Permission denied for request"},
		"the daemon is gone":        {"", "Connection failure: refused\n", refused("Connection failure: refused\n"), "ask-failed: Connection failure: refused"},
		"it went away in between":   {answered("n1"), "Connection failure: refused\n", refused("Connection failure: refused\n"), "ask-failed: Connection failure: refused"},
		"it failed without a word":  {"", "", refused(""), "ask-failed: xdsh ended with 1 and said nothing"},
		"only n2 failed":            {answered("n1"), "[mn1]: n2: ssh: connect to host n2 port 22: No route to host\n", refused(""), "ssh: No route to host"},
		"n2 has its own reason too": {"", "Error: something\nn2: Permission denied (publickey).\n", refused(""), "refused: Permission denied (publickey)."},
	} {
		x, f := with(map[string]string{"xdsh": c.out})
		f.stderr, f.fails["xdsh"] = c.stderr, c.err
		got := x.Running(t.Context(), []string{"n1", "n2"}, nil)
		if got["n1"].Known() != (c.out != "") || got["n2"].Known() || got["n2"].Why().Error() != c.why {
			t.Errorf("%s: n1 %v, n2 %v", name, got["n1"].Why(), got["n2"].Why())
		}
		var hung *Hung
		if errors.As(got["n2"].Why(), &hung) != (name == "it hangs") {
			t.Errorf("%s: %T", name, got["n2"].Why())
		}
	}
}

// Of two nodes that answered at once, neither may look as if it had started later
// because a third one kept xdsh waiting.
func TestAStartIsCountedFromBeforeTheQuestion(t *testing.T) {
	x, f := with(map[string]string{"xdsh": answered("n1")})
	f.takes = 300 * time.Millisecond
	before := time.Now()
	r, _ := x.Running(t.Context(), []string{"n1"}, nil)["n1"].Get()
	if late := r.Since.Sub(before.Add(-time.Minute)); late > 200*time.Millisecond {
		t.Errorf("it is said to have started %s after it did", late)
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

// A node behind a service node that is gone was not asked. The others were.
func TestAServiceNodeThatIsGone(t *testing.T) {
	gone := "Error: [mn01]: Unable to dispatch hierarchical sub-command to sn2:3001.  Error: Connection failure: IO::Socket::INET: connect: No route to host at /opt/xcat/lib/perl/xCAT/Client.pm line 248.\n. \n"
	x, f := with(map[string]string{"xdsh": answered("cn1"), "rpower": "cn1: on\n"})
	f.stderr = gone + "[sn1]: cn2: ssh: connect to host cn2 port 22: No route to host\n"
	f.fails["xdsh"] = &run.Failed{Name: "xdsh", Exit: 1, Stderr: f.stderr}
	f.fails["rpower"] = &run.Failed{Name: "rpower", Exit: 1, Stderr: f.stderr}
	names := []string{"cn1", "cn2", "cn3"}
	live, on := x.Running(t.Context(), names, nil), x.Power(t.Context(), names, nil)
	if !live["cn1"].Known() || live["cn2"].Why().Error() != "ssh: No route to host" || live["cn3"].Why().Error() != "server-silent: sn2" {
		t.Errorf("cn1 %v, cn2 %v, cn3 %v", live["cn1"].Why(), live["cn2"].Why(), live["cn3"].Why())
	}
	if !fact.Is(on["cn1"], true) || on["cn3"].Why().Error() != "server-silent: sn2" {
		t.Errorf("cn1 %+v, cn3 %v", on["cn1"], on["cn3"].Why())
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
	// Everything on the line is on that of the node, but for what the loader fills in.
	_, live, _ := strings.Cut(recorded(t, "probe.txt"), "cn1: xt-args\ncn1: ")
	live, _, _ = strings.Cut(live, "\n")
	if extra := state.ExtraArgs(live, b.Args); b.Args == "" || len(extra) > 0 {
		t.Errorf("args %q, and the node has %q besides", b.Args, extra)
	}
	if root := state.RootOf(b.Args); root != state.RootOf(live) || root.Folder == "" {
		t.Errorf("root %+v, and the node has %+v", root, state.RootOf(live))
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

func TestArgs(t *testing.T) {
	for text, want := range map[string]string{ // As each of xCAT's modules writes them.
		"#!gpxe\nimgfetch -n kernel http://x/kernel\nimgargs kernel a=1  quiet \nimgexec kernel\n":       "a=1  quiet",
		"default xCAT\nlabel xCAT\n\tkernel http://x/kernel\n\tappend \"a=1 b=\"c d\" quiet\"\n":         `a=1 b="c d" quiet`,
		"DEFAULT xCAT\nLABEL xCAT\n KERNEL x/kernel\n APPEND initrd=x/initrd a=1 quiet\n":                "initrd=x/initrd a=1 quiet",
		"menuentry \"x\" {\n    linux /x/kernel a=1 quiet BOOTIF=$net_default_mac\n    initrd /x/i\n}\n": "a=1 quiet BOOTIF=$net_default_mac",
		"\tappend \"a=1 b=\"c d\"\"\n":         `a=1 b="c d"`, // The last one has a quote of its own.
		"    linuxefi /x/kernel a=\\\"b\\\"\n": "",
		"#boot\nexit\n":                        "",
	} {
		if got := args([]byte(text)); got != want {
			t.Errorf("%q: got %q", text, got)
		}
	}
}

// touch gives a file a time.
func touch(t *testing.T, at time.Time, path ...string) {
	t.Helper()
	if err := os.Chtimes(filepath.Join(path...), at, at); err != nil {
		t.Fatal(err)
	}
}

func TestLoads(t *testing.T) {
	now := time.Now()
	ago := func(minutes int) time.Time { return now.Add(-time.Duration(minutes) * time.Minute) }
	type file struct {
		text string
		at   int // Minutes ago. 0: there is none.
	}
	for _, c := range []struct {
		what         string
		made, copied file
		packed       int
		want         string
	}{
		{"nodeset was never run", file{"1", 60}, file{}, 50, "no-kernel: i"},
		{"as it should be", file{"1", 60}, file{"1", 40}, 50, "same"},
		{"packed again, and the kernel is the same", file{"1", 60}, file{"1", 40}, 10, "same"},
		{"copied with an older time", file{"1", 60}, file{"1", 70}, 50, "same"},
		{"another one, and it was copied before", file{"2", 60}, file{"1", 70}, 50, "old-kernel: i"},
		{"another size", file{"22", 60}, file{"1", 40}, 50, "old-kernel: i"},
		// genimage copies what it has made to where nodes load it, and packs nothing.
		{"made again, and not packed", file{"2", 20}, file{"2", 19}, 50, "new-kernel: i"},
		{"the same, and the copy is from before", file{"2", 20}, file{"1", 40}, 50, "same"},
		{"the same, and the copy is older than what is packed", file{"2", 20}, file{"1", 55}, 50, "same"},
		// Two osimages in one folder, and the other one was made again: the kernel can be
		// the very same one.
		{"made again with nothing new in it, not copied", file{"1", 20}, file{"1", 55}, 50, "same"},
		{"made again with nothing new in it, and copied", file{"1", 20}, file{"1", 19}, 50, "new-kernel: i"},
		{"made again, and something else was copied since", file{"22", 20}, file{"1", 10}, 50, "old-kernel: i"},
		{"made again, and nobody was given it", file{"2", 20}, file{}, 50, "no-kernel: i"},
		{"an image that is not packed at all", file{"2", 20}, file{"2", 19}, 0, "same"},
	} {
		// Once for each of the two files, with the other one as it should be.
		for _, odd := range []string{"kernel", "initrd-stateless.gz"} {
			dir, tftp := t.TempDir(), t.TempDir()
			for _, name := range []string{"kernel", "initrd-stateless.gz"} {
				made, copied := file{"0", 60}, file{"0", 40}
				if name == odd {
					made, copied = c.made, c.copied
				}
				for place, f := range map[string]file{dir: made, filepath.Join(tftp, "xcat", "osimage", "i"): copied} {
					if f.at > 0 {
						write(t, filepath.Join(place, name), f.text)
						touch(t, ago(f.at), place, name)
					}
				}
			}
			var packed time.Time
			if c.packed > 0 {
				packed = ago(c.packed)
			}
			got := "same"
			if err := (&XCAT{}).Loads(tftp, cluster.Image{Name: "i", Provmethod: "netboot", RootImgDir: dir}, packed); err != nil {
				got = err.Error()
			}
			if got != c.want {
				t.Errorf("%s, the %s: got %s, want %s", c.what, odd, got, c.want)
			}
			// To copy it once more helps, but for one that has to be packed first.
			err := (&XCAT{}).Copies(tftp, cluster.Image{Name: "i", Provmethod: "netboot", RootImgDir: dir}, packed)
			if again := c.packed > 0 && c.made.at < c.packed && c.want != "same"; again != (err != nil) || again && err.Error() != "new-kernel: i" {
				t.Errorf("%s, the %s: after nodeset it is %v", c.what, odd, err)
			}
		}
	}
	// A node that mounts its image loads another initrd, and the kernel is the same.
	dir, tftp := t.TempDir(), t.TempDir()
	for _, name := range []string{"kernel", "initrd-statelite.gz"} {
		write(t, filepath.Join(dir, name), "1")
		write(t, filepath.Join(tftp, "xcat", "osimage", "i", name), "1")
	}
	nfs := cluster.Image{Name: "i", Provmethod: "statelite", RootFS: "nfs", RootImgDir: dir}
	if err := (&XCAT{}).Loads(tftp, nfs, time.Time{}); err != nil {
		t.Errorf("mounted: %v", err)
	}
	nfs.RootFS = "ramdisk"
	if err := (&XCAT{}).Loads(tftp, nfs, time.Time{}); err == nil || err.Error() != "no-kernel: i" {
		t.Errorf("a statelite image in memory: %v", err)
	}
	// A folder that this user may not read, as far as root knows such folders.
	if err := (&XCAT{}).Loads("/dev/null", cluster.Image{Name: "i", RootImgDir: "/dev/null"}, now); err == nil || strings.Contains(err.Error(), "-kernel") {
		t.Errorf("what cannot be read: %v", err)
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
	info1 := filepath.Join(dir, "rootimg", "opt", "xcat", "xcatinfo")
	touch(t, time.Now().Add(-time.Minute), info1)
	if p := (&XCAT{}).Packed(image); !fact.Is(p.ID, "u-1") || p.Size != 6 || p.At.IsZero() || p.Name != "i" || p.File != filepath.Join(dir, "rootimg.cpio.gz") {
		t.Errorf("got %+v", p)
	}
	// xCAT up to 2.18 writes the file in its place, and opens it to others at the end.
	if err := os.Chmod(filepath.Join(dir, "rootimg.cpio.gz"), 0o600); err != nil {
		t.Fatal(err)
	}
	if p := (&XCAT{}).Packed(image); p.ID.Known() || p.ID.Why().Error() != "packing" || p.At.IsZero() {
		t.Errorf("while it is written: %+v", p)
	}
	if err := os.Chmod(filepath.Join(dir, "rootimg.cpio.gz"), 0o644); err != nil {
		t.Fatal(err)
	}
	// xCAT looks for one form after the other, and does not care which is newer.
	write(t, filepath.Join(dir, "rootimg.tar.gz"), "another form")
	touch(t, time.Now().Add(time.Hour), dir, "rootimg.tar.gz")
	if p := (&XCAT{}).Packed(image); !fact.Is(p.ID, "u-1") || p.Size != 6 || p.At.After(time.Now()) {
		t.Errorf("with another form beside it: %+v", p)
	}
	// packimage is at work: the number is new, and what nodes load is not.
	touch(t, time.Now().Add(time.Minute), info1)
	if p := (&XCAT{}).Packed(image); p.ID.Known() || p.ID.Why().Error() != "packing" {
		t.Errorf("while it is packed: %+v", p)
	}
	touch(t, time.Now().Add(-time.Minute), info1)
	// A statelite image in the same folder has a packed file of its own.
	if p := (&XCAT{}).Packed(cluster.Image{Name: "s", Provmethod: "statelite", RootFS: "ramdisk", RootImgDir: dir}); !p.ID.IsNone() {
		t.Errorf("the statelite image: %+v", p)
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

func TestFolder(t *testing.T) {
	dir := t.TempDir()
	write(t, filepath.Join(dir, "a", "kernel"), "k")
	if err := os.Symlink("a", filepath.Join(dir, "current")); err != nil {
		t.Fatal(err)
	}
	x := &XCAT{}
	if a, b := x.Folder(filepath.Join(dir, "a")), x.Folder(filepath.Join(dir, "current")); a == "" || a != b {
		t.Errorf("%q and %q", a, b)
	}
	if got := x.Folder(filepath.Join(dir, "gone")); got != "" {
		t.Errorf("got %q", got)
	}
}

func TestHere(t *testing.T) {
	name, err := os.Hostname()
	if err != nil {
		t.Skip(err)
	}
	const own = "1: lo    inet 127.0.0.1/8 scope host lo\n2: eth0    inet 192.0.2.1/24 brd 192.0.2.255 scope global eth0\n2: eth0    inet6 2001:db8::1/64 scope global\n"
	for _, c := range []struct {
		host, found string
		want        bool
	}{
		{name, "", true}, // Without asking anybody.
		{"mn1", "192.0.2.1       STREAM mn1\n192.0.2.1       DGRAM\n", true},
		{"mn1-v6", "2001:db8::1     STREAM mn1-v6\n", true},
		{"sn1", "192.0.2.10      STREAM sn1\n", false}, // Begins with the same letters.
		{"nobody", "", false},
	} {
		x, _ := with(map[string]string{"getent": c.found, "ip": own})
		if got := x.Here(t.Context(), c.host); got != c.want {
			t.Errorf("%s: got %v", c.host, got)
		}
	}
	x, f := with(map[string]string{"getent": "192.0.2.1 STREAM mn1\n"})
	f.fails["ip"] = errors.New("no such program")
	if x.Here(t.Context(), "mn1") {
		t.Error("it is said to be here, and nobody knows the addresses of this machine")
	}
}

// liteimg puts what nodes may write to aside before it writes the new number, so a
// node has the number from before. Seen with xCAT 2.20.1.
func TestTheNumberOfAStateliteImage(t *testing.T) {
	const list = "i: tmpfs         /etc/ssh/\ni: link          /etc/mtab\n"
	image := func(dir string) cluster.Image {
		return cluster.Image{Name: "i", Provmethod: "statelite", RootFS: "ramdisk", RootImgDir: dir}
	}
	for _, c := range []struct {
		what, list string
		packed     time.Duration // From now, when the files are put where they are.
		want       string
	}{
		{"no list", "", time.Minute, "new"},
		{"it is not one of them", list, time.Minute, "new"},
		{"its folder is", list + "i: tmpfs         /opt/xcat/\n", time.Minute, "aside"},
		{"a folder above it is", list + "i: tmpfs,rw /opt/\n", time.Minute, "aside"},
		{"it is, by itself", list + "ALL: tmpfs /opt/xcat/xcatinfo\n", time.Minute, "aside"},
		{"a folder with a name like it is", list + "i: tmpfs /opt/xc\n", time.Minute, "new"},
		{"it was put aside, and is not packed yet", list + "i: tmpfs /opt/xcat/\n", -time.Minute, "packing"},
	} {
		dir := t.TempDir()
		write(t, filepath.Join(dir, "rootimg", "opt", "xcat", "xcatinfo"), "IMAGEUUID='new'\n")
		write(t, filepath.Join(dir, "rootimg", ".default", "opt", "xcat", "xcatinfo"), "IMAGEUUID='aside'\n")
		touch(t, time.Now().Add(-time.Hour), dir, "rootimg", ".default", "opt", "xcat", "xcatinfo") // As cp -a leaves it.
		if c.list != "" {
			write(t, filepath.Join(dir, "rootimg", ".statelite", "litefile.save"), c.list)
		}
		write(t, filepath.Join(dir, "rootimg-statelite.gz"), "packed")
		touch(t, time.Now().Add(c.packed), dir, "rootimg-statelite.gz")
		p := (&XCAT{}).Packed(image(dir))
		got, ok := p.ID.Get()
		if !ok {
			got = fmt.Sprint(p.ID.Why())
		}
		if got != c.want {
			t.Errorf("%s: got %s, want %s", c.what, got, c.want)
		}
	}
}
