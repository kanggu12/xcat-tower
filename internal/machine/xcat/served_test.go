//go:build unix

package xcat

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/kanggu12/xcat-tower/internal/core/cluster"
	"github.com/kanggu12/xcat-tower/internal/core/fact"
	"github.com/kanggu12/xcat-tower/internal/core/reason"
	"github.com/kanggu12/xcat-tower/internal/machine/run"
)

// server has the line that xdsh is given run by a shell, as the service node would. All that
// it does is read.
type server struct {
	shell string
	lines int
	most  int // The longest one.
}

func (s *server) Run(ctx context.Context, c run.Cmd) (run.Result, error) {
	line := c.Args[len(c.Args)-1]
	s.lines++
	s.most = max(s.most, len(line))
	out, err := exec.CommandContext(ctx, s.shell, "-c", line).Output()
	if err != nil {
		return run.Result{}, err
	}
	var b bytes.Buffer
	for l := range bytes.Lines(out) {
		fmt.Fprintf(&b, "%s: %s", c.Args[1], l)
	}
	return run.Result{Stdout: b.String()}, nil
}

// rootShells are those that root can have on a service node.
func rootShells(t *testing.T) []string {
	var all []string
	for _, s := range []string{"bash", "dash"} {
		if _, err := exec.LookPath(s); err == nil {
			all = append(all, s)
		}
	}
	if len(all) == 0 {
		t.Skip("no shell")
	}
	return all
}

const bootText = "#!gpxe\n#netboot rocky9.9-x86_64-compute\nimgfetch -n kernel http://${next-server}:80/tftpboot/xcat/osimage/%[1]s/kernel\n" +
	"imgload kernel\nimgargs kernel imgurl=http://10.78.11.1:80//install/i/rootimg.cpio.gz XCAT=10.78.11.1:3001 quiet\nimgfetch http://${next-server}:80/tftpboot/xcat/osimage/%[1]s/initrd-stateless.gz\nimgexec kernel\n"

func TestServedBootFiles(t *testing.T) {
	for _, shell := range rootShells(t) {
		tftp, own := t.TempDir(), filepath.Join(t.TempDir(), "it's here")
		write(t, filepath.Join(tftp, "xcat/xnba/nodes/cn1"), fmt.Sprintf(bootText, "i"))
		write(t, filepath.Join(tftp, "xcat/xnba/nodes/cn2"), "#!gpxe\n#boot\nexit\n") // It ends with the next mark right after it.
		write(t, filepath.Join(tftp, "petitboot/cn3"), strings.TrimSuffix(fmt.Sprintf(bootText, "j"), "\n"))
		write(t, filepath.Join(own, "xcat/xnba/nodes/cn4"), fmt.Sprintf(bootText, "i")+"\nxcat/osimage/k/kernel\n")
		if err := os.MkdirAll(filepath.Join(tftp, "xcat/xnba/nodes/cn6"), 0o755); err != nil { // Nothing that can be read.
			t.Fatal(err)
		}
		at := time.Unix(1_800_000_000, 0)
		if err := os.Chtimes(filepath.Join(tftp, "xcat/xnba/nodes/cn1"), at, at); err != nil {
			t.Fatal(err)
		}
		node := func(name, netboot string) cluster.Node { return cluster.Node{Name: name, Netboot: netboot} }
		x := &XCAT{Root: "/opt/xcat", Run: &server{shell: shell}}
		got := x.Served(t.Context(), Errand{Server: "sn1", TFTP: map[string][]cluster.Node{
			tftp: {node("cn1", "xnba"), node("cn2", "xnba"), node("cn3", "petitboot"), node("cn5", "xnba"), node("cn6", "xnba"), node("cn7", "yaboot"), node("../cn8", "xnba")},
			own:  {node("cn4", "xnba")},
		}})
		if got.Why != nil || len(got.Boots) != 8 {
			t.Fatalf("%s: got %v, %+v", shell, got.Why, got.Boots)
		}
		if b := got.Boots["cn1"]; !fact.Is(b.Image, "i") || !b.At.Equal(at) || b.Args != "imgurl=http://10.78.11.1:80//install/i/rootimg.cpio.gz XCAT=10.78.11.1:3001 quiet" {
			t.Errorf("%s: cn1 %+v", shell, b)
		}
		if !fact.Is(got.Boots["cn3"].Image, "j") || !got.Boots["cn2"].Image.IsNone() || !got.Boots["cn5"].Image.IsNone() {
			t.Errorf("%s: cn2 %+v, cn3 %+v, cn5 %+v", shell, got.Boots["cn2"], got.Boots["cn3"], got.Boots["cn5"])
		}
		for n, want := range map[string]string{"cn4": "boots-two", "cn6": "boot-unread: sn1:cn6", "cn7": "netboot: yaboot", "../cn8": "boot-unread: ../cn8"} {
			if why := got.Boots[n].Image.Why(); why == nil || !strings.HasPrefix(why.Error(), want) {
				t.Errorf("%s: %s is %v", shell, n, why)
			}
		}
	}
}

