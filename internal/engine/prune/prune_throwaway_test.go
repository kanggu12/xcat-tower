//go:build linux && throwaway

package prune

import (
	"context"
	"errors"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/kanggu12/xcat-tower/internal/core/cluster"
	"github.com/kanggu12/xcat-tower/internal/core/fact"
	"github.com/kanggu12/xcat-tower/internal/core/image"
	"github.com/kanggu12/xcat-tower/internal/core/reason"
	"github.com/kanggu12/xcat-tower/internal/core/rollout"
	"github.com/kanggu12/xcat-tower/internal/core/spare"
	"github.com/kanggu12/xcat-tower/internal/core/state"
	"github.com/kanggu12/xcat-tower/internal/core/task"
	"github.com/kanggu12/xcat-tower/internal/engine/work"
	"github.com/kanggu12/xcat-tower/internal/machine/disk"
	"github.com/kanggu12/xcat-tower/internal/machine/store"
)

// rolled writes down a rollout to the first node, and how that has ended for it.
func rolled(f *fake, p *Pruner, n rollout.Node, end rollout.State) {
	n.Name = f.nodes[0].Name
	k, lock, err := p.Store.Begin(task.Plan{Kind: task.Deploy, Images: []string{n.To}}, nil, &rollout.Plan{Assign: true, Nodes: []rollout.Node{n}})
	if err != nil {
		panic(err)
	}
	lock.Release()
	if end == "" {
		return
	}
	r, err := p.Store.Take(k.ID)
	if err != nil {
		panic(err)
	}
	defer r.Close()
	err = errors.Join(r.Add(task.Event{What: task.Goes, To: string(end), Nodes: []string{n.Name}}), r.Add(task.Event{What: task.Ended, Result: task.OK}))
	if err != nil {
		panic(err)
	}
}

func know(t *testing.T, folder string) image.Ident {
	t.Helper()
	id, err := disk.Know(folder)
	if err != nil {
		t.Fatal(err)
	}
	return id
}

// Without a name: what was made here, but for the last two and what is in use. All else
// is as it was, to the last file.
func TestWhatNobodyNeedsGoes(t *testing.T) {
	f, p := site(t)
	before := f.tree()
	o, stay := p.plan(t, Order{})
	if o.names() != "r.1 r.2" || !maps.Equal(stay, map[string]string{"r.3": reason.IsNewest, "r.4": reason.GivenTo}) {
		t.Fatalf("%s would go, and %v stay", o.names(), stay)
	}
	if !maps.Equal(f.tree(), before) || len(f.did) > 0 {
		t.Fatal("only to look has changed something")
	}
	k := p.run(t, t.Context(), o)
	if k.Result != task.OK || len(k.Steps) != 2 || k.Steps[0].Name != "r.1" {
		t.Fatalf("got %+v", k)
	}
	if got := f.tree(); !maps.Equal(got, without(before, "r.1", "r.2")) {
		t.Errorf("there is\n%v\nof\n%v", got, before)
	}
	if got := slices.Sorted(maps.Keys(f.images)); !slices.Equal(got, []string{"mine", "r.3", "r.4"}) {
		t.Errorf("defined are %v", got)
	}
	if want := []string{"rmimage r.1", "rmdef r.1", "rmimage r.2", "rmdef r.2"}; !slices.Equal(f.did, want) {
		t.Errorf("did %v", f.did)
	}
	d, err := p.Store.Deletion("r.1")
	if err != nil || d.Gone.IsZero() || d.By != "me" || d.Task != k.ID || d.ID != "id-r.1" {
		t.Errorf("kept is %+v, %v", d, err)
	}
	if _, err := p.Store.Image("r.1"); err != nil { // So that nobody gets its name again.
		t.Error(err)
	}
	if goes, err := p.Store.Deleting("r.1"); goes || err != nil {
		t.Errorf("it is still being deleted: %v", err)
	}
	if o, _ := p.plan(t, Order{}); len(o.Images) != 0 {
		t.Errorf("%s would go after that", o.names())
	}
}

// With a name: also one of the last, and one that somebody else has made. That one gets
// no record that says that it was made here.
func TestANamedOneGoes(t *testing.T) {
	f, p := site(t)
	before := f.tree()
	f.write(f.folder("mine")+"/rootimg.cpio.gz.bak", "old")
	f.write(f.folder("mine")+"/notes.txt", "mine")
	o, stay := p.plan(t, Order{}, "r.3", "mine", "none")
	if o.names() != "r.3 mine" || stay["none"] != reason.Undefined {
		t.Fatalf("%s would go, and %v stay", o.names(), stay)
	}
	if !slices.Contains(o.Images[1].Files, "rootimg.cpio.gz.bak") || slices.Contains(o.Images[1].Files, "notes.txt") || o.Images[1].Size == 0 {
		t.Errorf("shown is %+v", o.Images[1])
	}
	k := p.run(t, t.Context(), o)
	if k.Result != task.OK || !strings.Contains(k.Steps[1].Says, "notes.txt") {
		t.Fatalf("got %+v", k)
	}
	want := without(before, "r.3", "mine")
	want["install/netboot/os/x86_64/mine"], want["install/netboot/os/x86_64/mine/notes.txt"] = "d---------", "mine"
	if got := f.tree(); !maps.Equal(got, want) {
		t.Errorf("there is\n%v", got)
	}
	if _, err := p.Store.Image("mine"); err == nil {
		t.Error("it is said to have been made here")
	}
}

