package spare

import (
	"errors"
	"path"
	"strings"
	"testing"

	"github.com/kanggu12/xcat-tower/internal/core/cluster"
	"github.com/kanggu12/xcat-tower/internal/core/fact"
	"github.com/kanggu12/xcat-tower/internal/core/reason"
	"github.com/kanggu12/xcat-tower/internal/core/state"
)

const name = "os-x86_64-netboot-compute.1"

var one = Image{Image: cluster.Image{Name: name, OS: "os", Arch: "x86_64", Profile: "compute"}, Folder: "/install/netboot/os/x86_64/compute.1", ID: "u-1"}

// names compares paths as they are written, but for one link, and one that cannot be read.
func names(p, folder string) (bool, error) {
	if !path.IsAbs(p) {
		p = "/install/" + p
	}
	if strings.HasPrefix(p, "/stale/") {
		return false, errors.New("stale file handle")
	}
	p = strings.Replace(p, "/link/", "/install/netboot/os/x86_64/", 1)
	return p == folder || strings.HasPrefix(p, folder+"/"), nil
}

func ran(r state.Running) fact.Of[state.Running] {
	if r.Args != "" {
		r.Root = state.RootOf(r.Args)
	}
	return fact.Some(r)
}

func silent(power fact.Of[bool]) Node {
	return Node{Name: "cn9", Running: fact.Unknown[state.Running](errors.New("no answer")), Power: power}
}

func code(err error) string {
	var r *reason.Reason
	if errors.As(err, &r) {
		return r.Code + " " + r.About
	}
	if err != nil {
		return "error"
	}
	return ""
}

