//go:build linux && throwaway

package prune

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/kanggu12/xcat-tower/internal/core/cluster"
	"github.com/kanggu12/xcat-tower/internal/core/fact"
	"github.com/kanggu12/xcat-tower/internal/core/image"
	"github.com/kanggu12/xcat-tower/internal/core/reason"
	"github.com/kanggu12/xcat-tower/internal/core/settings"
	"github.com/kanggu12/xcat-tower/internal/core/spare"
	"github.com/kanggu12/xcat-tower/internal/core/state"
	"github.com/kanggu12/xcat-tower/internal/core/task"
	"github.com/kanggu12/xcat-tower/internal/engine/work"
	"github.com/kanggu12/xcat-tower/internal/machine/inuse"
	"github.com/kanggu12/xcat-tower/internal/machine/store"
	"github.com/kanggu12/xcat-tower/internal/machine/xcat"
	"github.com/kanggu12/xcat-tower/internal/testutil/throwaway"
)

func TestMain(m *testing.M) { throwaway.Main(m) }

var noon = time.Date(2026, 12, 24, 12, 0, 0, 0, time.UTC)

// fake is an xCAT with a few small images. Its rmimage deletes as the real one does, and
// where the real one would do harm the test fails.
type fake struct {
	t       *testing.T
	dir     string
	site    map[string]string
	images  map[string]map[string]string
	files   map[string]map[string]string // The attributes of osimages that name files.
	given   []spare.Given
	nodes   []cluster.Node
	boots   []spare.Boot
	other   map[string][]spare.Boot // Those of nodes that have a folder of their own for them.
	running map[string]fact.Of[state.Running]
	power   map[string]fact.Of[bool]
	fail    map[string]error  // By the command.
	during  func(step string) // Is called before each.
	leaves  []string          // What rmimage does not delete, by the last part of the name.
	refuses bool              // Something else has the lock of rmimage.
	dies    bool              // The daemon goes when it has deleted one file, deep in the rootimg.
	users   []string
	did     []string // What has changed anything.
	mu      sync.Mutex
	serves  map[string][]spare.Boot // The boot files of service nodes.
	silent  map[string]error        // Service nodes that do not answer.
	left    []string                // What they do not delete.
}

func (f *fake) at(step string) error {
	if f.during != nil {
		f.during(step)
	}
	return f.fail[step]
}

func (f *fake) Rmimage(context.Context) error { return f.at("rmimage.pm") }

func (f *fake) Site(context.Context) (map[string]string, error) { return f.site, f.at("site") }

func (f *fake) Images(context.Context) ([]cluster.Image, error) {
	err := f.at("images")
	var all []cluster.Image
	for _, name := range slices.Sorted(maps.Keys(f.images)) {
		a := f.images[name]
		all = append(all, cluster.Image{Name: name, Provmethod: a["provmethod"], Arch: a["osarch"], OS: a["osvers"], Profile: a["profile"], RootImgDir: a["rootimgdir"]})
	}
	return all, err
}

func (f *fake) Others(ctx context.Context, site map[string]string) ([]spare.Other, error) {
	err := f.at("others")
	images, _ := f.Images(ctx)
	var all []spare.Other
	for _, i := range images {
		all = append(all, spare.Other{Name: i.Name, Installs: i.Provmethod == "install", Folder: xcat.ImageDir(i, site), Attrs: f.files[i.Name]})
	}
	return all, err
}

func (f *fake) Definition(_ context.Context, name string) (map[string]string, error) {
	err := f.at("definition")
	if f.images[name] == nil {
		return nil, errors.New("Could not find an object named '" + name + "' of type 'osimage'.")
	}
	return f.images[name], err
}

func (f *fake) Given(context.Context) ([]spare.Given, error) { return f.given, f.at("given") }

func (f *fake) Nodes(context.Context) ([]cluster.Node, error) { return f.nodes, f.at("nodes") }

func (f *fake) BootFiles(tftp string, _ map[string]bool) ([]spare.Boot, error) {
	err := f.at("boot files")
	if tftp != f.site["tftpdir"] {
		return f.other[tftp], err
	}
	return f.boots, err
}

func (f *fake) BootsOf(_ context.Context, server string, tftp []string, _ map[string]bool) ([]spare.Boot, error) {
	if !slices.Contains(tftp, f.site["tftpdir"]) {
		f.t.Errorf("asked for the boot files in %v", tftp)
	}
	return f.serves[server], f.silent[server]
}

func (f *fake) Unload(_ context.Context, server, name, folder string, tftp []string) ([]string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.silent[server] != nil {
		return nil, f.silent[server]
	}
	if f.images[name] != nil {
		f.t.Errorf("copies of %s would go, and it is there", name)
	}
	f.did = append(f.did, fmt.Sprintf("unload %s %s %v %d", server, name, folder != "", len(tftp)))
	return f.left, nil
}