// changes are everything that keeps an image, with the code. r.1 is what is asked about.
var changes = map[string]struct {
	do   func(f *fake, p *Pruner)
	want string
}{
	"a node is assigned it": {func(f *fake, _ *Pruner) { f.given = append(f.given, spare.Given{To: "cn1", Image: "r.1"}) }, reason.GivenTo},
	"a node is assigned it as in older setups": {func(f *fake, _ *Pruner) {
		f.given = append(f.given, spare.Given{To: "cn1", Image: "netboot", OS: "os", Arch: "x86_64", Profile: "r.1"})
	}, reason.GivenTo},
	"a boot file has its name": {func(f *fake, _ *Pruner) { f.boots = append(f.boots, spare.Boot{Text: "xcat/osimage/r.1/kernel"}) }, reason.InBootFile},
	"a boot file has its folder": {func(f *fake, _ *Pruner) {
		f.boots = append(f.boots, spare.Boot{Text: "imgurl=http://x/" + f.folder("r.1") + "/rootimg.cpio.gz"})
	}, reason.InBootFile},
	"a boot file of a node with a folder of its own": {func(f *fake, _ *Pruner) {
		f.nodes = append(f.nodes, cluster.Node{Name: "sw2", Mgt: "switch", TFTPDir: "/srv/tftp"})
		f.other = map[string][]spare.Boot{"/srv/tftp": {{Text: "xcat/osimage/r.1/kernel"}}}
	}, reason.InBootFile},
	"a task works with it": {func(_ *fake, p *Pruner) {
		_, err := p.Store.New(task.Plan{Kind: "deploy", Images: []string{"r.1"}}, nil)
		if err != nil {
			panic(err)
		}
	}, reason.InTask},
	"a rollout that has not ended can still give it back": {func(f *fake, p *Pruner) { rolled(f, p, rollout.Node{To: "x", Had: "r.1"}, "") }, reason.InTask},
	"nodes were assigned it before the last rollout":      {func(f *fake, p *Pruner) { rolled(f, p, rollout.Node{To: "x", Had: "r.1"}, rollout.Failed) }, reason.WayBack},
	"nodes ran it before the last rollout": {func(f *fake, p *Pruner) {
		rolled(f, p, rollout.Node{To: "x", Had: "y", Ran: "r.1"}, rollout.Ready)
		rolled(f, p, rollout.Node{To: "z", Had: "x", Ran: "x"}, rollout.Skipped) // This one has not done anything.
	}, reason.WayBack},
	"somebody works in its folder": {func(f *fake, _ *Pruner) { f.users = []string{"vim (7)"} }, reason.StillUsed},
	"its osarch is s390x":          {func(f *fake, _ *Pruner) { f.images["r.1"]["osarch"] = "s390x" }, reason.OtherArch},
	"it has no osarch":             {func(f *fake, _ *Pruner) { f.images["r.1"]["osarch"] = "" }, reason.OtherArch},
	"it is for a disk":             {func(f *fake, _ *Pruner) { f.images["r.1"]["provmethod"] = "install" }, reason.NotLoaded},
	"it has no provmethod":         {func(f *fake, _ *Pruner) { f.images["r.1"]["provmethod"] = "" }, reason.NotLoaded},
	"it has no rootimgdir":         {func(f *fake, _ *Pruner) { f.images["r.1"]["rootimgdir"] = "" }, reason.NoFolder},
	"its rootimgdir is in a shell's way": {func(f *fake, _ *Pruner) {
		f.images["r.1"]["rootimgdir"] = f.folder("r.1") + ";x"
	}, reason.NotPlain},
	"its rootimgdir goes up": {func(f *fake, _ *Pruner) { f.images["r.1"]["rootimgdir"] = f.folder("r.1") + "/../r.1" }, reason.NotPlain},
	"its rootimgdir does not begin with /": {func(f *fake, _ *Pruner) {
		f.images["r.1"]["rootimgdir"] = "install/r.1"
	}, reason.NotPlain},
	"its folder has all images in it": {func(f *fake, _ *Pruner) {
		f.images["r.1"]["rootimgdir"] = f.dir + "/install/netboot/os/x86_64"
		f.write(f.dir+"/install/netboot/os/x86_64/rootimg/x", "")
	}, reason.WideFolder},
	"its folder is what nodes load from": {func(f *fake, _ *Pruner) {
		f.images["r.1"]["rootimgdir"] = f.dir + "/tftpboot"
		f.write(f.dir+"/tftpboot/rootimg/x", "")
	}, reason.WideFolder},
	"its rootimg is a link": {func(f *fake, _ *Pruner) {
		f.move("r.1/rootimg", "r.1/other")
		f.link("other", "r.1/rootimg")
	}, reason.OddFile},
	"its kernel is a link to nothing": {func(f *fake, _ *Pruner) {
		f.move("r.1/kernel", "r.1/other")
		f.link("nothing", "r.1/kernel")
	}, reason.OddFile},
	"its packed file is a folder": {func(f *fake, _ *Pruner) { f.write(f.folder("r.1")+"/rootimg.old/x", "") }, reason.OddFile},
	"another machine packs it":    {func(f *fake, _ *Pruner) { f.write(f.folder("r.1")+"/.packimage-mn2+abcdefgh/x", "") }, reason.PackedElsewhere},
	"it has no rootimg":           {func(f *fake, _ *Pruner) { f.move("r.1/rootimg", "elsewhere") }, reason.NoRootimg},
	"another osimage has the same folder": {func(f *fake, _ *Pruner) {
		f.images["mine"]["rootimgdir"] = f.folder("r.1")
	}, reason.SharedWith},
	"another osimage has a link to its folder": {func(f *fake, _ *Pruner) {
		f.link("r.1", "l")
		f.images["mine"]["rootimgdir"] = f.folder("l")
	}, reason.SharedWith},
	"another osimage has that folder without saying so": {func(f *fake, _ *Pruner) {
		f.images["mine"]["rootimgdir"], f.images["mine"]["profile"] = "", "r.1"
	}, reason.SharedWith},
	"another osimage has a link to its packed file": {func(f *fake, _ *Pruner) {
		f.move("mine/rootimg.cpio.gz", "mine/other")
		f.link("../r.1/rootimg.cpio.gz", "mine/rootimg.cpio.gz")
	}, reason.SharedWith},
	"another osimage has a list in its folder": {func(f *fake, _ *Pruner) {
		f.write(f.folder("r.1")+"/a.pkglist", "vim")
		f.files["mine"] = map[string]string{"pkglist": f.folder("r.1") + "/a.pkglist"}
	}, reason.SharedWith},
	"its definition is gone": {func(f *fake, _ *Pruner) { delete(f.images, "r.1") }, reason.Undefined},
}

func (f *fake) move(from, to string) {
	if err := os.Rename(f.folder(from), f.folder(to)); err != nil {
		f.t.Fatal(err)
	}
}

func (f *fake) link(to, at string) {
	if err := os.Symlink(to, f.folder(at)); err != nil {
		f.t.Fatal(err)
	}
}

// Each of them is found when somebody looks, after they have said yes, and after the
// deletion was written down. Every time nothing is deleted.
func TestWhatKeepsAnImage(t *testing.T) {
	for what, c := range changes {
		t.Run(what, func(t *testing.T) {
			f, p := site(t)
			c.do(f, p)
			before := f.tree()
			o, stay := p.plan(t, Order{}, "r.1")
			if stay["r.1"] != c.want || len(o.Images) > 0 {
				t.Errorf("when somebody looks: got %q", stay["r.1"])
			}
			if !maps.Equal(f.tree(), before) {
				t.Error("something has changed")
			}

			f, p = site(t)
			o, _ = p.plan(t, Order{}, "r.1")
			c.do(f, p)
			f.kept(t, p, o, "after they have said yes", c.want)

			f, p = site(t)
			o, _ = p.plan(t, Order{}, "r.1")
			f.during = func(string) { // The second reading begins when it is written down.
				if d, _ := p.Store.Deletion("r.1"); d != nil {
					f.during = nil
					c.do(f, p)
				}
			}
			f.kept(t, p, o, "after it was written down", c.want)
			if f.during != nil {
				t.Error("nothing was read again")
			}
		})
	}
}

// What nodes could go back to is let go when somebody says so, and when a later rollout
// has taken its place.
func TestTheWayBackIsGivenUp(t *testing.T) {
	f, p := site(t)
	rolled(f, p, rollout.Node{To: "x", Had: "r.1", Ran: "r.1"}, rollout.Ready)
	if o, stay := p.plan(t, Order{NoWay: true}, "r.1"); o.names() != "r.1" {
		t.Errorf("%s would go, and %v stay", o.names(), stay)
	}
	rolled(f, p, rollout.Node{To: "z", Had: "x", Ran: "x"}, rollout.Ready)
	o, stay := p.plan(t, Order{}, "r.1")
	if o.names() != "r.1" {
		t.Fatalf("%s would go, and %v stay", o.names(), stay)
	}
	if k := p.run(t, t.Context(), o); k.Result != task.OK {
		t.Errorf("got %+v", k)
	}
}

// An image that rmimage would go wrong with stays, and the others go all the same.
func TestAnOddOneStaysAlone(t *testing.T) {
	f, p := site(t)
	f.move("r.1", "elsewhere") // Its disk was full.
	if err := os.Symlink(f.folder("elsewhere"), f.folder("r.1")); err != nil {
		t.Fatal(err)
	}
	if o, stay := p.plan(t, Order{}); o.names() != "r.2" || stay["r.1"] != reason.NoRealFolder {
		t.Errorf("%s would go, and %v stay", o.names(), stay)
	}
}

// Nobody would have the same meaning by these names as xCAT.
func TestNamesThatAreNotPlain(t *testing.T) {
	for _, name := range []string{"a/b", "a+b", "a@b", "a%b", "a:b", ".a", "a b", "-a"} {
		f, p := site(t)
		f.images[name] = maps.Clone(f.images["mine"])
		if _, stay := p.plan(t, Order{}, name); stay[name] != reason.NotPlain {
			t.Errorf("%q: got %v", name, stay)
		}
	}
}

