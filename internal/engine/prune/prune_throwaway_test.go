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
	"github.com/kanggu12/xcat-tower/internal/core/spare"
	"github.com/kanggu12/xcat-tower/internal/core/state"
	"github.com/kanggu12/xcat-tower/internal/core/task"
	"github.com/kanggu12/xcat-tower/internal/machine/disk"
)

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
	"a task works with it": {func(_ *fake, p *Pruner) {
		_, err := p.Store.New(task.Plan{Kind: "deploy", Images: []string{"r.1"}}, nil)
		if err != nil {
			panic(err)
		}
	}, reason.InTask},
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
	} {
		f, p := site(t)
		o, _ := p.plan(t, Order{}, "r.1")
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
			f.nodes[0].ServiceNode = "sn1"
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
		{"all but the definition", func(f *fake, _ *image.Deletion) { f.empty("r.1"); f.drop("r.1") }, []string{"rmdef r.1"}, ""},
		{"all but the folder", func(f *fake, _ *image.Deletion) { f.empty("r.1"); delete(f.images, "r.1") }, nil, ""},
		{"all, and nobody wrote it down", func(f *fake, _ *image.Deletion) { f.empty("r.1"); f.drop("r.1"); delete(f.images, "r.1") }, nil, ""},
		{"the definition, and the files are there", func(f *fake, _ *image.Deletion) { delete(f.images, "r.1") }, nil, reason.Orphan},
		{"another folder has the name", func(f *fake, _ *image.Deletion) { f.move("r.1", "x"); f.put("r.1") }, nil, reason.Replaced},
		{"the definition has another folder", func(f *fake, _ *image.Deletion) {
			f.move("r.1", "x")
			f.images["r.1"]["rootimgdir"] = f.folder("x")
		}, nil, reason.Replaced},
		{"it was assigned to a node", func(f *fake, _ *image.Deletion) {
			f.given = append(f.given, spare.Given{To: "cn1", Image: "r.1"})
		}, nil, reason.GivenTo},
	} {
		f, p := site(t)
		d := &image.Deletion{Name: "r.1", Folder: f.folder("r.1"), Ident: know(t, f.folder("r.1")), ID: "id-r.1", Files: []string{"kernel", "rootimg.cpio.gz"}, Began: noon}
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
		if _, err := os.Lstat(f.folder("r.1")); err == nil || f.images["r.1"] != nil {
			t.Errorf("%s: something is still there", c.what)
		}
		if d, err := p.Store.Deletion("r.1"); err != nil || d.Gone.IsZero() || d.ID != "id-r.1" {
			t.Errorf("%s: kept is %+v, %v", c.what, d, err)
		}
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

// Nodes of a service node that has the same boot files are no reason to stop.
func TestServiceNodes(t *testing.T) {
	f, p := site(t)
	f.nodes = append(f.nodes, cluster.Node{Name: "cn3", ServiceNode: "sn1"})
	f.power["cn3"], f.running["cn3"] = fact.Some(false), fact.Unknown[state.Running](nil)
	found, err := p.Plan(t.Context(), nil, Order{})
	if err != nil || !found.Served {
		t.Errorf("got %+v, %v", found, err)
	}
	f.site["sharedtftp"] = "no"
	if _, err := p.Plan(t.Context(), nil, Order{}); code(err) != reason.OnServiceN {
		t.Errorf("got %v", err)
	}
	f.nodes[3].ServiceNode = "10.0.0.1" // It is this machine.
	if _, err := p.Plan(t.Context(), nil, Order{}); err != nil {
		t.Errorf("got %v", err)
	}
}
