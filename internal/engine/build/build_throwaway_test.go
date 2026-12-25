//go:build linux && throwaway

package build

import (
	"cmp"
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/kanggu12/xcat-tower/internal/core/cluster"
	"github.com/kanggu12/xcat-tower/internal/core/fact"
	"github.com/kanggu12/xcat-tower/internal/core/image"
	"github.com/kanggu12/xcat-tower/internal/core/reason"
	"github.com/kanggu12/xcat-tower/internal/core/settings"
	"github.com/kanggu12/xcat-tower/internal/core/task"
	"github.com/kanggu12/xcat-tower/internal/engine/work"
	"github.com/kanggu12/xcat-tower/internal/machine/run"
	"github.com/kanggu12/xcat-tower/internal/machine/store"
	"github.com/kanggu12/xcat-tower/internal/machine/xcat"
	"github.com/kanggu12/xcat-tower/internal/testutil/packed"
	"github.com/kanggu12/xcat-tower/internal/testutil/throwaway"
)

func TestMain(m *testing.M) { throwaway.Main(m) }

// fake is an xCAT whose images are a few small files.
type fake struct {
	dir    string // What is /install elsewhere.
	images map[string]map[string]string
	free   int64
	fail   map[string]error  // By the step.
	lacks  string            // A file that genimage leaves out, and does not say so.
	packed string            // What the packed files say that they are, in place of the name.
	short  string            // A file that packimage leaves out, and does not say so.
	id     string            // The number of what was packed last.
	during func(step string) // Is called in the middle of each.
	did    []string
}

func newFake(t *testing.T) *fake {
	dir := t.TempDir()
	return &fake{dir: dir, free: 1 << 40, fail: map[string]error{}, images: map[string]map[string]string{
		"r":     {"provmethod": "netboot", "osarch": machine(), "rootimgdir": filepath.Join(dir, "netboot", "os", "compute")},
		"disk":  {"provmethod": "install", "osarch": machine()},
		"other": {"provmethod": "netboot", "osarch": "s390x", "rootimgdir": filepath.Join(dir, "other")},
		"bare":  {"provmethod": "netboot", "osarch": machine(), "osvers": "os", "profile": "bare"},
		"space": {"provmethod": "netboot", "osarch": machine(), "rootimgdir": filepath.Join(dir, "a b", "compute")},
	}}
}

func (f *fake) at(step string) error {
	f.did = append(f.did, step)
	if f.during != nil {
		f.during(step)
	}
	return f.fail[step]
}

func (f *fake) Images(context.Context) ([]cluster.Image, error) {
	var all []cluster.Image
	for name, a := range f.images {
		all = append(all, cluster.Image{Name: name, Provmethod: a["provmethod"], Arch: a["osarch"], OS: a["osvers"], Profile: a["profile"], RootImgDir: a["rootimgdir"]})
	}
	return all, nil
}

func (f *fake) Site(context.Context) (map[string]string, error) {
	return map[string]string{"installdir": f.dir}, nil
}

func (f *fake) Definition(_ context.Context, name string) (map[string]string, error) {
	if f.images[name] == nil {
		return nil, errors.New("no such osimage")
	}
	return f.images[name], nil
}

func (f *fake) Define(_ context.Context, name, from, folder string) error {
	if err := f.at("mkdef"); err != nil {
		return err
	}
	f.images[name] = map[string]string{"provmethod": f.images[from]["provmethod"], "osarch": f.images[from]["osarch"], "rootimgdir": folder}
	if list := f.images[from]["exlist"]; list != "" {
		f.images[name]["exlist"] = list
	}
	return nil
}