// What nodes load is asked about, too, and not only the folder.
func TestWhoIsAskedAbout(t *testing.T) {
	f, p := site(t)
	var asked []string
	p.Users = func(_ context.Context, folders ...string) ([]string, error) {
		asked = append(asked, folders...)
		return nil, nil
	}
	if o, _ := p.plan(t, Order{}, "r.1"); o.Images[0].Copies != f.dir+"/tftpboot/xcat/osimage/r.1" {
		t.Errorf("got %+v", o.Images[0])
	}
	if want := []string{f.folder("r.1"), f.dir + "/tftpboot/xcat/osimage/r.1"}; !slices.Equal(asked, want) {
		t.Errorf("asked about %v", asked)
	}
}

// kept makes sure that an order comes to nothing.
func (f *fake) kept(t *testing.T, p *Pruner, o Order, when, want string) {
	t.Helper()
	if len(o.Images) != 1 {
		t.Fatalf("%s: %s would go", when, o.names())
	}
	k := p.run(t, t.Context(), o)
	if k.Result != task.Broke || code(k.Err) != want {
		t.Errorf("%s: got %s, %v, want %s", when, k.Result, k.Err, want)
	}
	if len(f.did) > 0 {
		t.Errorf("%s: did %v", when, f.did)
	}
	if d, err := p.Store.Deletion("r.1"); d != nil || err != nil {
		t.Errorf("%s: it is still written down: %+v, %v", when, d, err)
	}
}

// What somebody was shown is what goes, and nothing that came in its place.
func TestWhatIsNotAsItWasShownStays(t *testing.T) {
	for what, do := range map[string]func(f *fake){
		"another folder has its name": func(f *fake) {
			f.move("r.1", "old")
			f.put("r.1")
		},
		"it was packed again":  func(f *fake) { f.write(f.folder("r.1")+"/rootimg.cpio.gz", "id-new") },
		"a file came to it":    func(f *fake) { f.write(f.folder("r.1")+"/rootimg.cpio.gz.bak", "mine") },
		"its folder was moved": func(f *fake) { f.move("r.1", "r.9"); f.images["r.1"]["rootimgdir"] = f.folder("r.9") },
		// These look the same by the names of the files and by the number.
		"another kernel": func(f *fake) { f.write(f.folder("r.1")+"/kernel", "k2") },
		"another rootimg": func(f *fake) {
			f.move("r.1/rootimg", "old")
			f.write(f.folder("r.1")+"/rootimg/etc/os-release", "os")
			f.write(f.folder("r.1")+"/rootimg/bin/sh", "sh")
		},
		"more in its rootimg": func(f *fake) { f.write(f.folder("r.1")+"/rootimg/opt/new", "new") },
	} {
		f, p := site(t)
		o, _ := p.plan(t, Order{}, "r.1")
		time.Sleep(20 * time.Millisecond) // The clock of the files is not that fine.
		do(f)
		before := f.tree()
		f.kept(t, p, o, what, reason.Replaced)
		if !maps.Equal(f.tree(), before) {
			t.Errorf("%s: something has changed", what)
		}
	}
}

// The last look is at what rmimage itself goes by.
func TestTheLastMoment(t *testing.T) {
	for what, do := range map[string]func(f *fake){
		"the definition goes":      func(f *fake) { delete(f.images, "r.1") },
		"it gets another folder":   func(f *fake) { f.images["r.1"]["rootimgdir"] = f.folder("mine") },
		"it gets none":             func(f *fake) { f.images["r.1"]["rootimgdir"] = "" },
		"its osarch changes":       func(f *fake) { f.images["r.1"]["osarch"] = "s390x" },
		"its folder is another":    func(f *fake) { f.move("r.1", "old"); f.put("r.1") },
		"its folder goes":          func(f *fake) { f.move("r.1", "old") },
		"its rootimg goes":         func(f *fake) { f.move("r.1/rootimg", "old") },
		"xCAT does not answer any": func(f *fake) { f.fail["definition"] = errors.New("no xcatd") },
	} {
		f, p := site(t)
		o, _ := p.plan(t, Order{}, "r.1", "r.2")
		f.during = func(step string) {
			if step == "definition" {
				f.during = nil
				do(f)
			}
		}
		k := p.run(t, t.Context(), o)
		if k.Result != task.Broke || slices.Contains(f.did, "rmimage r.1") || slices.Contains(f.did, "rmdef r.1") {
			t.Errorf("%s: got %s, %v, did %v", what, k.Result, k.Err, f.did)
		}
		if d, err := p.Store.Deletion("r.1"); d != nil || err != nil {
			t.Errorf("%s: it is still written down: %+v, %v", what, d, err)
		}
	}
}

// What cannot be read keeps everything, whenever it happens.
func TestWhatIsNotKnownKeepsEverything(t *testing.T) {
	broken := errors.New("it cannot be read")
	for what, do := range map[string]func(f *fake, p *Pruner){
		"the rmimage is one that nobody has read": func(f *fake, _ *Pruner) {
			f.fail["rmimage.pm"] = reason.New(reason.OtherRmimage, "1a")
		},
		"the site table":    func(f *fake, _ *Pruner) { f.fail["site"] = broken },
		"the osimages":      func(f *fake, _ *Pruner) { f.fail["images"] = broken },
		"their files":       func(f *fake, _ *Pruner) { f.fail["others"] = broken },
		"the nodes":         func(f *fake, _ *Pruner) { f.fail["nodes"] = broken },
		"the assignments":   func(f *fake, _ *Pruner) { f.fail["given"] = broken },
		"the boot files":    func(f *fake, _ *Pruner) { f.fail["boot files"] = broken },
		"who uses a folder": func(f *fake, _ *Pruner) { f.fail["users"] = broken },
		"there are no nodes": func(f *fake, _ *Pruner) {
			f.nodes = nil
		},
		"a node is silent":              func(f *fake, _ *Pruner) { f.power["cn2"] = fact.Unknown[bool](broken) },
		"a node is on and silent":       func(f *fake, _ *Pruner) { f.power["cn2"] = fact.Some(true) },
		"a node does not say its image": func(f *fake, _ *Pruner) { f.running["cn1"] = fact.Some(state.Running{BootID: "b"}) },
		"a node has its root elsewhere": func(f *fake, _ *Pruner) {
			f.running["cn1"] = fact.Some(state.Running{Root: state.Root{Folder: "/vol/r", Server: "nas"}})
		},
		"a pattern of an empty group": func(f *fake, _ *Pruner) { f.given = append(f.given, spare.Given{To: "gpu", Pattern: true}) },
		"boot files are elsewhere": func(f *fake, _ *Pruner) {
			f.site["sharedtftp"] = "0"
			f.nodes[0].ServiceNode, f.silent = "sn1", map[string]error{"sn1": errors.New("timed out")}
		},
		"boot files are on another server": func(f *fake, _ *Pruner) {
			f.site["sharedtftp"] = "0"
			f.nodes[0].ServiceNode, f.nodes[0].TFTPServer, f.silent = "sn2", "cn2", map[string]error{"cn2": errors.New("timed out")}
		},
		"a record of an image": func(f *fake, _ *Pruner) { f.write(f.dir+"/state/images/r.2.json", "{") },
		"a record of a deletion": func(f *fake, _ *Pruner) {
			f.write(f.dir+"/state/deletions/r.2.json", `{"format": 99, "name": "r.2"}`)
		},
		"a task": func(f *fake, p *Pruner) {
			k, err := p.Store.New(task.Plan{Kind: task.Build}, nil)
			if err != nil {
				panic(err)
			}
			f.write(p.Store.Path(k.ID, "plan.json"), "{")
		},
	} {
		f, p := site(t)
		do(f, p)
		if found, err := p.Plan(t.Context(), nil, Order{}); err == nil {
			t.Errorf("%s: %+v would go", what, found.Images)
		}
		for _, when := range []string{"after they have said yes", "after it was written down"} {
			f, p := site(t)
			o, _ := p.plan(t, Order{})
			if when == "after they have said yes" {
				do(f, p)
			} else {
				f.during = func(string) {
					if d, _ := p.Store.Deletion("r.1"); d != nil {
						f.during = nil
						do(f, p)
					}
				}
			}
			k := p.run(t, t.Context(), o)
			// What the nodes say is not asked for again once a deletion is written down.
			asked := slices.Contains([]string{"a node is silent", "a node is on and silent", "a node does not say its image", "a node has its root elsewhere", "there are no nodes", "a pattern of an empty group"}, what)
			if when == "after it was written down" && asked {
				continue
			}
			if k.Result != task.Broke || len(k.Steps) != 1 || len(f.did) > 0 {
				t.Errorf("%s, %s: got %s after %d steps, did %v", what, when, k.Result, len(k.Steps), f.did)
			}
		}
	}
}