func (f *fake) Running(context.Context, []string, func(map[string]fact.Of[state.Running])) map[string]fact.Of[state.Running] {
	_ = f.at("running")
	return f.running
}

func (f *fake) Power(context.Context, []cluster.Node) map[string]fact.Of[bool] {
	_ = f.at("power")
	return f.power
}

func (f *fake) Here(_ context.Context, host string) bool { return host == "10.0.0.1" }

func (f *fake) Packed(i cluster.Image) xcat.Packed {
	at := filepath.Join(i.RootImgDir, "rootimg.cpio.gz")
	text, err := os.ReadFile(at)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return xcat.Packed{ID: fact.None[string]()}
	case err != nil || len(text) == 0:
		return xcat.Packed{ID: fact.Unknown[string](errors.New("it cannot be read"))}
	}
	st, err := os.Stat(at)
	if err != nil {
		f.t.Error(err)
	}
	return xcat.Packed{ID: fact.Some(string(text)), Name: i.Name, Size: 1, At: st.ModTime()}
}

func (f *fake) Remove(ctx context.Context, name string, out io.Writer) (bool, error) {
	err := f.at("rmimage")
	f.did = append(f.did, "rmimage "+name)
	if ctx.Err() != nil {
		f.t.Error("rmimage was called with something that can cut it off")
	}
	a := f.images[name]
	switch {
	case a == nil || a["rootimgdir"] == "":
		f.t.Errorf("rmimage %s would delete the folder of another image", name)
		return false, nil
	case a["osarch"] == "s390x":
		f.t.Errorf("rmimage %s would delete the whole folder", name)
		return false, nil
	}
	folder := a["rootimgdir"]
	if st, bad := os.Lstat(filepath.Join(folder, "rootimg")); bad != nil || !st.IsDir() {
		f.t.Errorf("rmimage %s would take away every mount of the machine", name)
		return false, nil
	}
	if f.refuses {
		_ = f.at("refused")
		return true, errors.New("rmimage ended with 1: Error: failed to acquire lock")
	}
	if f.dies {
		if err := os.Remove(filepath.Join(folder, "rootimg/etc/os-release")); err != nil {
			f.t.Error(err)
		}
		return false, errors.New("rmimage ended with 1: the connection was closed")
	}
	gone := []string{filepath.Join(folder, "rootimg"), filepath.Join(f.dir, "tftpboot/xcat/osimage", name)}
	for _, n := range []string{"kernel", "initrd-stateless.gz", "initrd-statelite.gz"} {
		gone = append(gone, filepath.Join(folder, n))
	}
	packed, _ := filepath.Glob(filepath.Join(folder, "rootimg.*"))
	for _, g := range append(gone, packed...) {
		if !slices.Contains(f.leaves, filepath.Base(g)) {
			if err := os.RemoveAll(g); err != nil {
				f.t.Error(err)
			}
		}
	}
	return false, err
}

func (f *fake) Undefine(_ context.Context, name string, _ io.Writer) error {
	err := f.at("rmdef")
	f.did = append(f.did, "rmdef "+name)
	if err == nil {
		delete(f.images, name)
	}
	return err
}

// site has five images of the recipe r: r.1 to r.4, that were made here, and mine, which
// somebody has made without this program. cn1 runs r.4 and is assigned it.
func site(t *testing.T) (*fake, *Pruner) {
	t.Helper()
	dir := t.TempDir()
	f := &fake{t: t, dir: dir, images: map[string]map[string]string{}, files: map[string]map[string]string{}, fail: map[string]error{},
		site:    map[string]string{"installdir": dir + "/install", "tftpdir": dir + "/tftpboot", "xcatconfdir": dir + "/etc", "master": "10.0.0.1"},
		nodes:   []cluster.Node{{Name: "cn1"}, {Name: "cn2"}, {Name: "sw1", Mgt: "switch"}},
		given:   []spare.Given{{To: "cn1", Image: "r.4"}, {To: "cn2", Image: "r.4"}, {To: "sw1"}},
		boots:   []spare.Boot{{Path: "/tftpboot/xcat/xnba/nodes/cn1", Text: "kernel xcat/osimage/r.4/kernel"}},
		running: map[string]fact.Of[state.Running]{"cn1": fact.Some(state.Running{Image: "r.4", ID: "id-r.4"}), "cn2": fact.Unknown[state.Running](errors.New("no answer"))},
		power:   map[string]fact.Of[bool]{"cn2": fact.Some(false)},
	}
	s, err := store.Open(filepath.Join(dir, "state"), false)
	if err != nil {
		t.Fatal(err)
	}
	set := settings.Default()
	set.Fill()
	p := &Pruner{Machine: f, Store: s, Settings: set, Host: "mn1", Out: io.Discard, Now: time.Now,
		Users: func(ctx context.Context, folders ...string) ([]string, error) {
			if err := f.at("users"); err != nil || len(f.users) > 0 {
				return f.users, err
			}
			return inuse.By(ctx, folders...)
		}}
	for i, name := range []string{"r.1", "r.2", "r.3", "r.4", "mine"} {
		folder := f.put(name)
		if name == "mine" {
			continue
		}
		r := &image.Record{Name: name, Recipe: "r", Kind: task.Build, Folder: folder, At: noon.Add(time.Duration(i) * time.Minute), Whole: noon, ID: "id-" + name, Unpacked: 9}
		r.Ident = know(t, folder)
		if err := s.SaveImage(r); err != nil {
			t.Fatal(err)
		}
	}
	return f, p
}