// One line for everything that can have an image in use, and one beside it that looks
// like it and has not.
func TestWhatHasAnImageInUse(t *testing.T) {
	for _, c := range []struct {
		what string
		u    Uses
		want string
	}{
		{"nothing", Uses{}, ""},

		{"a node is assigned it", Uses{Given: []Given{{To: "cn1", Image: name}, {To: "compute", Image: name}, {To: "cn1", Image: name}}}, "assigned cn1,compute"},
		{"another one", Uses{Given: []Given{{To: "cn1", Image: name + "0"}}}, ""},
		{"by the words of older setups", Uses{Given: []Given{{To: "cn1", Image: "netboot", OS: "os", Arch: "x86_64", Profile: "compute"}}}, "assigned cn1"},
		{"by the folder that these words mean", Uses{Given: []Given{{To: "cn1", Image: "statelite", OS: "os", Arch: "x86_64", Profile: "compute.1"}}}, "assigned cn1"},
		{"by some of them", Uses{Given: []Given{{To: "compute", Image: "netboot", Profile: "compute"}}}, "assigned compute"},
		{"by none of them", Uses{Given: []Given{{To: "compute", Image: "netboot"}}}, "assigned compute"},
		{"another one by these words", Uses{Given: []Given{{To: "cn1", Image: "netboot", OS: "os", Arch: "x86_64", Profile: "gpu"}}}, ""},
		{"the same words for a disk", Uses{Given: []Given{{To: "cn1", Image: "install", OS: "os", Arch: "x86_64", Profile: "compute"}}}, ""},
		{"a chain", Uses{Given: []Given{{To: "chain cn1", Words: "runcmd=bmcsetup,osimage=" + name + ":reboot"}}}, "assigned chain cn1"},
		{"by a database that takes capitals for small letters", Uses{Given: []Given{{To: "cn1", Image: strings.ToUpper(name)}, {To: "x", Words: "osimage=" + strings.ToUpper(name)}}}, "assigned cn1,x"},
		{"a command line in a table", Uses{Given: []Given{{To: "gpu (bootparams)", Table: true, Words: "imgurl=http://mn:80/" + one.Folder + "/rootimg.cpio.gz XCAT=mn:3001"}}}, "assigned gpu (bootparams)"},
		{"a kernel in a table", Uses{Given: []Given{{To: "gpu (iscsi)", Table: true, Words: "xcat/osimage/" + name + "/kernel"}}}, "assigned gpu (iscsi)"},
		{"a node, and a table that says it again", Uses{Given: []Given{{To: "cn1 (chain)", Table: true, Words: name}, {To: "cn1", Image: name}}}, "assigned cn1"},
		{"a chain with a longer name", Uses{Given: []Given{{To: "chain cn1", Words: "osimage=" + name + "0"}, {To: "x", Words: "gpu-" + name}}}, ""},

		{"a boot file", Uses{Boots: []Boot{{Path: "/tftpboot/a", Text: "imgfetch http://x/tftpboot/xcat/osimage/" + name + "/kernel\n"}}}, "in-boot-file /tftpboot/a"},
		{"one of a node that is gone", Uses{Boots: []Boot{{Path: "/tftpboot/a", Stale: true, Text: name}}}, "in-boot-file /tftpboot/a"},
		{"by the folder", Uses{Boots: []Boot{{Path: "a", Text: "x\nimgargs kernel imgurl=http://${next-server}:80//link/compute.1/rootimg.cpio.gz quiet\n"}}}, "in-boot-file a"},
		{"by the folder, in quotes", Uses{Boots: []Boot{{Path: "a", Text: `append "imgurl=http://10.0.0.1/install/netboot/os/x86_64/compute.1/rootimg.cpio.gz quiet"`}}}, "in-boot-file a"},
		{"over NFS", Uses{Boots: []Boot{{Path: "a", Text: "append NFSROOT=10.0.0.1:/install/netboot/os/x86_64/compute.1 quiet"}}}, "in-boot-file a"},
		{"over NFS, newer", Uses{Boots: []Boot{{Path: "a", Text: "linux /k root=nfs:10.0.0.1:/install/netboot/os/x86_64/compute.1/rootimg:ro"}}}, "in-boot-file a"},
		{"by the folder of its kernel", Uses{Boots: []Boot{{Path: "a", Text: "kernel xcat/netboot/os/x86_64/compute.1/kernel"}}}, "in-boot-file a"},
		{"one that starts another image", Uses{Boots: []Boot{{Path: "a", Text: "kernel xcat/osimage/" + name + "2/kernel imgurl=http://x/install/netboot/os/x86_64/compute.12/rootimg.cpio.gz"}}}, ""},
		{"one that starts a disk", Uses{Boots: []Boot{{Path: "a", Text: "#!gpxe\n#boot\nexit\n"}}}, ""},
		{"one that starts xCAT's own system", Uses{Boots: []Boot{{Path: "a", Text: "imgfetch -n kernel http://${next-server}:80/tftpboot/xcat/genesis.kernel.x86_64 quiet xcatd=10.0.0.1:3001"}}}, ""},

		{"a node runs it, by its number", Uses{Nodes: []Node{{Name: "cn1", Running: ran(state.Running{ID: "u-1", Image: "other"})}, {Name: "cn2", Running: ran(state.Running{ID: "u-1"})}}}, "runs-on cn1,cn2"},
		{"by its name", Uses{Nodes: []Node{{Name: "cn1", Running: ran(state.Running{ID: "u-0", Image: name})}}}, "runs-on cn1"},
		{"by its folder", Uses{Nodes: []Node{{Name: "cn1", Running: ran(state.Running{Args: "imgurl=http://10.0.0.1/link/compute.1/rootimg.cpio.gz"})}}}, "runs-on cn1"},
		{"another one", Uses{Nodes: []Node{{Name: "cn1", Running: ran(state.Running{ID: "u-2", Image: "other", Args: "imgurl=http://10.0.0.1/install/netboot/os/x86_64/compute/rootimg.cpio.gz"})}}}, ""},
		{"a disk that was installed with its name", Uses{Nodes: []Node{{Name: "cn1", Running: ran(state.Running{Disk: true, Image: name})}}}, ""},
		{"a node that is off", Uses{Nodes: []Node{silent(fact.Some(false))}}, ""},

		{"a task works with it", Uses{Tasks: []Task{{ID: "t4", Images: []string{"x", name}}}}, "in-task t4"},
		{"a task works with another one", Uses{Tasks: []Task{{ID: "t4", Images: []string{"x"}}}}, ""},
	} {
		use, err := c.u.Of(one, Ignore{}, names)
		if err != nil || code(use) != c.want && code(use) != c.want+" " {
			t.Errorf("%s: got %q, %v", c.what, code(use), err)
		}
	}
	// Without a number that is known, no number is that of the image.
	blank := one
	blank.ID = ""
	u := Uses{Nodes: []Node{{Name: "cn1", Running: ran(state.Running{Image: "other"})}}}
	if use, err := u.Of(blank, Ignore{}, names); use != nil || err != nil {
		t.Errorf("got %v, %v", use, err)
	}
	// Only the files that are named after nodes that are gone can be left out.
	u = Uses{Boots: []Boot{{Path: "a", Stale: true, Text: name}}}
	if use, err := u.Of(one, Ignore{Stale: true}, names); use != nil || err != nil {
		t.Errorf("got %v, %v", use, err)
	}
	u.Boots[0].Stale = false
	if use, err := u.Of(one, Ignore{Stale: true}, names); use == nil || err != nil {
		t.Errorf("got %v, %v", use, err)
	}
}

