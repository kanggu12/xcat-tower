//go:build unix

package xcat

import (
	"cmp"
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/kanggu12/xcat-tower/internal/core/cluster"
	"github.com/kanggu12/xcat-tower/internal/core/reason"
	"github.com/kanggu12/xcat-tower/internal/core/spare"
	"github.com/kanggu12/xcat-tower/internal/machine/run"
)

// tables answers tabdump by the name of the table.
type tables struct {
	*told
	of map[string]string
}

func (f tables) Run(ctx context.Context, c run.Cmd) (run.Result, error) {
	if strings.HasSuffix(c.Args[0], "/tabdump") {
		text, ok := f.of[c.Args[1]]
		if !ok {
			return run.Result{}, errors.New("tabdump failed")
		}
		return run.Result{Stdout: text}, nil
	}
	return f.told.Run(ctx, c)
}

const (
	nodetype = "#node,os,arch,profile,provmethod,supportedarchs,nodetype,comments,disable\n"
	chain    = "#node,currstate,currchain,chain,ondiscover,comments,disable\n"

	bootparams = "#node,kernel,initrd,kcmdline,addkcmdline,dhcpstatements,adddhcpstatements,comments,disable\n"
	iscsi      = "#node,server,target,lun,iname,file,userid,passwd,kernel,kcmdline,initrd,comments,disable\n"
	boottarget = "#bprofile,kernel,initrd,kcmdline,comments,disable\n"
)

func tabled(lsdef, types, chains string) *XCAT {
	x, f := with(map[string]string{"lsdef": lsdef})
	x.Run = tables{f, map[string]string{"nodetype": types, "chain": chains, "bootparams": bootparams, "iscsi": iscsi, "boottarget": boottarget}}
	return x
}

// The tables of a real xCAT.
func TestGiven(t *testing.T) {
	x := tabled(recorded(t, "given.txt"), recorded(t, "nodetype.txt"), recorded(t, "chain.txt"))
	got, err := x.Given(t.Context())
	if err != nil || len(got) != 9 {
		t.Fatalf("got %+v, %v", got, err)
	}
	want := spare.Given{To: "cn1", Image: "rocky9.9-x86_64-netboot-compute", OS: "rocky9.9", Arch: "x86_64", Profile: "compute"}
	if got[3] != want {
		t.Errorf("the table says %+v", got[3])
	}
	want.Words = "\n\nnetboot rocky9.9-x86_64-compute\n\n"
	if got[0] != want {
		t.Errorf("the node has %+v", got[0])
	}
	if got[6].To != "cn2 (chain)" || !got[6].Table || !strings.Contains(got[6].Words, "netboot rocky9.9-x86_64-compute") {
		t.Errorf("got %+v", got[6])
	}
}

func TestGivenByTables(t *testing.T) {
	const node = "Object name: cn1\n    arch=\n    chain=runcmd=x,osimage=d.1\n    currchain=\n    currstate=\n    groups=compute,all\n    ondiscover=\n    os=\n    profile=\n    provmethod=a\n"
	const words = "runcmd=x,osimage=d.1\n\n\n\n" // What xCAT has made of the pattern of a group.
	for _, c := range []struct {
		types, chains string
		want          spare.Given // The last one.
	}{
		{`"gpu",,,,"b",,,,` + "\n", "", spare.Given{To: "gpu", Image: "b"}},                                                                 // Of a group without a node.
		{`"gpu",,,,"b",,,,"1"` + "\n", "", spare.Given{To: "cn1", Image: "a", Words: words}},                                                // It is switched off.
		{`"gpu",,,,"b",,,,"0"` + "\n", "", spare.Given{To: "gpu", Image: "b"}},                                                              // It is not.
		{`"gpu",,,,"|gpu(\d+)|image-($1)|",,,,` + "\n", "", spare.Given{To: "gpu", Image: `|gpu(\d+)|image-($1)|`, Pattern: true}},          // There is no node to ask.
		{`"gpu",,,"/n/x/",,,,,` + "\n", "", spare.Given{To: "gpu", Profile: "/n/x/", Pattern: true}},                                        // Nor for this one.
		{`"compute",,,,"|cn(\d+)|image-($1)|",,,,` + "\n", "", spare.Given{To: "compute", Image: `|cn(\d+)|image-($1)|`}},                   // cn1 has its own value.
		{"", `"cn1",,,"runcmd=bmcsetup,osimage=b:reboot",,"it had c",` + "\n", spare.Given{To: "cn1 (chain)", Words: "osimage=b:reboot\n"}}, // The comment gives it nothing.
		{`"a ""b"", c",,,,"b",,"compute","two` + "\n" + `lines",` + "\n", "", spare.Given{To: `a "b", c`, Image: "b"}},                      // As xCAT writes such texts.
	} {
		got, err := tabled(node, nodetype+c.types, chain+c.chains).Given(t.Context())
		if err != nil {
			t.Errorf("%s: %v", c.types+c.chains, err)
			continue
		}
		last := got[len(got)-1]
		if got[0].Words != words {
			t.Errorf("the node has %+v", got[0])
		}
		if c.want.Words != "" && c.want.Words != words {
			if last.To != c.want.To || last.Pattern != c.want.Pattern || !strings.Contains(last.Words, c.want.Words) || strings.Contains(last.Words, "had c") {
				t.Errorf("got %+v", last)
			}
			continue
		}
		if last != c.want {
			t.Errorf("got %+v, want %+v", last, c.want)
		}
	}
}