// A node that somebody vouches for may be silent. When it speaks, it is believed.
func TestWithout(t *testing.T) {
	f, p := site(t)
	f.power["cn2"] = fact.Some(true)
	o, _ := p.plan(t, Order{Without: map[string]bool{"cn2": true}})
	if o.names() != "r.1 r.2" {
		t.Errorf("%s would go", o.names())
	}
	f.running["cn2"] = fact.Some(state.Running{ID: "id-r.1"})
	k := p.run(t, t.Context(), o)
	if code(k.Err) != reason.RunsOn || !slices.Equal(f.did, []string{"rmimage r.2", "rmdef r.2"}) {
		t.Errorf("got %v, did %v", k.Err, f.did)
	}
}

func TestBootFilesOfNodesThatAreGone(t *testing.T) {
	f, p := site(t)
	f.boots = append(f.boots, spare.Boot{Path: "old", Stale: true, Text: "r.1"})
	if _, stay := p.plan(t, Order{}); stay["r.1"] != reason.InBootFile {
		t.Errorf("got %v", stay)
	}
	if o, _ := p.plan(t, Order{Stale: true}); o.names() != "r.1 r.2" {
		t.Errorf("%s would go", o.names())
	}
	f.boots[1].Stale = false
	if _, stay := p.plan(t, Order{Stale: true}); stay["r.1"] != reason.InBootFile {
		t.Errorf("got %v", stay)
	}
}

// What somebody has done by hand is nowhere else.
func TestWhatSomebodyCanGoOnWithNeedsItsName(t *testing.T) {
	f, p := site(t)
	r, err := p.Store.Image("r.1")
	if err != nil {
		t.Fatal(err)
	}
	r.Kind, r.Copied, r.Whole, r.ID = task.Commit, noon, time.Time{}, ""
	if err := p.Store.SaveImage(r); err != nil {
		t.Fatal(err)
	}
	f.drop("r.1/rootimg.cpio.gz")
	if o, stay := p.plan(t, Order{}); o.names() != "r.2" || stay["r.1"] != reason.Continues {
		t.Errorf("%s would go, and %v stay", o.names(), stay)
	}
	if o, _ := p.plan(t, Order{}, "r.1"); o.names() != "r.1" {
		t.Error("it stays when it is named")
	}
	r.Copied = r.Whole // One that nothing was copied to yet has nothing to go on with.
	if err := p.Store.SaveImage(r); err != nil {
		t.Fatal(err)
	}
	if o, _ := p.plan(t, Order{}); o.names() != "r.1 r.2" {
		t.Errorf("%s would go", o.names())
	}
}

// One program in one of the folders keeps that image and no other.
func TestOneOfThemIsUsed(t *testing.T) {
	_, p := site(t)
	r, err := p.Store.Image("r.2")
	if err != nil {
		t.Fatal(err)
	}
	sleeper(t, r.Folder)
	if o, stay := p.plan(t, Order{}); o.names() != "r.1" || stay["r.2"] != reason.StillUsed {
		t.Errorf("%s would go, and %v stay", o.names(), stay)
	}
}

// What was made here is not touched without its name once somebody has touched it.
func TestWhatSomebodyHasTouchedNeedsItsName(t *testing.T) {
	for what, do := range map[string]func(f *fake, p *Pruner){
		"it was packed again": func(f *fake, _ *Pruner) { f.write(f.folder("r.1")+"/rootimg.cpio.gz", "id-new") },
		"it cannot be read":   func(f *fake, _ *Pruner) { f.write(f.folder("r.1")+"/rootimg.cpio.gz", "") },
		"it has another folder": func(f *fake, _ *Pruner) {
			f.move("r.1", "old")
			f.put("r.1")
		},
		"somebody keeps a file there": func(f *fake, _ *Pruner) { f.write(f.folder("r.1")+"/rootimg.cpio.gz.bak", "mine") },
	} {
		f, p := site(t)
		do(f, p)
		if o, stay := p.plan(t, Order{}); o.names() != "r.2" || stay["r.1"] != reason.Touched {
			t.Errorf("%s: %s would go, and %v stay", what, o.names(), stay)
		}
		if o, _ := p.plan(t, Order{}, "r.1"); o.names() != "r.1" {
			t.Errorf("%s: it stays when it is named", what)
		}
	}
	_, p := site(t)
	r, err := p.Store.Image("r.1")
	if err != nil {
		t.Fatal(err)
	}
	r.Kind = "import"
	if err := p.Store.SaveImage(r); err != nil {
		t.Fatal(err)
	}
	if o, _ := p.plan(t, Order{}); o.names() != "r.2" {
		t.Errorf("of images that were brought, %s would go", o.names())
	}
}

// rmimage ends with 0 and has left something: the definition stays, and so do the images
// after it. The next one goes on where this one has stopped.
func TestHalfAnImage(t *testing.T) {
	for _, left := range []string{"rootimg", "rootimg.cpio.gz", "kernel", "r.1"} { // The last one is what nodes load.
		f, p := site(t)
		o, _ := p.plan(t, Order{})
		f.leaves = []string{left}
		k := p.run(t, t.Context(), o)
		if k.Result != task.Broke || code(k.Err) != reason.HalfGone || len(k.Steps) != 1 || !slices.Equal(f.did, []string{"rmimage r.1"}) {
			t.Errorf("%s: got %s, %v after %d steps, did %v", left, k.Result, k.Err, len(k.Steps), f.did)
		}
		if goes, err := p.Store.Deleting("r.1"); !goes || err != nil {
			t.Errorf("%s: it can still be used: %v", left, err)
		}
		f.leaves, f.did = nil, nil
		o, stay := p.plan(t, Order{})
		if left != "rootimg" {
			// Without a rootimg rmimage would do harm, so somebody has to delete the rest.
			if stay["r.1"] != reason.NoRootimg {
				t.Errorf("%s: got %v", left, stay)
			}
			continue
		}
		if !o.Images[0].Rest || o.Images[0].Name != "r.1" {
			t.Fatalf("it is not gone on with: %+v", o.Images[0])
		}
		if k := p.run(t, t.Context(), o); k.Result != task.OK || !slices.Equal(f.did, []string{"rmimage r.1", "rmdef r.1", "rmimage r.2", "rmdef r.2"}) {
			t.Errorf("got %s, %v, did %v", k.Result, k.Err, f.did)
		}
	}
}

// One that said no has done nothing, and one that failed at the end has done all.
func TestHowRmimageEndsIsNotWhatItDid(t *testing.T) {
	f, p := site(t)
	o, _ := p.plan(t, Order{})
	before := f.tree()
	f.refuses = true
	k := p.run(t, t.Context(), o)
	if k.Result != task.Broke || len(k.Steps) != 2 || !maps.Equal(f.tree(), before) {
		t.Errorf("got %s, %v after %d steps", k.Result, k.Err, len(k.Steps))
	}
	if d, err := p.Store.Deletion("r.1"); d != nil || err != nil {
		t.Errorf("it is still written down: %+v, %v", d, err)
	}

	f.refuses, f.did = false, nil
	f.fail["rmimage"] = errors.New("rmimage ended with 1")
	if k := p.run(t, t.Context(), o); k.Result != task.OK || !maps.Equal(f.tree(), without(before, "r.1", "r.2")) {
		t.Errorf("got %s, %v", k.Result, k.Err)
	}
}