// What cannot be compared is an error, and never a no.
func TestAFolderThatCannotBeReadIsNoAnswer(t *testing.T) {
	for what, u := range map[string]Uses{
		"a boot file": {Boots: []Boot{{Text: "imgurl=http://x/stale/a/rootimg.cpio.gz"}}},
		"a node":      {Nodes: []Node{{Running: ran(state.Running{Args: "imgurl=http://x/stale/a/rootimg.cpio.gz"})}}},
	} {
		if use, err := u.Of(one, Ignore{}, names); err == nil {
			t.Errorf("%s: got %v", what, use)
		}
	}
	if use, err := Shares(one, []Other{{Name: "o", Folder: "/stale/a"}}, func(p, f string) (bool, error) { return names(f, p) }); err == nil {
		t.Errorf("another osimage: got %v", use)
	}
}

func TestWhatIsNotKnown(t *testing.T) {
	good := Node{Name: "cn1", Running: ran(state.Running{Image: "x"})}
	for _, c := range []struct {
		what    string
		u       Uses
		without string
		want    string
	}{
		{"all is known", Uses{Nodes: []Node{good}}, "", ""},
		{"there are no nodes", Uses{}, "", "no-nodes "},
		{"a node is silent, and nothing says that it is off", Uses{Nodes: []Node{good, silent(fact.Unknown[bool](nil))}}, "", "nodes-unseen cn9"},
		{"it is on", Uses{Nodes: []Node{good, silent(fact.Some(true))}}, "", "nodes-unseen cn9"},
		{"it is off", Uses{Nodes: []Node{good, silent(fact.Some(false))}}, "", ""},
		{"somebody vouches for it", Uses{Nodes: []Node{good, silent(fact.Some(true))}}, "cn9", ""},
		{"for another one", Uses{Nodes: []Node{good, silent(fact.Some(true))}}, "cn1", "nodes-unseen cn9"},
		{"it answers, and does not say what it runs", Uses{Nodes: []Node{{Name: "cn2", Running: ran(state.Running{BootID: "b"})}}}, "", "nodes-unseen cn2"},
		{"it runs from a disk", Uses{Nodes: []Node{{Name: "cn2", Running: ran(state.Running{Disk: true})}}}, "", ""},
		{"its root is on another server", Uses{Nodes: []Node{{Name: "cn2", Away: true, Running: ran(state.Running{Args: "NFSROOT=nas:/vol/x"})}}}, "", "nodes-unseen cn2"},
		{"the osimage of a group is a pattern", Uses{Nodes: []Node{good}, Given: []Given{{To: "gpu", Pattern: true}}}, "", "pattern gpu"},
	} {
		if got := code(c.u.Unknown(map[string]bool{c.without: true})); got != c.want {
			t.Errorf("%s: got %q", c.what, got)
		}
	}
	// A node that somebody vouches for, and that answers after all, is believed.
	u := Uses{Nodes: []Node{{Name: "cn9", Running: ran(state.Running{Image: name})}}}
	if u.Unknown(map[string]bool{"cn9": true}) != nil {
		t.Error("it was not known")
	}
	if use, _ := u.Of(one, Ignore{}, names); code(use) != "runs-on cn9" {
		t.Errorf("got %v", use)
	}
}