// The other tables that can name an image, by its name or by its path.
func TestGivenByTheOtherTables(t *testing.T) {
	const node = "Object name: cn1\n    arch=\n    chain=\n    currchain=\n    currstate=\n    groups=compute\n    ondiscover=\n    os=\n    profile=\n    provmethod=\n"
	for _, c := range []struct {
		name, line string
		want       spare.Given
	}{
		{"chain", chain + `"gpu",,,"|gpu(\d+)|osimage=g.($1)|",,,` + "\n", spare.Given{To: "gpu (chain)", Pattern: true}},
		{"chain", chain + `"compute",,,"|cn(\d+)|osimage=g.($1)|",,,` + "\n", spare.Given{To: "compute (chain)"}}, // cn1 has its own value.
		{"bootparams", bootparams + `"gpu",,,,"imgurl=http://mn/x",,,,` + "\n", spare.Given{To: "gpu (bootparams)", Words: "imgurl=http://mn/x"}},
		{"iscsi", iscsi + `"cn1",,,,,,,,"xcat/osimage/x/kernel",,,,` + "\n", spare.Given{To: "cn1 (iscsi)", Words: "xcat/osimage/x/kernel"}},
		{"boottarget", boottarget + `"rescue","xcat/x/kernel",,,,` + "\n", spare.Given{To: "rescue (boottarget)", Words: "xcat/x/kernel"}},
	} {
		x := tabled(node, nodetype, chain)
		x.Run.(tables).of[c.name] = c.line
		got, err := x.Given(t.Context())
		if err != nil || len(got) != 2 || got[1].To != c.want.To || !got[1].Table || got[1].Pattern != c.want.Pattern || !strings.Contains(got[1].Words, c.want.Words) {
			t.Errorf("%s: got %+v, %v", c.name, got, err)
		}
		delete(x.Run.(tables).of, c.name)
		if got, err := x.Given(t.Context()); err == nil {
			t.Errorf("without the table %s: got %+v", c.name, got)
		}
	}
}

// A table that is not read whole gives nothing: a line that is missing would let an image go.
func TestATableThatCannotBeRead(t *testing.T) {
	node := recorded(t, "given.txt")
	for what, x := range map[string]*XCAT{
		"it says nothing":            tabled(node, "", chain),
		"it has no names":            tabled(node, `"cn1",,,,"b",,,,`+"\n", chain),
		"a column is missing":        tabled(node, "#node,os,arch,profile,comments,disable\n", chain),
		"disable is missing":         tabled(node, nodetype, "#node,chain\n"),
		"a line is too short":        tabled(node, nodetype+`"cn1",,,`+"\n", chain),
		"a quote is not closed":      tabled(node, nodetype+`"cn1",,,,"b`+"\n", chain),
		"a node lacks an attribute":  tabled("Object name: cn1\n    arch=\n    groups=\n    os=\n    provmethod=a\n", nodetype, chain),
		"lsdef says something else":  tabled("cn1: provmethod=a\n", nodetype, chain),
		"the other table fails, too": {Root: "/opt/xcat", Run: tables{&told{answers: map[string]string{"lsdef": node}}, map[string]string{"nodetype": nodetype}}},
	} {
		if got, err := x.Given(t.Context()); err == nil {
			t.Errorf("%s: got %+v", what, got)
		}
	}
}