// It says that it did nothing, and that is not so.
func TestARefusalThatIsNone(t *testing.T) {
	for what, do := range map[string]func(f *fake){
		"a file is gone":          func(f *fake) { f.drops("r.1/kernel") },
		"its number is gone":      func(f *fake) { f.drops("r.1/rootimg.cpio.gz") },
		"something in it is gone": func(f *fake) { f.move("r.1/rootimg/bin", "x") },
		"its rootimg is gone":     func(f *fake) { f.move("r.1/rootimg", "x") },
		"its rootimg is another": func(f *fake) {
			f.move("r.1/rootimg", "x")
			f.write(f.folder("r.1")+"/rootimg/a/b", "")
			f.write(f.folder("r.1")+"/rootimg/c/d", "")
		},
		"its folder is another one": func(f *fake) { f.move("r.1", "x"); f.put("r.1") },
	} {
		f, p := site(t)
		o, _ := p.plan(t, Order{})
		f.refuses = true
		f.during = func(at string) {
			if at == "refused" {
				f.during = nil
				do(f)
			}
		}
		k := p.run(t, t.Context(), o)
		if len(k.Steps) != 1 || code(k.Err) != reason.HalfGone {
			t.Errorf("%s: got %v after %d steps", what, k.Err, len(k.Steps))
		}
		if d, err := p.Store.Deletion("r.1"); !d.Half() || err != nil {
			t.Errorf("%s: kept is %+v, %v", what, d, err)
		}
	}
}

// From above the image looks whole, and it is not.
func TestAnRmimageThatDies(t *testing.T) {
	f, p := site(t)
	o, _ := p.plan(t, Order{})
	f.dies = true
	k := p.run(t, t.Context(), o)
	if code(k.Err) != reason.HalfGone || len(k.Steps) != 1 {
		t.Errorf("got %v after %d steps", k.Err, len(k.Steps))
	}
	if goes, err := p.Store.Deleting("r.1"); !goes || err != nil {
		t.Errorf("it can still be used: %v", err)
	}
}

func TestADefinitionThatStays(t *testing.T) {
	f, p := site(t)
	o, _ := p.plan(t, Order{})
	f.fail["rmdef"] = errors.New("rmdef ended with 1")
	k := p.run(t, t.Context(), o)
	if code(k.Err) != reason.NotGone || len(k.Steps) != 1 {
		t.Errorf("got %v after %d steps", k.Err, len(k.Steps))
	}
	delete(f.fail, "rmdef")
	f.did = nil
	o, _ = p.plan(t, Order{})
	if k := p.run(t, t.Context(), o); k.Result != task.OK || !slices.Equal(f.did, []string{"rmdef r.1", "rmimage r.2", "rmdef r.2"}) {
		t.Errorf("got %s, %v, did %v", k.Result, k.Err, f.did)
	}
	if _, err := os.Lstat(f.folder("r.1")); err == nil {
		t.Error("its folder is still there")
	}
}

// The process was killed. Whatever was left, the next one does what is missing, or says
// what somebody has to look at.
func TestGoingOn(t *testing.T) {
	for _, c := range []struct {
		what string
		do   func(f *fake, d *image.Deletion)
		did  []string
		stay string
	}{
		{"nothing was done yet", func(_ *fake, d *image.Deletion) { d.Began = d.Gone }, []string{"rmimage r.1", "rmdef r.1"}, ""},
		{"all is there", func(*fake, *image.Deletion) {}, []string{"rmimage r.1", "rmdef r.1"}, ""},
		{"its number is gone", func(f *fake, _ *image.Deletion) { f.move("r.1/rootimg.cpio.gz", "x") }, []string{"rmimage r.1", "rmdef r.1"}, ""},
		{"only its rootimg is gone", func(f *fake, _ *image.Deletion) { f.move("r.1/rootimg", "x") }, nil, reason.NoRootimg},
		{"all but the definition and the folder", func(f *fake, _ *image.Deletion) { f.empty("r.1") }, []string{"rmdef r.1"}, ""},
		// The folder goes after the definition, so somebody has defined it again.
		{"all but the definition", func(f *fake, _ *image.Deletion) { f.empty("r.1"); f.drop("r.1") }, nil, reason.Touched},
		{"there never was a folder", func(f *fake, d *image.Deletion) { f.empty("r.1"); f.drop("r.1"); d.Ident = image.Ident{} }, []string{"rmdef r.1"}, ""},
		{"files that older versions leave", func(f *fake, d *image.Deletion) {
			f.empty("r.1")
			f.write(f.folder("r.1")+"/rootimg-statelite.gz", "x")
			d.Files, d.Changed = append(d.Files, "rootimg-statelite.gz"), time.Now()
		}, []string{"rmdef r.1"}, ""},
		{"all but the folder", func(f *fake, _ *image.Deletion) { f.empty("r.1"); delete(f.images, "r.1") }, nil, ""},
		{"it was to be undefined, and defined again", func(f *fake, d *image.Deletion) { f.empty("r.1"); d.Undefined = time.Now() }, nil, reason.Touched},
		{"it was undefined", func(f *fake, d *image.Deletion) {
			f.empty("r.1")
			delete(f.images, "r.1")
			d.Undefined = time.Now()
		}, nil, ""},
		{"all, and nobody wrote it down", func(f *fake, _ *image.Deletion) { f.empty("r.1"); f.drop("r.1"); delete(f.images, "r.1") }, nil, ""},
		{"the definition, and the files are there", func(f *fake, _ *image.Deletion) { delete(f.images, "r.1") }, nil, reason.Orphan},
		{"another folder has the name", func(f *fake, _ *image.Deletion) { f.move("r.1", "x"); f.put("r.1") }, nil, reason.Touched},
		{"the definition has another folder", func(f *fake, _ *image.Deletion) {
			f.move("r.1", "x")
			f.images["r.1"]["rootimgdir"] = f.folder("x")
		}, nil, reason.Touched},
		{"it was assigned to a node", func(f *fake, _ *image.Deletion) {
			f.given = append(f.given, spare.Given{To: "cn1", Image: "r.1"})
		}, nil, reason.GivenTo},
	} {
		f, p := site(t)
		d := f.begun("r.1")
		c.do(f, d)
		if err := p.Store.SaveDeletion(d); err != nil {
			t.Fatal(err)
		}
		o, stay := p.plan(t, Order{})
		if stay["r.1"] != c.stay {
			t.Errorf("%s: got %v", c.what, stay)
			continue
		}
		o.Images = slices.DeleteFunc(o.Images, func(i *Item) bool { return i.Name != "r.1" })
		if c.stay != "" {
			continue
		}
		if k := p.run(t, t.Context(), o); k.Result != task.OK || !slices.Equal(f.did, c.did) {
			t.Errorf("%s: got %s, %v, did %v", c.what, k.Result, k.Err, f.did)
		}
		if left, err := os.ReadDir(f.folder("r.1")); err == nil && len(left) != 1 || f.images["r.1"] != nil {
			t.Errorf("%s: something is still there", c.what)
		}
		if d, err := p.Store.Deletion("r.1"); err != nil || d.Gone.IsZero() || d.ID != "id-r.1" {
			t.Errorf("%s: kept is %+v, %v", c.what, d, err)
		}
	}
}

// begun is what is written down about an image before anything of it is gone.
func (f *fake) begun(name string) *image.Deletion {
	files, err := disk.Look(f.folder(name), "none")
	if err != nil {
		f.t.Fatal(err)
	}
	return &image.Deletion{Changed: files.Changed, Name: name, Folder: f.folder(name), Ident: know(f.t, f.folder(name)), Rootimg: know(f.t, f.folder(name)+"/rootimg"), In: 2, ID: "id-" + name,
		Files: []string{"initrd-stateless.gz", "kernel", "rootimg.cpio.gz", "rootimg.cpio.gz.sha256"}, Began: time.Now()}
}