func TestShares(t *testing.T) {
	for _, c := range []struct {
		what string
		o    Other
		want string
	}{
		{"nothing", Other{Folder: "/install/netboot/os/x86_64/compute.2", Attrs: map[string]string{"pkglist": "/install/custom/a.pkglist", "pkgdir": "/install/os/x86_64"}}, ""},
		{"the image itself", Other{Name: name, Folder: one.Folder}, ""},
		{"the same folder", Other{Folder: one.Folder}, "shared o"},
		{"over a link", Other{Folder: "/link/compute.1"}, "shared o"},
		{"a folder in it", Other{Folder: one.Folder + "/more"}, "shared o"},
		{"a folder around it", Other{Folder: "/install/netboot/os"}, "shared o"},
		{"an osimage for a disk, that says where nothing is", Other{Folder: one.Folder, Installs: true}, ""},
		{"no folder", Other{}, ""},
		{"a list of packages", Other{Attrs: map[string]string{"pkglist": "/opt/a.pkglist, " + one.Folder + "/b.pkglist"}}, "shared o"},
		{"a script for the disk", Other{Installs: true, Attrs: map[string]string{"partitionfile": "s:" + one.Folder + "/part.sh"}}, "shared o"},
		{"one that names the disk", Other{Installs: true, Attrs: map[string]string{"partitionfile": "d:" + one.Folder + "/disk"}}, "shared o"},
		{"packages", Other{Installs: true, Attrs: map[string]string{"pkgdir": one.Folder + "/rootimg/repo"}}, "shared o"},
	} {
		if c.o.Name == "" {
			c.o.Name = "o"
		}
		use, err := Shares(one, []Other{c.o}, names)
		if err != nil || code(use) != c.want {
			t.Errorf("%s: got %q, %v", c.what, code(use), err)
		}
	}
	// The packed file of the other one is a link to that of this one.
	linked := func(p, folder string) (bool, error) {
		return p == "/install/o/rootimg.cpio.gz" && folder == one.Folder, nil
	}
	if use, err := Shares(one, []Other{{Name: "o", Folder: "/install/o"}}, linked); err != nil || code(use) != "shared o" {
		t.Errorf("got %v, %v", use, err)
	}
}

func TestAbove(t *testing.T) {
	stay := []string{"/data/install/netboot/os/x86_64", "/tftpboot"}
	for folder, want := range map[string]bool{
		"/": true, "/data": true, "/data/install/netboot": true, "/data/install/netboot/os/x86_64": true, "/tftpboot": true,
		"/data/install/netboot/os/x86_64/compute": false, "/data/install/net": false, "/images/a": false,
	} {
		if Above(folder, stay) != want {
			t.Errorf("%s: not %v", folder, want)
		}
	}
}

func TestTheWayBack(t *testing.T) {
	i := Image{Image: cluster.Image{Name: "a.1"}, Folder: "/install/a.1"}
	names := func(path, folder string) (bool, error) { return path == folder, nil }
	u := Uses{Ways: []Way{{"n1", "t7", "a.1"}, {"n2", "t7", "a.1"}, {"n3", "t9", "a.1"}, {"n4", "t9", "a.2"}}}
	if use, err := u.Of(i, Ignore{}, names); err != nil || use == nil || use.Error() != "way-back: t7,t9" {
		t.Errorf("got %v, %v", use, err)
	}
	if use, err := u.Of(i, Ignore{Ways: true}, names); err != nil || use != nil {
		t.Errorf("got %v, %v", use, err)
	}
}
