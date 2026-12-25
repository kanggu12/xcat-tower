//go:build linux && throwaway

package build

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/kanggu12/xcat-tower/internal/core/image"
	"github.com/kanggu12/xcat-tower/internal/core/reason"
	"github.com/kanggu12/xcat-tower/internal/core/task"
	"github.com/kanggu12/xcat-tower/internal/machine/disk"
	"github.com/kanggu12/xcat-tower/internal/machine/inside"
	"github.com/kanggu12/xcat-tower/internal/machine/run"
	"github.com/kanggu12/xcat-tower/internal/machine/store"
)

// rooms copies for real, and has a function in place of what is run in an image.
type rooms struct {
	commands
	in     func(inside.Room) error
	seen   []inside.Room
	env    []string
	copied func() // Is called once the files are there.
}

func (r *rooms) Run(ctx context.Context, cmd run.Cmd) (run.Result, error) {
	switch {
	case cmd.Args[0] == "cp":
		r.f.did = append(r.f.did, "cp")
		out, err := exec.CommandContext(ctx, cmd.Args[0], cmd.Args[1:]...).CombinedOutput()
		if err != nil {
			return run.Result{}, errors.New(string(out))
		}
		if r.copied != nil {
			r.copied()
		}
		return run.Result{}, nil
	case len(cmd.Args) == 3 && cmd.Args[1] == inside.Command:
		var room inside.Room
		if err := json.Unmarshal([]byte(cmd.Args[2]), &room); err != nil {
			return run.Result{}, err
		}
		if !cmd.Mounts || !cmd.Own {
			return run.Result{}, errors.New("it would run on this machine")
		}
		r.f.did, r.seen, r.env = append(r.f.did, "edit"), append(r.seen, room), cmd.Env
		if r.in != nil {
			return run.Result{}, r.in(room)
		}
		return run.Result{}, nil
	}
	return r.commands.Run(ctx, cmd)
}

// site is a maker with an image that is ready to be copied.
func site(t *testing.T) (*fake, *Maker, *rooms, *image.Record) {
	t.Helper()
	f := newFake(t)
	m := maker(t, f)
	from, k := m.make(t, t.Context(), "r")
	if k.Result != task.OK {
		t.Fatal(k.Err)
	}
	kernel(t, from.Folder, "5.1", "a")
	r := &rooms{commands: m.Run.(commands)}
	m.Run, f.did = r, nil
	return f, m, r, from
}

// kernel puts one into an image.
func kernel(t *testing.T, folder, version, modules string) {
	t.Helper()
	dir := filepath.Join(folder, "rootimg", "usr", "lib", "modules", version)
	if err := errors.Join(os.MkdirAll(dir, 0o755), os.WriteFile(filepath.Join(dir, "vmlinuz"), nil, 0o644), os.WriteFile(filepath.Join(dir, "modules.dep"), []byte(modules), 0o644)); err != nil {
		t.Fatal(err)
	}
}

// bootable is the start of the kernel file of a PC.
func bootable(version string) []byte {
	b := make([]byte, 0x400)
	copy(b[0x202:], "HdrS")
	binary.LittleEndian.PutUint16(b[0x20e:], 0x100) // Where its version is, from 0x200 on.
	copy(b[0x300:], version+" (somebody@somewhere)")
	return b
}

// commit makes a changed copy, as the command and its process do.
func (m *Maker) commit(t *testing.T, from string, o Order) (*image.Record, *store.Task) {
	t.Helper()
	p, err := m.PlanCopy(t.Context(), from, true)
	if err != nil {
		t.Fatal(err)
	}
	r := &p.Image
	r.At = m.Now()
	if err := m.Store.Reserve(r); err != nil {
		t.Fatal(err)
	}
	o.Steps = p.Steps
	return r, m.work(t, t.Context(), r, m.Steps(r, o))
}