// Somebody has made an image again, where a part of the one before was gone. It is not what
// is left of that one.
func TestMadeAgain(t *testing.T) {
	for _, c := range []struct {
		what string
		do   func(f *fake)
		name string // What it would take to delete it.
	}{
		{"packed again", func(f *fake) { f.write(f.folder("mine")+"/rootimg.cpio.gz", "id-new") }, "mine"},
		{"packed again, and nobody can read its number", func(f *fake) { f.write(f.folder("mine")+"/rootimg.cpio.gz", "") }, "mine"},
		{"another kernel, and not packed yet", func(f *fake) { f.drops("mine/rootimg.cpio.gz"); f.write(f.folder("mine")+"/kernel", "new") }, "mine"},
		{"another rootimg", func(f *fake) { f.move("mine/rootimg", "x"); f.write(f.folder("mine")+"/rootimg/etc/os-release", "new") }, "mine"},
		{"more in its rootimg", func(f *fake) { f.write(f.folder("mine")+"/rootimg/opt/new", "new") }, "mine"},
		{"only defined again", func(f *fake) { f.empty("mine"); f.drop("mine") }, "mine"},
		{"defined with another folder", func(f *fake) { f.move("mine", "x"); f.images["mine"]["rootimgdir"] = f.folder("x") }, "mine"},
	} {
		f, p := site(t)
		if err := p.Store.SaveDeletion(f.begun("mine")); err != nil {
			t.Fatal(err)
		}
		time.Sleep(20 * time.Millisecond) // The clock of the files is not that fine.
		c.do(f)
		if o, stay := p.plan(t, Order{}); o.names() != "r.1 r.2" || stay["mine"] != "" {
			t.Errorf("%s: %s would go, and %v stay", c.what, o.names(), stay)
		}
		o, stay := p.plan(t, Order{}, "mine")
		if o.names() != c.name || len(o.Images) > 0 && o.Images[0].Rest {
			t.Errorf("%s: with its name %s would go, and %v stay", c.what, o.names(), stay)
			continue
		}
		if k := p.run(t, t.Context(), o); k.Result != task.OK || f.images["mine"] != nil {
			t.Errorf("%s: got %s, %v", c.what, k.Result, k.Err)
		}
	}
}

// What is on record about an image that was made again is forgotten, and so is what a
// process has written down that ended before it did anything.
func TestOldMarksAreForgotten(t *testing.T) {
	f, p := site(t)
	again, half, never := f.begun("mine"), f.begun("r.4"), f.begun("r.3")
	never.Began = time.Time{}
	for _, d := range []*image.Deletion{again, half, never} {
		if err := p.Store.SaveDeletion(d); err != nil {
			t.Fatal(err)
		}
	}
	time.Sleep(20 * time.Millisecond)
	f.move("mine/rootimg", "x")
	f.write(f.folder("mine")+"/rootimg/bin/sh", "sh")
	f.write(f.folder("mine")+"/rootimg.cpio.gz", "id-new")
	// r.3 is still one of the last two, and r.4 no more.
	o, stay := p.plan(t, Order{})
	if o.names() != "r.1" || stay["r.3"] != reason.IsNewest || stay["r.2"] != reason.IsNewest || stay["r.4"] != reason.GivenTo {
		t.Errorf("%s would go, and %v stay", o.names(), stay)
	}
	if k := p.run(t, t.Context(), o); k.Result != task.OK {
		t.Errorf("got %v", k.Err)
	}
	all, err := p.Store.Deletions()
	if err != nil || all["mine"] != nil || all["r.3"] != nil || !all["r.4"].Half() || all["r.1"].Gone.IsZero() {
		t.Errorf("kept is %v, %v", all, err)
	}
}

// What is left of an image is not whole again because somebody has packed it. Only another
// rootimg is.
func TestPackedFromWhatWasLeft(t *testing.T) {
	f, p := site(t)
	if err := p.Store.SaveDeletion(f.begun("mine")); err != nil {
		t.Fatal(err)
	}
	f.drops("mine/rootimg/bin/sh")
	time.Sleep(20 * time.Millisecond)
	f.write(f.folder("mine")+"/rootimg.cpio.gz", "id-new")
	o, _ := p.plan(t, Order{})
	if k := p.run(t, t.Context(), o); k.Result != task.OK {
		t.Fatal(k.Err)
	}
	if d, err := p.Store.Deletion("mine"); !d.Half() || err != nil {
		t.Errorf("it is said to be whole: %+v, %v", d, err)
	}
	f.move("mine/rootimg", "x")
	f.write(f.folder("mine")+"/rootimg/bin/sh", "sh")
	if o, _ = p.plan(t, Order{}, "r.3"); p.run(t, t.Context(), o).Result != task.OK {
		t.Error("r.3 did not go")
	}
	if d, err := p.Store.Deletion("mine"); d != nil || err != nil {
		t.Errorf("it is still said to be half gone: %+v, %v", d, err)
	}
}

// Somebody names an image that is half gone and that somebody has touched since. As long as
// nothing more is done to it, what is on record stays as it is.
func TestHalfGoneStaysOnRecord(t *testing.T) {
	for what, do := range map[string]func(f *fake, p *Pruner){
		"something cannot be read again": func(f *fake, p *Pruner) {
			f.during = func(at string) {
				if at == "users" { // It is the last thing that is asked before the second reading.
					f.fail["site"] = errors.New("no xcatd")
				}
			}
		},
		"the folder is used": func(f *fake, _ *Pruner) { f.users = []string{"vim (7)"} },
		"rmimage refuses":    func(f *fake, _ *Pruner) { f.refuses = true },
		"it gets another folder meanwhile": func(f *fake, _ *Pruner) {
			f.during = func(at string) {
				if at == "definition" {
					f.images["mine"]["rootimgdir"] = f.folder("r.1")
				}
			}
		},
	} {
		f, p := site(t)
		d := f.begun("mine")
		if err := p.Store.SaveDeletion(d); err != nil {
			t.Fatal(err)
		}
		time.Sleep(20 * time.Millisecond)
		f.write(f.folder("mine")+"/kernel", "touched")
		o, stay := p.plan(t, Order{}, "mine")
		if o.names() != "mine" || o.Images[0].Rest {
			t.Fatalf("%s: %s would go, and %v stay", what, o.names(), stay)
		}
		do(f, p)
		if k := p.run(t, t.Context(), o); k.Result != task.Broke {
			t.Errorf("%s: got %s", what, k.Result)
		}
		now, err := p.Store.Deletion("mine")
		if err != nil || !now.Half() || !now.Began.Equal(d.Began) || !now.Changed.Equal(d.Changed) {
			t.Errorf("%s: kept is %+v, %v", what, now, err)
		}
	}
}

// The name of an image that is gone was given to another one, and that one stays.
func TestTheNameOfOneThatIsGone(t *testing.T) {
	f, p := site(t)
	d := f.begun("mine")
	d.Gone = noon
	if err := p.Store.SaveDeletion(d); err != nil {
		t.Fatal(err)
	}
	o, _ := p.plan(t, Order{}, "mine")
	f.refuses = true
	if k := p.run(t, t.Context(), o); k.Result != task.Broke {
		t.Errorf("got %s", k.Result)
	}
	if now, err := p.Store.Deletion("mine"); err != nil || now == nil || !now.Gone.Equal(noon) {
		t.Errorf("kept is %+v, %v", now, err)
	}
	f.refuses = false
	if k := p.run(t, t.Context(), o); k.Result != task.OK {
		t.Errorf("got %s", k.Result)
	}
	if now, err := p.Store.Deletion("mine"); err != nil || now == nil || !now.Gone.After(noon) || now.Undefined.IsZero() {
		t.Errorf("kept is %+v, %v", now, err)
	}
}