func (f *fake) Generate(ctx context.Context, name, folder string, env map[string]string, out io.Writer) error {
	if err := f.at("genimage"); err != nil {
		return err
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	for _, file := range []string{"kernel", "initrd-stateless.gz", "rootimg/etc/os-release"} {
		if file == f.lacks {
			continue
		}
		path := filepath.Join(folder, file)
		if err := errors.Join(os.MkdirAll(filepath.Dir(path), 0o755), os.WriteFile(path, []byte(file), 0o644)); err != nil {
			return err
		}
	}
	_, err := io.WriteString(out, "installing with "+env["proxy"]+"\n")
	return err
}

func (f *fake) Initrd(_ context.Context, name, folder, kernel string, _ map[string]string, _ io.Writer) error {
	if err := f.at("initrd " + kernel); err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(folder, "kernel"), []byte("kernel "+kernel), 0o644)
}

func (f *fake) Pack(_ context.Context, name string, _ io.Writer) error {
	if err := f.at("packimage"); err != nil {
		return err
	}
	folder := f.images[name]["rootimgdir"]
	if err := os.MkdirAll(filepath.Join(folder, "rootimg"), 0o755); err != nil {
		return err
	}
	return packed.Write(filepath.Join(folder, "rootimg.cpio.gz"), filepath.Join(folder, "rootimg"), f.short)
}

func (f *fake) Packed(i cluster.Image) xcat.Packed {
	file := filepath.Join(i.RootImgDir, "rootimg.cpio.gz")
	st, err := os.Stat(file)
	if err != nil {
		return xcat.Packed{ID: fact.None[string]()}
	}
	if _, err := os.Stat(filepath.Join(i.RootImgDir, "rootimg")); err != nil { // Its number is in there.
		return xcat.Packed{ID: fact.Unknown[string](err)}
	}
	name := i.Name
	if f.packed != "" {
		name = f.packed
	}
	return xcat.Packed{ID: fact.Some(cmp.Or(f.id, "u-1")), Name: name, File: file, Size: st.Size(), At: st.ModTime()}
}

func (f *fake) Free(string) (int64, error) { return f.free, nil }

// commands runs what a site has set. Those that are named in it fail.
type commands struct {
	f   *fake
	bad map[string]bool
}

func (c commands) Run(_ context.Context, cmd run.Cmd) (run.Result, error) {
	if cmd.Args[0] == "chroot" {
		return run.Result{Stdout: "bash 5 x86_64\n"}, nil
	}
	c.f.did = append(c.f.did, strings.Join(cmd.Args, " "))
	if c.bad[cmd.Args[0]] {
		return run.Result{}, errors.New(cmd.Args[0] + " failed")
	}
	return run.Result{}, nil
}

func maker(t *testing.T, f *fake) *Maker {
	t.Helper()
	s, err := store.Open(filepath.Join(t.TempDir(), "state"), false)
	if err != nil {
		t.Fatal(err)
	}
	set := settings.Default()
	set.Fill()
	day := time.Date(2026, 12, 24, 12, 0, 0, 0, time.Local)
	return &Maker{Machine: f, Run: commands{f, map[string]bool{}}, Store: s, Settings: set, Host: "mn1", Out: io.Discard, Now: func() time.Time { return day }}
}

// make builds an image of a recipe, as the command and its process do.
func (m *Maker) make(t *testing.T, ctx context.Context, recipe string) (*image.Record, *store.Task) {
	t.Helper()
	p, err := m.Plan(t.Context(), recipe)
	if err != nil {
		t.Fatal(err)
	}
	r := &p.Image
	r.At = m.Now()
	if err := m.Store.Reserve(r); err != nil {
		t.Fatal(err)
	}
	return r, m.work(t, ctx, r, m.Steps(r, Order{Steps: p.Steps}))
}

func (m *Maker) work(t *testing.T, ctx context.Context, r *image.Record, steps []work.Step) *store.Task {
	t.Helper()
	plan, err := m.Store.New(task.Plan{Kind: task.Build, Images: []string{r.Name}, At: m.Now()}, nil)
	if err != nil {
		t.Fatal(err)
	}
	r.Task = plan.ID
	rec, err := m.Store.Take(plan.ID)
	if err != nil {
		t.Fatal(err)
	}
	defer rec.Close()
	if err := errors.Join(work.Run(ctx, rec, steps), m.Close()); err != nil {
		t.Fatal(err)
	}
	k, err := m.Store.Task(plan.ID)
	if err != nil {
		t.Fatal(err)
	}
	return k
}