// A line that is longer than 128 KiB cannot be run.
func TestTheBootFilesOfManyNodesAreAskedInParts(t *testing.T) {
	tftp := t.TempDir()
	var nodes []cluster.Node
	for i := range 2500 {
		name := fmt.Sprintf("a-rather-long-name-%04d", i)
		nodes = append(nodes, cluster.Node{Name: name, Netboot: "xnba"})
		write(t, filepath.Join(tftp, "xcat/xnba/nodes", name), fmt.Sprintf(bootText, "i"))
	}
	s := &server{shell: rootShells(t)[0]}
	got := (&XCAT{Run: s}).Served(t.Context(), Errand{Server: "sn1", TFTP: map[string][]cluster.Node{tftp: nodes}})
	if got.Why != nil || len(got.Boots) != 2500 || !fact.Is(got.Boots["a-rather-long-name-2499"].Image, "i") {
		t.Errorf("got %v, %d", got.Why, len(got.Boots))
	}
	if s.lines != 3 || s.most > 100_000 {
		t.Errorf("%d lines, the longest has %d bytes", s.lines, s.most)
	}
}

// What a service node has of an image is compared with what this machine has.
func TestServedImages(t *testing.T) {
	now := time.Now()
	type files map[string]struct {
		text string
		at   int // Minutes ago.
	}
	const packed, kernel, initrd = "rootimg.cpio.gz", "kernel", "initrd-stateless.gz"
	made := files{kernel: {"k", 60}, initrd: {"r", 60}, packed: {"image", 50}}
	same := files{"install/" + kernel: {"k", 60}, "install/" + initrd: {"r", 60}, "install/" + packed: {"image", 50}, "tftp/" + kernel: {"k", 40}, "tftp/" + initrd: {"r", 40}}
	but := func(all files, change files, without ...string) files {
		all = maps.Clone(all)
		maps.Copy(all, change)
		for _, n := range without {
			delete(all, n)
		}
		return all
	}
	for _, c := range []struct {
		what        string
		made, there files
		want        string
	}{
		{"as it should be", made, same, ""},
		{"nothing was copied to it", made, files{}, "server-lacks: sn1"},
		{"packed again here", but(made, files{packed: {"image", 5}}), same, "server-lacks: sn1"},
		{"half of it was copied", made, but(same, files{"install/" + packed: {"im", 50}}), "server-lacks: sn1"},
		{"the kernel was not copied", made, but(same, nil, "install/"+kernel), "server-lacks: sn1"},
		{"copied, and nodeset was not run", made, but(same, nil, "tftp/"+kernel, "tftp/"+initrd), "no-kernel: i"},
		{"nodes load another kernel", made, but(same, files{"tftp/" + kernel: {"o", 70}}), "old-kernel: i"},
		{"nodes load another initrd", made, but(same, files{"tftp/" + initrd: {"other", 10}}), "old-kernel: i"},
		{"the same kernel, with an older time", made, but(same, files{"tftp/" + kernel: {"k", 70}}), ""},
		{"made again here, and not packed", but(made, files{kernel: {"n", 5}}), same, ""},
		{"made again here, not packed, and copied", but(made, files{kernel: {"n", 5}}), but(same, files{"install/" + kernel: {"n", 5}, "tftp/" + kernel: {"n", 4}}), "new-kernel: i"},
	} {
		for _, shell := range rootShells(t) {
			here, there := t.TempDir(), t.TempDir()
			put := func(place string, all files) {
				for name, f := range all {
					write(t, filepath.Join(place, name), f.text)
					touch(t, now.Add(-time.Duration(f.at)*time.Minute), place, name)
				}
			}
			put(here, c.made)
			put(there, c.there)
			if err := os.MkdirAll(filepath.Join(there, "tftp/xcat/osimage"), 0o755); err != nil {
				t.Fatal(err)
			}
			for _, name := range []string{kernel, initrd} { // To where nodeset has them.
				_ = os.MkdirAll(filepath.Join(there, "tftp/xcat/osimage/i"), 0o755)
				_ = os.Rename(filepath.Join(there, "tftp", name), filepath.Join(there, "tftp/xcat/osimage/i", name))
			}
			// Both machines have the image in the same folder. Here a link stands for that.
			i := cluster.Image{Name: "i", Provmethod: "netboot", RootImgDir: filepath.Join(here, "install")}
			x := &XCAT{Run: &other{server{shell: shell}, i.RootImgDir, filepath.Join(there, "install")}}
			if err := os.Symlink(here, i.RootImgDir); err != nil {
				t.Fatal(err)
			}
			by := LoadedBy{filepath.Join(there, "tftp"), "i"}
			st, err := os.Stat(filepath.Join(here, packed))
			if err != nil {
				t.Fatal(err)
			}
			got := x.Served(t.Context(), Errand{Server: "sn1", Images: []Load{{Image: i, TFTP: by.TFTP, Packed: Packed{File: filepath.Join(i.RootImgDir, packed), At: st.ModTime()}}}})
			loads, ok := got.Loads[by]
			if text := fmt.Sprint(loads); got.Why != nil || !ok || text != c.want && (c.want != "" || loads != nil) {
				t.Errorf("%s, %s: got %v, %v", c.what, shell, got.Why, loads)
			}
		}
	}
}