func TestOnlyAKnownRmimageIsRun(t *testing.T) {
	root := t.TempDir()
	x := &XCAT{Root: root}
	if err := x.Rmimage(t.Context()); err == nil {
		t.Error("there is none")
	}
	at := filepath.Join(x.Root, "lib/perl/xCAT_plugin")
	if err := errors.Join(os.MkdirAll(at, 0o755), os.WriteFile(filepath.Join(at, "rmimage.pm"), []byte("package xCAT_plugin::rmimage;\n"), 0o644)); err != nil {
		t.Fatal(err)
	}
	if err := x.Rmimage(t.Context()); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("the program itself is not there: %v", err)
	}
	if err := errors.Join(os.Mkdir(filepath.Join(x.Root, "sbin"), 0o755), os.WriteFile(filepath.Join(x.Root, "sbin/rmimage"), nil, 0o755)); err != nil {
		t.Fatal(err)
	}
	var r *reason.Reason
	if err := x.Rmimage(t.Context()); !errors.As(err, &r) || r.Code != reason.OtherRmimage || len(r.About) != 64 {
		t.Errorf("got %v", err)
	}
	rmimages[r.About] = "this one"
	defer delete(rmimages, r.About)
	if err := x.Rmimage(t.Context()); err != nil {
		t.Error(err)
	}
	// It would work on the machine whose daemon is asked.
	for at, here := range map[string]bool{"": true, "mn1:3001": true, "[fd00::1%eth0]:3001": true, "10.0.0.1": true, "mn2:3001": false, "[fd00::2]:3001": false} {
		x, _ := with(map[string]string{"getent": "", "ip": "2: eth0    inet 10.0.0.1/24 brd x\n2: eth0    inet6 fd00::1/64 scope global\n"})
		x.Root = root
		x.Run = &names{x.Run, map[string]string{"mn1": "10.0.0.1", "mn2": "10.0.0.2"}}
		x.Env = append(x.Env, "XCATHOST="+at)
		if err := x.Rmimage(t.Context()); (err == nil) != here {
			t.Errorf("XCATHOST=%s: %v", at, err)
		}
	}
}

// names answers getent.
type names struct {
	run.Runner
	are map[string]string
}

func (n *names) Run(ctx context.Context, c run.Cmd) (run.Result, error) {
	if c.Args[0] == "getent" {
		host := c.Args[len(c.Args)-1]
		return run.Result{Stdout: cmp.Or(n.are[host], host) + "  STREAM x\n"}, nil
	}
	return n.Runner.Run(ctx, c)
}

// Only a no before it has begun is a no.
func TestARefusedRmimage(t *testing.T) {
	for _, c := range []struct {
		out  string
		err  error
		want bool
	}{
		{"", &run.Failed{Name: "rmimage", Exit: 1, Stderr: "Error: [mn]: failed to acquire lock\n"}, true},
		{"Removing directory /install/a/rootimg\n", &run.Failed{Exit: 1, Stderr: "Error: [mn]: it broke\n"}, false},
		// Nothing was asked for yet when it says this, and nobody knows what was done with the other.
		{"Unable to open socket connection to xcatd daemon on localhost:3001.\n", &run.Failed{Exit: 111, Stderr: "Connection failure: connect: Connection refused\n"}, true},
		{"", &run.Failed{Exit: 1, Stderr: "ERROR/WARNING: communication with the xCAT server seems to have been ended prematurely\n"}, false},
		{"", &run.Failed{Exit: -1, TimedOut: true, Stderr: "Error: x"}, false},
		{"", &run.Failed{Exit: -1, Cause: &os.PathError{Op: "fork/exec", Err: os.ErrNotExist}}, true}, // It was never started.
		{"", &run.Failed{Exit: -1, Cause: errors.New("broken pipe")}, false},
		{"", nil, false}, // It ends with 0 when it is asked to stop.
	} {
		x, f := with(map[string]string{"rmimage": c.out})
		f.fails["rmimage"] = c.err
		if c.err != nil {
			f.stderr = c.err.(*run.Failed).Stderr
		}
		if got, _ := x.Remove(t.Context(), "a", io.Discard); got != c.want {
			t.Errorf("%q, %v: got %v", c.out, c.err, got)
		}
		if !slices.Equal(f.calls, []string{"/opt/xcat/sbin/rmimage a"}) { // Where a real one has it.
			t.Errorf("called %v", f.calls)
		}
	}
}

func TestOthers(t *testing.T) {
	x, f := with(map[string]string{})
	list, _ := recorded(t, "images.txt"), f
	images, err := func() (int, error) {
		x, _ := with(map[string]string{"lsdef": list})
		all, err := x.Images(t.Context())
		return len(all), err
	}()
	if err != nil || images == 0 {
		t.Fatal(err)
	}
	// The second question is another one, and here gets the answer to the first.
	x.Run = &told{answers: map[string]string{"lsdef": list}}
	if got, err := x.Others(t.Context(), nil); err == nil {
		t.Errorf("got %+v", got)
	}
}