// kept is what the records have about an image.
func (m *Maker) kept(t *testing.T, name string) *image.Record {
	t.Helper()
	r, err := m.Store.Image(name)
	if err != nil {
		t.Fatal(err)
	}
	return r
}

func TestABuild(t *testing.T) {
	f := newFake(t)
	m := maker(t, f)
	old := f.images["r"]["rootimgdir"]
	r, k := m.make(t, t.Context(), "r")
	if k.Result != task.OK {
		t.Fatalf("got %s, %v", k.Result, k.Err)
	}
	got := m.kept(t, "r.20261224-1")
	if !got.Fit() || got.Folder != filepath.Join(filepath.Dir(old), "r.20261224-1") || got.ID != "u-1" || len(got.Files) != 3 || got.Packed() == 0 ||
		got.Ino == 0 || len(got.Packages) != 1 || got.Attrs["rootimgdir"] != got.Folder {
		t.Errorf("got %+v", got)
	}
	if _, err := os.Stat(old); err == nil {
		t.Error("the folder of the recipe was written")
	}
	if strings.Join(f.did, ", ") != "mkdef, genimage, packimage" {
		t.Errorf("did %q", f.did)
	}
	// The next one has a name and a folder of its own.
	if second, _ := m.make(t, t.Context(), "r"); second.Name != "r.20261224-2" || second.Folder == r.Folder {
		t.Errorf("got %+v", second)
	}
	// An osimage without a rootimgdir goes where xCAT has them.
	if r, _ := m.make(t, t.Context(), "bare"); r.Folder != filepath.Join(f.dir, "netboot", "os", machine(), "bare.20261224-1") {
		t.Errorf("got %s", r.Folder)
	}
}

func TestWhatCannotBeBuilt(t *testing.T) {
	f := newFake(t)
	m := maker(t, f)
	build, _ := m.make(t, t.Context(), "r")
	for _, c := range []struct{ recipe, code string }{
		{"nosuch", reason.Undefined}, {"disk", reason.NotDiskless}, {"other", reason.OtherArch}, {"space", reason.NotPlain}, {build.Name, reason.IsBuild},
	} {
		_, err := m.Plan(t.Context(), c.recipe)
		var r *reason.Reason
		if !errors.As(err, &r) || r.Code != c.code {
			t.Errorf("%s: got %v", c.recipe, err)
		}
	}
	f.free = 1024 // The last build took more than that.
	var r *reason.Reason
	if _, err := m.Plan(t.Context(), "r"); !errors.As(err, &r) || r.Code != reason.NoRoom {
		t.Errorf("got %v", err)
	}
}

// A folder that cannot be read is no reason to look for another number for ever.
func TestWhereNothingCanBeRead(t *testing.T) {
	f := newFake(t)
	m := maker(t, f)
	file := filepath.Join(f.dir, "netboot", "file")
	if err := errors.Join(os.MkdirAll(filepath.Dir(file), 0o755), os.WriteFile(file, nil, 0o644)); err != nil {
		t.Fatal(err)
	}
	if err := m.Store.Reserve(&image.Record{Name: "r.1", Recipe: "r", At: m.Now(), Unpacked: 1}); err != nil { // The room is known from that.
		t.Fatal(err)
	}
	f.images["r"]["rootimgdir"] = filepath.Join(file, "compute")
	if _, err := m.Plan(t.Context(), "r"); !errors.Is(err, syscall.ENOTDIR) {
		t.Errorf("got %v", err)
	}
	// And rmimage would not know what to do with such a name.
	f.images["r+gpu"] = f.images["bare"]
	var r *reason.Reason
	if _, err := m.Plan(t.Context(), "r+gpu"); !errors.As(err, &r) || r.Code != reason.NotPlain {
		t.Errorf("got %v", err)
	}
}