func (f *fake) drops(file string) {
	if err := os.Remove(f.folder(file)); err != nil {
		f.t.Fatal(err)
	}
}

func (f *fake) empty(name string) {
	files := []string{filepath.Join(f.dir, "tftpboot/xcat/osimage", name)}
	found, err := os.ReadDir(f.folder(name))
	if err != nil {
		f.t.Fatal(err)
	}
	for _, d := range found { // The folder itself stays the one that it was.
		files = append(files, filepath.Join(f.folder(name), d.Name()))
	}
	for _, file := range files {
		if err := os.RemoveAll(file); err != nil {
			f.t.Fatal(err)
		}
	}
}

func (f *fake) drop(name string) {
	if err := os.Remove(f.folder(name)); err != nil {
		f.t.Fatal(err)
	}
}

// Somebody stops it while rmimage runs: that image goes to its end, and the next stays.
func TestStoppedInTheMiddle(t *testing.T) {
	f, p := site(t)
	o, _ := p.plan(t, Order{})
	before := f.tree()
	ctx, stop := context.WithCancel(t.Context())
	f.during = func(step string) {
		if step == "rmimage" {
			stop()
		}
	}
	k := p.run(t, ctx, o)
	if k.Result == task.OK || !maps.Equal(f.tree(), without(before, "r.1")) || !slices.Equal(f.did, []string{"rmimage r.1", "rmdef r.1"}) {
		t.Errorf("got %s, %v, did %v", k.Result, k.Err, f.did)
	}
	// While the nodes are asked, nothing is done yet.
	f, p = site(t)
	o, _ = p.plan(t, Order{})
	ctx, stop = context.WithCancel(t.Context())
	f.during = func(step string) {
		if step == "running" {
			stop()
		}
	}
	if k := p.run(t, ctx, o); k.Result == task.OK || len(f.did) > 0 || len(k.Steps) != 1 {
		t.Errorf("got %s, did %v", k.Result, f.did)
	}
}

// Somebody asks to stop it while rmimage runs. What came of that is worth more than who
// asked: half an image, or nodes that will not start.
func TestAskedToStopWhileItFails(t *testing.T) {
	for _, c := range []struct {
		do   func(f *fake)
		want string
	}{
		{func(f *fake) { f.leaves = []string{"rootimg"} }, reason.HalfGone},
		{func(f *fake) { f.given = append(f.given, spare.Given{To: "cn1", Image: "r.1"}) }, reason.GivenLate},
		{func(f *fake) {
			f.given = append(f.given, spare.Given{To: "cn1 (chain)", Table: true, Words: "osimage=r.1"})
		}, reason.GivenLate},
		{func(f *fake) { f.fail["given"] = errors.New("no answer") }, reason.GoneUnseen},
		{func(*fake) {}, reason.Aborted},
	} {
		f, p := site(t)
		o, _ := p.plan(t, Order{})
		f.during = func(at string) {
			if at != "rmimage" {
				return
			}
			f.during = nil
			c.do(f)
			if _, err := p.Store.Ask(p.Task, store.Request{What: work.Abort, By: "me", At: time.Now()}); err != nil {
				t.Error(err)
			}
			for { // Until it is read.
				events, err := p.Store.Events(p.Task)
				if err != nil {
					t.Error(err)
				}
				if err != nil || task.Fold(events).Asked != "" {
					break
				}
				time.Sleep(50 * time.Millisecond)
			}
		}
		k := p.run(t, t.Context(), o)
		if code(k.Err) != c.want || len(k.Steps) != 1 || (k.Result == task.Stopped) != (c.want == reason.Aborted) {
			t.Errorf("%s: got %s, %v after %d steps", c.want, k.Result, k.Err, len(k.Steps))
		}
	}
}

// rmimage said no because somebody packs the image, and that changes its files.
func TestPackedWhileItIsRefused(t *testing.T) {
	f, p := site(t)
	o, _ := p.plan(t, Order{})
	f.refuses = true
	f.during = func(at string) {
		if at == "refused" {
			f.during = nil
			time.Sleep(20 * time.Millisecond)
			f.write(f.folder("r.1")+"/rootimg.cpio.gz", "id-new")
		}
	}
	k := p.run(t, t.Context(), o)
	if len(k.Steps) != 2 || code(k.Steps[0].Err) != reason.Replaced {
		t.Errorf("got %v after %d steps", k.Err, len(k.Steps))
	}
	if d, err := p.Store.Deletion("r.1"); d != nil || err != nil {
		t.Errorf("it is still written down: %+v, %v", d, err)
	}
}

// While rmimage works, somebody gives the name to another folder.
func TestADefinitionOfSomebodyElse(t *testing.T) {
	f, p := site(t)
	o, _ := p.plan(t, Order{})
	f.during = func(at string) {
		if at == "rmimage" {
			f.during = func(at string) {
				if at == "definition" {
					f.images["r.1"]["rootimgdir"] = f.folder("mine")
				}
			}
		}
	}
	k := p.run(t, t.Context(), o)
	if code(k.Err) != reason.Replaced || f.images["r.1"] == nil || !slices.Equal(f.did, []string{"rmimage r.1", "rmimage r.2", "rmdef r.2"}) {
		t.Errorf("got %v, did %v", k.Err, f.did)
	}
	// The files are gone, and the name is that of another image now.
	if goes, err := p.Store.Deleting("r.1"); goes || err != nil {
		t.Errorf("it is still being deleted: %v", err)
	}
	if _, err := os.Lstat(f.folder("r.1")); err == nil {
		t.Error("its folder is still there")
	}
}

// Somebody changes an image by hand: that one stays, and the next goes.
func TestAnImageThatIsWorkedAtStays(t *testing.T) {
	f, p := site(t)
	o, _ := p.plan(t, Order{})
	lock, err := p.Store.Alone("r.1")
	if err != nil {
		t.Fatal(err)
	}
	defer lock.Release()
	k := p.run(t, t.Context(), o)
	if code(k.Err) != reason.Busy || !slices.Equal(f.did, []string{"rmimage r.2", "rmdef r.2"}) {
		t.Errorf("got %v, did %v", k.Err, f.did)
	}
}

// A program that has the folder open is seen in the real /proc.
func TestAFileThatIsOpen(t *testing.T) {
	_, p := site(t)
	r, err := p.Store.Image("r.1")
	if err != nil {
		t.Fatal(err)
	}
	c := sleeper(t, filepath.Join(r.Folder, "rootimg"))
	if _, stay := p.plan(t, Order{}); stay["r.1"] != reason.StillUsed {
		t.Errorf("got %v", stay)
	}
	c()
	if o, _ := p.plan(t, Order{}); o.names() != "r.1 r.2" {
		t.Errorf("%s would go", o.names())
	}
}

// Nodes that were given it while it was deleted are named.
func TestALateAssignment(t *testing.T) {
	f, p := site(t)
	o, _ := p.plan(t, Order{})
	f.during = func(step string) {
		if step == "rmdef" {
			f.during = nil
			f.given = append(f.given, spare.Given{To: "cn1", Image: "r.1"})
		}
	}
	k := p.run(t, t.Context(), o)
	if code(k.Err) != reason.GivenLate || len(k.Steps) != 2 || f.images["r.2"] != nil {
		t.Errorf("got %v after %d steps", k.Err, len(k.Steps))
	}
}