// other is a service node that has a folder of the same name, and other files in it.
type other struct {
	server
	name, real string
}

func (o *other) Run(ctx context.Context, c run.Cmd) (run.Result, error) {
	c.Args = slices.Clone(c.Args)
	c.Args[len(c.Args)-1] = strings.ReplaceAll(c.Args[len(c.Args)-1], o.name, o.real)
	return o.server.Run(ctx, c)
}

func TestServedByOneThatDoesNotAnswer(t *testing.T) {
	x, f := with(map[string]string{"xdsh": ""})
	f.stderr = "[mn01]: sn2: ssh: connect to host sn2 port 22: No route to host\n"
	f.fails["xdsh"] = &run.Failed{Name: "xdsh", Exit: 1, Stderr: f.stderr}
	if got := x.Served(t.Context(), Errand{Server: "sn2"}); got.Why == nil || got.Why.Error() != "ssh: No route to host" {
		t.Errorf("got %v", got.Why)
	}
	f.answers["xdsh"], f.stderr, f.fails = "sn2: xt-none cn1\n", "", nil
	if got := x.Served(t.Context(), Errand{Server: "sn2"}); got.Why == nil || got.Why.Error() != "cut-short" || len(got.Boots) > 0 {
		t.Errorf("an answer without its end: %+v", got)
	}
}

// Any of its service nodes can start a node, so all that live must have the right files.
func TestBest(t *testing.T) {
	by := LoadedBy{"/tftpboot", "i"}
	has := func(image string, loads error) Served {
		return Served{Boots: map[string]Boot{"cn1": {Image: fact.Some(image)}}, Loads: map[LoadedBy]error{by: loads}}
	}
	gone, lacks := Served{Why: errors.New("silent")}, reason.New(reason.ServerLacks, "sn2")
	for _, c := range []struct {
		what         string
		all          []Served
		image        string
		loads, fails string
	}{
		{"one", []Served{has("i", nil)}, "i", "", ""},
		{"both the same", []Served{has("i", nil), has("i", nil)}, "i", "", ""},
		{"the second has another", []Served{has("i", nil), has("j", nil)}, "j", "", ""},
		{"the first has another", []Served{has("j", nil), has("i", nil)}, "j", "", ""},
		{"the second lacks the files", []Served{has("i", nil), has("i", lacks)}, "i", "server-lacks: sn2", ""},
		{"the first is gone", []Served{gone, has("i", nil)}, "i", "", ""},
		{"the second is gone", []Served{has("j", nil), gone}, "j", "", ""},
		{"both are gone", []Served{gone, gone}, "", "", "server-silent: sn1, sn2"},
	} {
		boot, loads, why := Best("cn1", "i", by, c.all, []string{"sn1", "sn2"})
		image, _ := boot.Image.Get()
		text := func(err error) string {
			if err == nil {
				return ""
			}
			return err.Error()
		}
		if image != c.image || text(loads) != c.loads || text(why) != c.fails {
			t.Errorf("%s: got %q, %v, %v", c.what, image, loads, why)
		}
	}
}