// A name that anything has is not taken again, whoever put it there.
func TestATakenNameIsLeftAlone(t *testing.T) {
	f := newFake(t)
	m := maker(t, f)
	beside := filepath.Dir(f.images["r"]["rootimgdir"])
	if err := os.MkdirAll(filepath.Join(beside, "r.20261224-1"), 0o755); err != nil { // A folder.
		t.Fatal(err)
	}
	f.images["r.20261224-2"] = map[string]string{}                                                         // An osimage.
	if err := m.Store.Reserve(&image.Record{Name: "r.20261224-3", Recipe: "r", At: m.Now()}); err != nil { // A build that did not get far.
		t.Fatal(err)
	}
	if err := os.Symlink("/nowhere", filepath.Join(beside, "r.20261224-4")); err != nil { // A link to nothing.
		t.Fatal(err)
	}
	p, err := m.Plan(t.Context(), "r")
	if err != nil || p.Image.Name != "r.20261224-5" {
		t.Errorf("got %+v, %v", p, err)
	}
}

// xCAT takes the folder of an osimage that has lost its definition from the name. Such a
// folder must never be that of another image.
func TestANameDoesNotLeadToAnotherFolder(t *testing.T) {
	f := newFake(t)
	m := maker(t, f)
	beside := filepath.Join(f.dir, "netboot", "os", "x86_64")
	long := "os-x86_64-netboot-compute"
	for _, name := range []string{long, "compute"} {
		f.images[name] = map[string]string{"provmethod": "netboot", "osarch": machine(), "rootimgdir": filepath.Join(beside, name)}
	}
	// "os-x86_64-netboot-compute.20261224-1" would lead to this one.
	if r, _ := m.make(t, t.Context(), "compute"); r.Name != "compute.20261224-1" {
		t.Fatalf("got %s", r.Name)
	}
	if r, _ := m.make(t, t.Context(), long); r.Name != long+".20261224-2" {
		t.Errorf("got %s", r.Name)
	}
	// And the other way around.
	if p, err := m.Plan(t.Context(), "compute"); err != nil || p.Image.Name != "compute.20261224-3" {
		t.Errorf("got %+v, %v", p, err)
	}
	f.images["none"] = map[string]string{"provmethod": "netboot", "osarch": machine(), "osvers": "os"}
	var r *reason.Reason
	if _, err := m.Plan(t.Context(), "none"); !errors.As(err, &r) || r.Code != reason.NoFolder {
		t.Errorf("got %v", err)
	}
}