// Service nodes can start nodes with images, too, and have copies of them.
func TestServiceNodes(t *testing.T) {
	setup := func(t *testing.T, tftp, install string) (*fake, *Pruner) {
		f, p := site(t)
		f.nodes = append(f.nodes, cluster.Node{Name: "cn3", ServiceNode: "sn1,sn2", TFTPServer: "10.1.1.1"}, cluster.Node{Name: "cn4", ServiceNode: "10.0.0.1"}) // The last one is this machine.
		for _, n := range []string{"cn3", "cn4"} {
			f.power[n], f.running[n] = fact.Some(false), fact.Unknown[state.Running](nil)
		}
		f.site["sharedtftp"], f.site["installloc"] = tftp, install
		f.serves = map[string][]spare.Boot{"sn1": {{Path: "sn1:/tftpboot/xcat/xnba/nodes/cn3", Text: "xcat/osimage/r.2/kernel"}}}
		f.silent = map[string]error{}
		return f, p
	}
	unloads := func(f *fake) []string {
		all := slices.DeleteFunc(slices.Clone(f.did), func(l string) bool { return !strings.HasPrefix(l, "unload") })
		slices.Sort(all)
		return all
	}

	// Each has all files of its own.
	f, p := setup(t, "0", "")
	found, err := p.Plan(t.Context(), nil, Order{})
	if err != nil || !slices.Equal(found.Servers, []string{"sn1", "sn2"}) {
		t.Fatalf("got %+v, %v", found, err)
	}
	o, stay := p.plan(t, Order{})
	if o.names() != "r.1" || stay["r.2"] != reason.InBootFile {
		t.Errorf("%s would go, %v stay", o.names(), stay)
	}
	f.left = []string{"/install/netboot/os/x86_64/r.1/rootimg"}
	k := p.run(t, t.Context(), o)
	if k.Err != nil || !strings.Contains(k.Steps[0].Says, "sn2:/install/netboot/os/x86_64/r.1/rootimg") {
		t.Errorf("got %v, says %q", k.Err, k.Steps[0].Says)
	}
	if got := unloads(f); !slices.Equal(got, []string{"unload sn1 r.1 true 1", "unload sn2 r.1 true 1"}) {
		t.Errorf("did %v", got)
	}

	// One that does not say what it starts nodes with keeps everything.
	f.silent["sn2"] = reason.New(reason.SSH, "No route to host")
	if _, err := p.Plan(t.Context(), nil, Order{}); err == nil || err.Error() != "servers-unseen: sn2: No route to host" {
		t.Errorf("got %v", err)
	}

	// The boot files are here, and one that is off keeps nothing. Its copies go the next time.
	f, p = setup(t, "", "")
	f.silent["sn2"] = reason.New(reason.SSH, "No route to host")
	o, _ = p.plan(t, Order{})
	if o.names() != "r.1 r.2" {
		t.Errorf("%s would go", o.names())
	}
	k = p.run(t, t.Context(), o)
	if code(k.Err) != reason.CopiesStay || len(k.Steps) != 2 || k.Steps[0].Err == nil || k.Steps[0].Err.Error() != "copies-stay: sn2: No route to host" {
		t.Errorf("got %v, %+v", k.Err, k.Steps)
	}
	if got := unloads(f); !slices.Equal(got, []string{"unload sn1 r.1 true 0", "unload sn1 r.2 true 0"}) {
		t.Errorf("did %v", got)
	}
	f.silent, f.did = map[string]error{}, nil
	f.put("r.2") // Somebody has made that one again, and copied it.
	o, _ = p.plan(t, Order{})
	if o.names() != "r.1" || !o.Images[0].Only || !slices.Equal(o.Images[0].Far, []string{"sn2"}) {
		t.Fatalf("%s would go: %+v", o.names(), o.Images)
	}
	if k = p.run(t, t.Context(), o); k.Err != nil {
		t.Error(k.Err)
	}
	if !slices.Equal(f.did, []string{"unload sn2 r.1 true 0"}) {
		t.Errorf("did %v", f.did)
	}
	if o, _ = p.plan(t, Order{}); len(o.Images) > 0 {
		t.Errorf("%s would go again", o.names())
	}

	// Somebody gives it to a node between the question and the deletion: it is as good as made again.
	f, p = setup(t, "", "")
	f.silent["sn2"] = errors.New("timed out")
	o, _ = p.plan(t, Order{})
	p.run(t, t.Context(), o)
	f.silent, f.did = map[string]error{}, nil
	o, _ = p.plan(t, Order{})
	f.boots = append(f.boots, spare.Boot{Path: "/tftpboot/xcat/xnba/nodes/cn3", Text: "xcat/osimage/r.1/kernel"})
	if k = p.run(t, t.Context(), o); code(k.Err) != reason.InBootFile || !slices.Equal(f.did, []string{"unload sn2 r.2 true 0"}) {
		t.Errorf("got %v, did %v", k.Err, f.did)
	}

	// Between the two one is made again, and another osimage gets the folder of the other.
	f, p = setup(t, "", "")
	f.silent["sn2"] = errors.New("timed out")
	o, _ = p.plan(t, Order{})
	p.run(t, t.Context(), o)
	f.silent, f.did = map[string]error{}, nil
	if o, _ = p.plan(t, Order{}); len(o.Images) != 2 {
		t.Fatalf("%s would go", o.names())
	}
	f.put("r.1")
	f.images["r.1"]["rootimgdir"] = f.put("anew") // The kernels are found by the name alone.
	f.put("mine")
	f.images["mine"]["rootimgdir"] = f.folder("r.2")
	k = p.run(t, t.Context(), o)
	if len(k.Steps) != 2 || code(k.Steps[0].Err) != reason.Replaced || code(k.Steps[1].Err) != reason.Replaced || len(f.did) > 0 {
		t.Errorf("got %+v, did %v", k.Steps, f.did)
	}
	if o, _ = p.plan(t, Order{}); strings.Contains(o.names(), "r.2") {
		t.Errorf("%s would go", o.names())
	}

	// Only the kernels are their own, and then nothing is.
	f, p = setup(t, "0", "/install")
	o, _ = p.plan(t, Order{})
	p.run(t, t.Context(), o)
	if got := unloads(f); !slices.Equal(got, []string{"unload sn1 r.1 false 1", "unload sn2 r.1 false 1"}) {
		t.Errorf("did %v", got)
	}
	f, p = setup(t, "1", "/install")
	if found, err = p.Plan(t.Context(), nil, Order{}); err != nil || len(found.Servers) > 0 {
		t.Errorf("got %+v, %v", found, err)
	}
	o, _ = p.plan(t, Order{})
	if p.run(t, t.Context(), o); len(unloads(f)) > 0 {
		t.Errorf("did %v", f.did)
	}
}

// packimage has come to its end after somebody had stopped the build.
func TestPackedAfterTheBuildWasStopped(t *testing.T) {
	_, p := site(t)
	r, err := p.Store.Image("r.1")
	if err != nil {
		t.Fatal(err)
	}
	r.Whole, r.ID, r.Unpacked = time.Time{}, "", 0
	if err := p.Store.SaveImage(r); err != nil {
		t.Fatal(err)
	}
	if _, stay := p.plan(t, Order{}); stay["r.1"] != reason.PackedLate {
		t.Errorf("it stays for %q", stay["r.1"])
	}
	if o, _ := p.plan(t, Order{}, "r.1"); !slices.Contains(strings.Fields(o.names()), "r.1") {
		t.Errorf("by its name goes %q", o.names())
	}
	// One of which only a part was packed is like any other that has failed.
	r.Lacking = "id-r.1"
	if err := p.Store.SaveImage(r); err != nil {
		t.Fatal(err)
	}
	if o, stay := p.plan(t, Order{}); !slices.Contains(strings.Fields(o.names()), "r.1") {
		t.Errorf("goes %q, and it stays for %q", o.names(), stay["r.1"])
	}
}

// A node was assigned one image, ran another one, and was only assigned that. It can go back
// to the first.
func TestTheWayBackOfOneThatWasNotRestarted(t *testing.T) {
	f, p := site(t)
	rolled(f, p, rollout.Node{To: "r.4", Had: "r.1", Ran: "r.4", Stay: true}, rollout.Ready)
	if o, stay := p.plan(t, Order{}); slices.Contains(strings.Fields(o.names()), "r.1") {
		t.Errorf("goes %q, stays %v", o.names(), stay)
	}
}