// put makes the files of an image and its definition.
func (f *fake) put(name string) string {
	f.t.Helper()
	folder := filepath.Join(f.dir, "install/netboot/os/x86_64", name)
	for file, text := range map[string]string{
		"rootimg/etc/os-release": "os", "rootimg/bin/sh": "sh", "kernel": "k", "initrd-stateless.gz": "i", "rootimg.cpio.gz": "id-" + name, "rootimg.cpio.gz.sha256": "s",
		"../../../../../tftpboot/xcat/osimage/" + name + "/kernel": "k",
	} {
		f.write(filepath.Join(folder, file), text)
	}
	f.images[name] = map[string]string{"provmethod": "netboot", "osarch": "x86_64", "osvers": "os", "profile": name, "rootimgdir": folder}
	return folder
}

func (f *fake) write(path, text string) {
	f.t.Helper()
	if err := errors.Join(os.MkdirAll(filepath.Dir(path), 0o755), os.WriteFile(path, []byte(text), 0o644)); err != nil {
		f.t.Fatal(err)
	}
}

func (f *fake) folder(name string) string {
	return filepath.Join(f.dir, "install/netboot/os/x86_64", name)
}

// tree is every file of the images and what nodes load, with what is in it.
func (f *fake) tree() map[string]string {
	all := map[string]string{}
	for _, top := range []string{"install", "tftpboot"} {
		err := filepath.WalkDir(filepath.Join(f.dir, top), func(p string, d fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			rel, _ := filepath.Rel(f.dir, p)
			all[rel] = d.Type().String()
			if d.Type().IsRegular() {
				text, err := os.ReadFile(p)
				all[rel] = string(text)
				return err
			}
			return nil
		})
		if err != nil {
			f.t.Fatal(err)
		}
	}
	return all
}

// without is a tree without what belongs to some images.
func without(tree map[string]string, names ...string) map[string]string {
	left := maps.Clone(tree)
	maps.DeleteFunc(left, func(p, _ string) bool {
		return slices.ContainsFunc(names, func(n string) bool {
			at := "install/netboot/os/x86_64/" + n
			load := "tftpboot/xcat/osimage/" + n
			return p == at || strings.HasPrefix(p, at+"/") || p == load || strings.HasPrefix(p, load+"/")
		})
	})
	return left
}

// plan returns what would go, and the codes of what stays.
func (p *Pruner) plan(t *testing.T, o Order, names ...string) (Order, map[string]string) {
	t.Helper()
	found, err := p.Plan(t.Context(), names, o)
	if err != nil {
		t.Fatal(err)
	}
	stay := map[string]string{}
	for _, i := range found.Images {
		if i.Why != nil {
			stay[i.Name] = code(i.Why)
			continue
		}
		i.By = "me"
		o.Images = append(o.Images, i)
	}
	return o, stay
}

func code(err error) string {
	var r *reason.Reason
	switch {
	case err == nil:
		return ""
	case errors.As(err, &r):
		return r.Code
	}
	return "error"
}

func (o Order) names() string {
	var all []string
	for _, i := range o.Images {
		all = append(all, i.Name)
	}
	return strings.Join(all, " ")
}

// run does an order as its process does, and returns the task as it ended.
func (p *Pruner) run(t *testing.T, ctx context.Context, o Order) *store.Task {
	t.Helper()
	plan, err := p.Store.New(task.Plan{Kind: task.Prune, Images: strings.Fields(o.names()), At: noon}, nil)
	if err != nil {
		t.Fatal(err)
	}
	rec, err := p.Store.Take(plan.ID)
	if err != nil {
		t.Fatal(err)
	}
	defer rec.Close()
	lock, err := p.Store.Sole()
	if err != nil {
		t.Fatal(err)
	}
	defer lock.Release()
	p.Task = plan.ID
	if err := work.Run(ctx, rec, p.Steps(o)); err != nil {
		t.Fatal(err)
	}
	k, err := p.Store.Task(plan.ID)
	if err != nil {
		t.Fatal(err)
	}
	return k
}

// sleeper is a program that works in a folder until the function is called.
func sleeper(t *testing.T, folder string) func() {
	t.Helper()
	c := exec.Command("sleep", "60")
	c.Dir = folder
	if err := c.Start(); err != nil {
		t.Fatal(err)
	}
	end := func() { _ = c.Process.Kill(); _ = c.Wait() }
	t.Cleanup(end)
	return end
}