func TestBootFiles(t *testing.T) {
	dir := t.TempDir()
	put := func(name, text string) {
		at := filepath.Join(dir, name)
		if err := errors.Join(os.MkdirAll(filepath.Dir(at), 0o755), os.WriteFile(at, []byte(text), 0o644)); err != nil {
			t.Fatal(err)
		}
	}
	for _, name := range []string{"xcat/xnba/nodes/cn1", "xcat/xnba/nodes/old", "xcat/xnba/nodes/old.uefi", "xcat/xnba/nets/10.0.0.0_24.uefi", "petitboot/old", "pxelinux.cfg/0A0002FF", "pxelinux.cfg/01-52-54-00-00-00-01",
		"pxelinux.cfg/default", "pxelinux.cfg/old", "boot/grub2/grub.cfg-01-52", "boot/grub2/old", "etc/old", "xcat/osimage/a/kernel", "xcat/xnba/nodes/sub/x", "0A0002FE", "yaboot.conf-52-54-00-00-00-01", "0A0002", "notes"} {
		put(name, "the text of "+name)
	}
	put("boot/grub2/grub2.x86_64", "\x7fELF\x00"+strings.Repeat("x", maxFile)) // A loader is no boot file.
	if err := os.Symlink("nothing", filepath.Join(dir, "petitboot/gone")); err != nil {
		t.Fatal(err)
	}
	x := &XCAT{}
	got, err := x.BootFiles(dir, map[string]bool{"cn1": true})
	if err != nil {
		t.Fatal(err)
	}
	stale := []string{}
	for _, b := range got {
		name, _ := filepath.Rel(dir, b.Path)
		if b.Text != "the text of "+name {
			t.Errorf("%s has %q", name, b.Text)
		}
		if b.Stale {
			stale = append(stale, name)
		}
	}
	if len(got) != 14 {
		t.Errorf("read %d files: %+v", len(got), got)
	}
	if want := []string{"boot/grub2/old", "petitboot/old", "pxelinux.cfg/old", "xcat/xnba/nodes/old", "xcat/xnba/nodes/old.uefi"}; !slices.Equal(stale, want) {
		t.Errorf("of nodes that are gone are %v", stale)
	}
	if got, err := x.BootFiles(filepath.Join(dir, "none"), nil); err != nil || len(got) != 0 {
		t.Errorf("got %v, %v", got, err)
	}
	// What is too large to be read is not left out.
	put("petitboot/large", strings.Repeat("x", maxFile+1))
	if got, err := x.BootFiles(dir, nil); err == nil {
		t.Errorf("got %d files", len(got))
	}
	if err := os.Remove(filepath.Join(dir, "petitboot/large")); err != nil {
		t.Fatal(err)
	}
	// Something in the way of a folder is not the same as no folder.
	if err := os.WriteFile(filepath.Join(dir, "xcat/ipxe"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	if got, err := x.BootFiles(dir, nil); err == nil {
		t.Errorf("got %v", got)
	}
}

func TestElsewhere(t *testing.T) {
	here := func(s string) bool { return s == "mn1" }
	for _, c := range []struct {
		shared string
		n      cluster.Node
		want   string
	}{
		{"0", cluster.Node{}, ""},
		{"0", cluster.Node{ServiceNode: "sn1"}, "sn1"},
		{"0", cluster.Node{ServiceNode: "mn1", TFTPServer: "sn1"}, "sn1"},
		{"0", cluster.Node{TFTPServer: "sn1"}, "sn1"},
		{"0", cluster.Node{ServiceNode: "mn1", TFTPServer: "10.0.0.1"}, ""},
		{"0", cluster.Node{ServiceNode: "sn1", TFTPServer: "<xcatmaster>"}, "sn1"},
		{"1", cluster.Node{ServiceNode: "sn1", TFTPServer: "sn1"}, ""}, // They have the same files.
	} {
		if got := Elsewhere(c.n, map[string]string{"sharedtftp": c.shared, "master": "10.0.0.1"}, here); got != c.want {
			t.Errorf("%+v: got %q", c.n, got)
		}
	}
}

func TestStage(t *testing.T) {
	if got := Stage("mn_1.a-b"); got != ".packimage-mn_1.a-b+" {
		t.Errorf("got %s", got)
	}
}