// genimage and packimage can end with 0 and leave half an image.
func TestHalfAnImageIsNotOne(t *testing.T) {
	for _, c := range []struct {
		what, code string
		set        func(*fake)
	}{
		{"no kernel", reason.Incomplete, func(f *fake) { f.lacks = "kernel" }},
		{"no initrd", reason.Incomplete, func(f *fake) { f.lacks = "initrd-stateless.gz" }},
		{"the packed files are another image's", reason.OtherImage, func(f *fake) { f.packed = "gpu" }},
		{"somebody gave it another folder", reason.Replaced, func(f *fake) {
			f.during = func(step string) {
				if step == "genimage" {
					f.images["r.20261224-1"]["rootimgdir"] = f.images["r"]["rootimgdir"]
				}
			}
		}},
		{"somebody put another folder there", reason.Replaced, func(f *fake) {
			f.during = func(step string) {
				if at := f.images["r.20261224-1"]["rootimgdir"]; step == "packimage" {
					_ = errors.Join(os.Rename(at, at+".old"), os.CopyFS(at, os.DirFS(at+".old")))
				}
			}
		}},
		{"packimage has packed a part of it", reason.HalfPacked, func(f *fake) { f.short = "etc/os-release" }},
		{"genimage fails", reason.Other, func(f *fake) { f.fail["genimage"] = errors.New("no repository") }},
		{"packimage fails", reason.Other, func(f *fake) { f.fail["packimage"] = errors.New("no space") }},
	} {
		f := newFake(t)
		c.set(f)
		m := maker(t, f)
		r, k := m.make(t, t.Context(), "r")
		var why *reason.Reason
		if k.Result != task.Broke || !errors.As(k.Err, &why) || why.Code != c.code || m.kept(t, r.Name).Fit() {
			t.Errorf("%s: got %s, %v", c.what, k.Result, k.Err)
		}
		// Of one that is of no use the record says which one that was.
		if got := m.kept(t, r.Name).Lacking; got != "" != (c.code == reason.HalfPacked) {
			t.Errorf("%s: %q lacks files", c.what, got)
		}
		// The next one starts anew, in another folder.
		if p, err := m.Plan(t.Context(), "r"); err != nil || p.Image.Folder == r.Folder {
			t.Errorf("%s: then %+v, %v", c.what, p, err)
		}
	}
}

// Somebody changes the list of what is not packed while an image is made, or before it is
// looked at again. What was left out by the list of before is no reason to call it half packed.
func TestTheListOfWhatIsNotPackedChanges(t *testing.T) {
	for _, c := range []struct{ then, now, code string }{
		{"./etc/os-release\n", "", ""},
		{"", "./etc/os-release\n", ""},
		{"./var/*\n", "./tmp/*\n", reason.HalfPacked},
	} {
		f := newFake(t)
		m := maker(t, f)
		list, more := filepath.Join(f.dir, "compute.exlist"), filepath.Join(f.dir, "site.exlist")
		write := func(path, text string) {
			if err := os.WriteFile(path, []byte(text), 0o644); err != nil {
				t.Fatal(err)
			}
		}
		write(list, "#INCLUDE:site.exlist#\n")
		write(more, c.then)
		f.images["r"]["exlist"], f.short = list, "etc/os-release"
		f.during = func(step string) {
			if step == "packimage" {
				write(more, c.now)
			}
		}
		r, k := m.make(t, t.Context(), "r")
		var why *reason.Reason
		if errors.As(k.Err, &why); (why != nil) != (c.code != "") || why != nil && why.Code != c.code {
			t.Errorf("%q, then %q: got %s, %v", c.then, c.now, k.Result, k.Err)
		}
		if got := m.kept(t, r.Name); got.Fit() != (c.code == "") || got.Lacking != "" != (c.code != "") {
			t.Errorf("%q, then %q: got %+v", c.then, c.now, got)
		}
	}
}

func TestWhatASiteOpensIsClosed(t *testing.T) {
	for _, c := range []struct {
		what string
		fail string
		want string
	}{
		{"all is well", "", "mkdef, open r.20261224-1, genimage, close, packimage"},
		{"genimage fails", "genimage", "mkdef, open r.20261224-1, genimage, close"},
	} {
		f := newFake(t)
		if c.fail != "" {
			f.fail[c.fail] = errors.New("no")
		}
		m := maker(t, f)
		m.Settings.Build.Before, m.Settings.Build.After = []string{"open", "{image}"}, []string{"close"}
		m.make(t, t.Context(), "r")
		if got := strings.Join(f.did, ", "); got != c.want {
			t.Errorf("%s: did %q", c.what, got)
		}
	}
	// Also when somebody stops it.
	f := newFake(t)
	m := maker(t, f)
	m.Settings.Build.Before, m.Settings.Build.After = []string{"open"}, []string{"close"}
	ctx, cancel := context.WithCancel(t.Context())
	f.during = func(step string) {
		if step == "genimage" {
			cancel()
		}
	}
	r, k := m.make(t, ctx, "r")
	if got := strings.Join(f.did, ", "); got != "mkdef, open, genimage, close" || k.Result == task.OK || m.kept(t, r.Name).Fit() {
		t.Errorf("did %q, %s", got, k.Result)
	}
}