func script(t *testing.T, text string) string {
	t.Helper()
	at := filepath.Join(t.TempDir(), "script")
	if err := os.WriteFile(at, []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
	return at
}

func TestACommit(t *testing.T) {
	f, m, rooms, from := site(t)
	m.Settings.Build.Env = map[string]string{"proxy": "http://p"}
	from.Lists = map[string]string{"/install/r.pkglist": "bash\n"} // It can have more in it by now.
	if err := m.Store.SaveImage(from); err != nil {
		t.Fatal(err)
	}
	rooms.in = func(r inside.Room) error { return os.WriteFile(filepath.Join(r.Root, "added"), nil, 0o644) }
	r, k := m.commit(t, from.Name, Order{Script: script(t, "touch /added\n"), Install: []string{"tmux"}, Copy: []inside.Copy{{From: "/a", To: "/b"}}})
	if k.Result != task.OK {
		t.Fatalf("got %s, %v", k.Result, k.Err)
	}
	if got := strings.Join(f.did, ", "); got != "mkdef, cp, edit, packimage" { // Nothing calls for another initrd.
		t.Errorf("did %q", got)
	}
	got := m.kept(t, "r.20261224-2") // Numbered with the builds of the recipe.
	if !got.Fit() || got.From != from.Name || got.Recipe != "r" || got.Copied.IsZero() || got.Folder == from.Folder || got.Lists["/install/r.pkglist"] != "bash\n" ||
		got.Script != "# copied /a to /b\n# installed tmux\ntouch /added\n" {
		t.Errorf("got %+v", got)
	}
	for _, file := range []string{"kernel", "initrd-stateless.gz", "rootimg/etc/os-release", "rootimg/added"} {
		if _, err := os.Stat(filepath.Join(r.Folder, file)); err != nil {
			t.Error(err)
		}
	}
	if _, err := os.Stat(filepath.Join(from.Folder, "rootimg", "added")); err == nil {
		t.Error("what it is a copy of has changed, too")
	}
	room := rooms.seen[0]
	if room.Root != filepath.Join(r.Folder, "rootimg") || room.Ino == 0 || !slices.Equal(room.Install, []string{"tmux"}) || !slices.Contains(rooms.env, "proxy=http://p") {
		t.Errorf("got %+v, %q", room, rooms.env)
	}
	// A copy of a copy is still one of the recipe's.
	if next, _ := m.commit(t, r.Name, Order{}); next.Name != "r.20261224-3" || next.Recipe != "r" || next.From != r.Name {
		t.Errorf("got %+v", next)
	}
}

func TestTheInitrdFitsTheKernel(t *testing.T) {
	for _, c := range []struct {
		what   string
		change func(t *testing.T, folder string)
		force  bool
		want   string
	}{
		{"nothing changed", func(*testing.T, string) {}, false, ""},
		{"but it is asked for", func(*testing.T, string) {}, true, "initrd 5.1"},
		{"another kernel", func(t *testing.T, d string) { kernel(t, d, "5.2", "a") }, false, "initrd 5.2"},
		{"another driver", func(t *testing.T, d string) { kernel(t, d, "5.1", "b") }, false, "initrd 5.1"},
	} {
		f, m, rooms, from := site(t)
		rooms.in = func(r inside.Room) error { c.change(t, filepath.Dir(r.Root)); return nil }
		// The file says which one it is, as the real ones do.
		if err := os.WriteFile(filepath.Join(from.Folder, "kernel"), bootable("5.1"), 0o644); err != nil {
			t.Fatal(err)
		}
		if _, k := m.commit(t, from.Name, Order{Initrd: c.force}); k.Result != task.OK {
			t.Errorf("%s: %v", c.what, k.Err)
		}
		got := ""
		for _, d := range f.did {
			if strings.HasPrefix(d, "initrd") {
				got = d
			}
		}
		if got != c.want {
			t.Errorf("%s: %q, not %q", c.what, got, c.want)
		}
	}
	// An image that has lost its kernel is not packed.
	f, m, rooms, from := site(t)
	rooms.in = func(r inside.Room) error { return os.RemoveAll(filepath.Join(r.Root, "usr", "lib", "modules", "5.1")) }
	_, k := m.commit(t, from.Name, Order{})
	var why *reason.Reason
	if !errors.As(k.Err, &why) || why.Code != reason.Incomplete || slices.Contains(f.did, "packimage") {
		t.Errorf("got %v, %q", k.Err, f.did)
	}
}

// Nobody can tell what is in a copy that was made while somebody wrote to the other one.
func TestAnImageThatIsMadeAnewMeanwhileIsNotCopied(t *testing.T) {
	_, m, rooms, from := site(t)
	rooms.copied = func() {
		if err := os.Chtimes(filepath.Join(from.Folder, "rootimg.cpio.gz"), m.Now(), m.Now()); err != nil {
			t.Error(err)
		}
	}
	r, k := m.commit(t, from.Name, Order{})
	var why *reason.Reason
	if !errors.As(k.Err, &why) || why.Code != reason.Replaced || !m.kept(t, r.Name).Copied.IsZero() || len(rooms.seen) > 0 {
		t.Errorf("got %v", k.Err)
	}
}

func TestAScriptThatFails(t *testing.T) {
	f, m, rooms, from := site(t)
	rooms.in = func(inside.Room) error { return &run.Failed{Name: "xcat-tower", Exit: 3} }
	r, k := m.commit(t, from.Name, Order{Script: script(t, "one\n")})
	var why *reason.Reason
	if !errors.As(k.Err, &why) || why.Code != reason.ScriptFailed || strings.Contains(why.About, "xcat-tower") || slices.Contains(f.did, "packimage") {
		t.Fatalf("got %v, %q", k.Err, f.did)
	}
	// It can go on from there, and what ran before stays on record.
	rooms.in = nil
	r = m.kept(t, r.Name)
	if r.Copied.IsZero() || !r.Whole.IsZero() {
		t.Errorf("got %+v", r)
	}
	k = m.work(t, t.Context(), r, m.Steps(r, Order{Steps: m.Change(true), Script: script(t, "two\n")}))
	if got := m.kept(t, r.Name); k.Result != task.OK || !got.Fit() || got.Script != "one\ntwo\n" {
		t.Errorf("got %v, %+v", k.Err, got)
	}
}

func TestWhatCannotBeCopied(t *testing.T) {
	f, m, _, from := site(t)
	f.images["empty"] = map[string]string{"provmethod": "netboot", "osarch": machine(), "rootimgdir": filepath.Join(f.dir, "empty")}
	for name, code := range map[string]string{"nosuch": reason.Undefined, "disk": reason.NotDiskless, "other": reason.OtherArch, "empty": reason.NotPacked} {
		_, err := m.PlanCopy(t.Context(), name, true)
		var r *reason.Reason
		if !errors.As(err, &r) || r.Code != code {
			t.Errorf("%s: got %v", name, err)
		}
	}
	f.free = 10
	var r *reason.Reason
	if _, err := m.PlanCopy(t.Context(), from.Name, true); !errors.As(err, &r) || r.Code != reason.NoRoom {
		t.Errorf("got %v", err)
	}
}

// The commands of the site are around what may need them, and not around a shell that
// the process of the task does not open.
func TestTheStepsOfACommit(t *testing.T) {
	_, m, _, from := site(t)
	m.Settings.Build.Before = []string{"open"}
	for hands, want := range map[bool]string{false: "define copy before edit after initrd packimage check", true: "define copy"} {
		p, err := m.PlanCopy(t.Context(), from.Name, !hands)
		if err != nil || strings.Join(p.Steps, " ") != want {
			t.Errorf("by hand %v: got %q, %v", hands, p.Steps, err)
		}
	}
	if got := strings.Join(m.Change(false), " "); got != "initrd packimage check" {
		t.Errorf("got %q", got)
	}
}

// An image that is being deleted, or that is half gone, is not what anything is made from.
// Whoever deletes and whoever copies can begin in the same moment, so it is asked again
// once the task of the copy is written down.
func TestAnImageThatIsDeletedIsNotCopied(t *testing.T) {
	_, m, rooms, from := site(t)
	p, err := m.PlanCopy(t.Context(), from.Name, false)
	if err != nil {
		t.Fatal(err)
	}
	was, err := disk.Look(from.Folder, "none")
	if err != nil {
		t.Fatal(err)
	}
	half := &image.Deletion{Name: from.Name, Folder: from.Folder, ID: from.ID, Rootimg: was.Rootimg, Changed: was.Changed, Began: time.Now()}
	if err := m.Store.SaveDeletion(half); err != nil {
		t.Fatal(err)
	}
	var why *reason.Reason
	if _, err := m.PlanCopy(t.Context(), from.Name, false); !errors.As(err, &why) || why.Code != reason.BeingDeleted {
		t.Errorf("got %v", err)
	}
	r := &p.Image
	r.At = m.Now()
	if err := m.Store.Reserve(r); err != nil {
		t.Fatal(err)
	}
	k := m.work(t, t.Context(), r, m.Steps(r, Order{Steps: p.Steps}))
	if !errors.As(k.Err, &why) || why.Code != reason.BeingDeleted || !m.kept(t, r.Name).Copied.IsZero() || len(rooms.seen) > 0 {
		t.Errorf("got %v", k.Err)
	}
	// Somebody has packed again what was left of it, and that does not make it whole.
	if err := os.Chtimes(filepath.Join(from.Folder, "rootimg.cpio.gz"), time.Time{}, time.Now().Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	if err := m.Stays(t.Context(), from.Name); !errors.As(err, &why) || why.Code != reason.BeingDeleted {
		t.Errorf("got %v", err)
	}
	// Another rootimg does.
	rootimg := filepath.Join(from.Folder, "rootimg")
	if err := errors.Join(os.Rename(rootimg, rootimg+"-old"), os.CopyFS(rootimg, os.DirFS(rootimg+"-old"))); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(filepath.Join(from.Folder, "rootimg.cpio.gz"), time.Time{}, time.Now().Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	if err := m.Stays(t.Context(), from.Name); err != nil {
		t.Errorf("got %v", err)
	}
	if _, err := m.PlanCopy(t.Context(), from.Name, false); err != nil {
		t.Errorf("got %v", err)
	}
	// Nor is another one built from an osimage that goes.
	goes := &image.Deletion{Name: "r", Began: time.Now()}
	if err := m.Store.SaveDeletion(goes); err != nil {
		t.Fatal(err)
	}
	if _, err := m.Plan(t.Context(), "r"); !errors.As(err, &why) || why.Code != reason.BeingDeleted {
		t.Errorf("got %v", err)
	}
	// Until all of it was gone, and somebody has defined it again.
	goes.Undefined = time.Now()
	if err := m.Store.SaveDeletion(goes); err != nil {
		t.Fatal(err)
	}
	if _, err := m.Plan(t.Context(), "r"); err != nil {
		t.Errorf("got %v", err)
	}
	lock, err := m.Store.Sole() // While somebody deletes it, it can be the old one.
	if err != nil {
		t.Fatal(err)
	}
	defer lock.Release()
	if _, err := m.Plan(t.Context(), "r"); !errors.As(err, &why) || why.Code != reason.BeingDeleted {
		t.Errorf("got %v", err)
	}
}