// again are the steps of looking at an image once more.
func (m *Maker) again(t *testing.T, r *image.Record) []string {
	t.Helper()
	steps, err := m.Again(t.Context(), r)
	if err != nil {
		t.Fatal(err)
	}
	return steps
}

// xCAT's daemon packs an image to its end when the command for it is ended.
func TestPackedAfterItWasStopped(t *testing.T) {
	f := newFake(t)
	m := maker(t, f)
	f.fail["packimage"] = context.Canceled
	r, _ := m.make(t, t.Context(), "r")
	var why *reason.Reason
	if _, err := m.Again(t.Context(), r); !errors.As(err, &why) || why.Code != reason.NotPacked {
		t.Errorf("got %v", err)
	}
	delete(f.fail, "packimage")
	if err := f.Pack(t.Context(), r.Name, io.Discard); err != nil {
		t.Fatal(err)
	}
	r = m.kept(t, r.Name) // Another process has only that.
	if k := m.work(t, t.Context(), r, m.Steps(r, Order{Steps: m.again(t, r)})); k.Result != task.OK || !m.kept(t, r.Name).Fit() || len(m.kept(t, r.Name).Files) != 3 || len(m.kept(t, r.Name).Packages) != 1 {
		t.Errorf("got %s, %v, %+v", k.Result, k.Err, m.kept(t, r.Name))
	}
}

// Nobody is asked about an image that is gone, or that is another one by now.
func TestNoLastWordAboutAnother(t *testing.T) {
	f := newFake(t)
	m := maker(t, f)
	m.Settings.Hook = []settings.Hook{{On: "build.done", Run: []string{"drivers", "{image}"}}}
	r, _ := m.make(t, t.Context(), "r")
	f.did, f.id = nil, "u-2"
	var why *reason.Reason
	if k := m.work(t, t.Context(), r, m.Steps(r, Order{Steps: m.again(t, r)})); !errors.As(k.Err, &why) || why.Code != reason.Replaced || len(f.did) > 0 {
		t.Errorf("packed again: %v, did %q", k.Err, f.did)
	}
	f.id = ""
	delete(f.images, r.Name)
	if k := m.work(t, t.Context(), r, m.Steps(r, Order{Steps: m.again(t, r)})); k.Result == task.OK || len(f.did) > 0 {
		t.Errorf("gone: %s, did %q", k.Result, f.did)
	}
}

func TestTheSiteHasTheLastWord(t *testing.T) {
	f := newFake(t)
	m := maker(t, f)
	must := true
	m.Settings.Hook = []settings.Hook{{On: "build.done", Run: []string{"drivers", "{image}"}, MustPass: &must}}
	bad := m.Run.(commands).bad
	bad["drivers"] = true
	r, k := m.make(t, t.Context(), "r")
	if got := m.kept(t, r.Name); k.Result != task.Broke || got.Fit() || got.Whole.IsZero() || got.Rejected != "drivers failed" {
		t.Errorf("got %s, %+v", k.Result, got)
	}
	// It is asked again, and nothing is built for that.
	bad["drivers"], f.did = false, nil
	r = m.kept(t, r.Name)
	if k := m.work(t, t.Context(), r, m.Steps(r, Order{Steps: m.again(t, r)})); k.Result != task.OK || !m.kept(t, r.Name).Fit() || strings.Join(f.did, ", ") != "drivers "+r.Name {
		t.Errorf("got %s, did %q", k.Result, f.did)
	}
	// And it can be good no more.
	bad["drivers"] = true
	if m.work(t, t.Context(), r, m.Steps(r, Order{Steps: m.again(t, r)})); m.kept(t, r.Name).Fit() {
		t.Error("it is still fit")
	}
}
