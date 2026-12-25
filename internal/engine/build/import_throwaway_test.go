//go:build linux && throwaway

package build

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/kanggu12/xcat-tower/internal/core/image"
	"github.com/kanggu12/xcat-tower/internal/core/reason"
	"github.com/kanggu12/xcat-tower/internal/core/settings"
	"github.com/kanggu12/xcat-tower/internal/core/task"
)

func TestImport(t *testing.T) {
	f := newFake(t)
	m := maker(t, f)
	for _, name := range []string{"old", "older", "oldest", "a", "b"} {
		at := filepath.Join(f.dir, name)
		f.images[name] = map[string]string{"provmethod": "netboot", "osarch": machine(), "rootimgdir": at}
		if err := errors.Join(os.MkdirAll(filepath.Join(at, "rootimg"), 0o755), os.WriteFile(filepath.Join(at, "rootimg.cpio.gz"), []byte("packed"), 0o644)); err != nil {
			t.Fatal(err)
		}
	}
	text := `{"image":"old","parent":"older","date":"2026-11-02","by":"me","note":"new driver","script":"dnf -y update\n"}
{"image":"older","parent":"oldest","date":"2026-10-01T08:00:00Z"}

{"image":"oldest","recipe":"r"}
{"image":"a","parent":"b"}
{"image":"b","parent":"a"}
{"image":"gone"}
`
	bring := func(write bool) (fresh, bad int) {
		t.Helper()
		all, err := m.Import(t.Context(), strings.NewReader(text), write)
		if err != nil || len(all) != 6 {
			t.Fatalf("got %+v, %v", all, err)
		}
		for _, b := range all {
			if b.New {
				fresh++
			}
			if b.Err != nil {
				bad++
			}
		}
		return fresh, bad
	}
	if fresh, bad := bring(false); fresh != 5 || bad != 1 {
		t.Errorf("a dry run: %d, %d", fresh, bad)
	}
	if all, err := m.Store.Images(); err != nil || len(all) != 0 {
		t.Errorf("a dry run wrote %v, %v", all, err)
	}
	if fresh, bad := bring(true); fresh != 5 || bad != 1 {
		t.Errorf("got %d, %d", fresh, bad)
	}
	if fresh, _ := bring(true); fresh != 0 { // Twice is once.
		t.Errorf("again: %d", fresh)
	}
	r := m.kept(t, "old")
	if r.Recipe != "r" || r.From != "older" || r.Note != "new driver" || r.Script != "dnf -y update\n" || r.By != "me" || !r.Fit() || r.Packed() != 6 ||
		!r.At.Equal(time.Date(2026, 11, 2, 0, 0, 0, 0, time.Local)) {
		t.Errorf("got %+v", r)
	}
	// Its name can be given to another one once it is gone.
	if err := m.Store.SaveDeletion(&image.Deletion{Name: "old", Began: m.Now()}); err != nil {
		t.Fatal(err)
	}
	if fresh, _ := bring(false); fresh != 0 {
		t.Errorf("half gone: %d", fresh)
	}
	if err := m.Store.SaveDeletion(&image.Deletion{Name: "old", Began: m.Now(), Gone: m.Now()}); err != nil {
		t.Fatal(err)
	}
	if fresh, _ := bring(false); fresh != 1 {
		t.Errorf("gone: %d", fresh)
	}
	// What was made here keeps its name for ever.
	own := *r
	own.Kind = task.Build
	if err := m.Store.SaveImage(&own); err != nil {
		t.Fatal(err)
	}
	if fresh, _ := bring(true); fresh != 0 {
		t.Errorf("gone, and made here: %d", fresh)
	}
	if err := m.Store.SaveImage(r); err != nil {
		t.Fatal(err)
	}
	lock, err := m.Store.Alone("old")
	if err != nil {
		t.Fatal(err)
	}
	if fresh, bad := bring(true); fresh != 0 || bad != 2 {
		t.Errorf("gone, and somebody works at it: %d, %d", fresh, bad)
	}
	lock.Release()
	if fresh, _ := bring(true); fresh != 1 {
		t.Errorf("gone: %d", fresh)
	}
	if d, err := m.Store.Deletion("old"); d != nil || err != nil {
		t.Errorf("got %+v, %v", d, err)
	}
	if fresh, _ := bring(true); fresh != 0 {
		t.Errorf("again: %d", fresh)
	}
	// What was made elsewhere has no proof that it was made here.
	if r.Kind != Import || r.Ino != 0 {
		t.Errorf("got %+v", r)
	}
	if a := m.kept(t, "a").Recipe; a != "b" && a != "a" { // They name each other, and it ends.
		t.Errorf("got %s", a)
	}
}

// The hooks can be asked about one that was brought. Nothing is known of its folder but the name.
func TestHooksOfOneThatWasBrought(t *testing.T) {
	for _, c := range []struct {
		change func(f *fake)
		result string
	}{
		{nil, task.OK},
		{func(f *fake) { delete(f.images["old"], "rootimgdir") }, task.OK}, // xCAT makes it from the name.
		{func(f *fake) { f.images["old"]["rootimgdir"] = f.dir }, task.Broke},
		{func(f *fake) { f.id = "u-2" }, task.Broke},
		{func(f *fake) { delete(f.images, "old") }, task.Broke},
	} {
		f := newFake(t)
		m := maker(t, f)
		at := filepath.Join(f.dir, "old")
		f.images["old"] = map[string]string{"provmethod": "netboot", "osarch": machine(), "rootimgdir": at}
		if err := errors.Join(os.MkdirAll(filepath.Join(at, "rootimg"), 0o755), os.WriteFile(filepath.Join(at, "rootimg.cpio.gz"), []byte("packed"), 0o644)); err != nil {
			t.Fatal(err)
		}
		if _, err := m.Import(t.Context(), strings.NewReader(`{"image":"old"}`), true); err != nil {
			t.Fatal(err)
		}
		m.Settings.Hook = []settings.Hook{{On: "build.done", Run: []string{"drivers", "{image}"}}}
		r := m.kept(t, "old")
		if c.change != nil {
			c.change(f)
		}
		k := m.work(t, t.Context(), r, m.Steps(r, Order{Steps: []string{Hooks}}))
		if asked := slices.Contains(f.did, "drivers old"); k.Result != c.result || asked != (c.result == task.OK) {
			t.Errorf("got %s, %v, did %q", k.Result, k.Err, f.did)
		}
	}
}

func TestALineThatCannotBeRead(t *testing.T) {
	for _, bad := range []string{"nonsense", `{"image":"r","author":"me"}`, `{"note":"x"}`, `{"image":"r","date":"yesterday"}`, "{\"image\":\"r\"}\n{\"image\":\"r\"}"} {
		m := maker(t, newFake(t))
		all, err := m.Import(t.Context(), strings.NewReader("{\"image\":\"bare\"}\n"+bad), true)
		if err == nil || !strings.Contains(err.Error(), "line ") {
			t.Errorf("%s: got %v, %v", bad, all, err)
		}
		if kept, err := m.Store.Images(); err != nil || len(kept) != 0 {
			t.Errorf("%s: %d were kept, %v", bad, len(kept), err)
		}
	}
}

func TestBeforeAndDescribe(t *testing.T) {
	f := newFake(t)
	m := maker(t, f)
	hour := 0
	day := m.Now()
	m.Now = func() time.Time { return day.Add(time.Duration(hour) * time.Hour) }
	first, _ := m.make(t, t.Context(), "r")
	hour++
	f.fail["genimage"] = errors.New("no")
	m.make(t, t.Context(), "r") // It did not come to be.
	delete(f.fail, "genimage")
	hour++
	third, _ := m.make(t, t.Context(), "r")
	if got, err := m.Before(t.Context(), third.Name); err != nil || got != first.Name {
		t.Errorf("got %s, %v", got, err)
	}
	for name, code := range map[string]string{first.Name: reason.NoneBefore, "r": reason.NotOurs} {
		var r *reason.Reason
		if _, err := m.Before(t.Context(), name); !errors.As(err, &r) || r.Code != code {
			t.Errorf("%s: got %v", name, err)
		}
	}
	// A copy is compared with what it is a copy of, whatever was made since.
	if err := m.Store.Reserve(&image.Record{Name: "r.copy", Recipe: "r", From: first.Name, At: m.Now()}); err != nil {
		t.Fatal(err)
	}
	if got, err := m.Before(t.Context(), "r.copy"); err != nil || got != first.Name {
		t.Errorf("got %s, %v", got, err)
	}
	// One that was made here is on record, and another is read.
	if r, err := m.Describe(t.Context(), first.Name); err != nil || r.ID != "u-1" {
		t.Errorf("got %+v, %v", r, err)
	}
	// So is one that somebody has packed again.
	f.id = "u-2"
	if r, err := m.Describe(t.Context(), first.Name); err != nil || r.ID != "" || len(r.Packages) != 1 {
		t.Errorf("got %+v, %v", r, err)
	}
	// Without the folder that was packed there is only the record. Nodes need no more than the file.
	f.id = ""
	root := filepath.Join(first.Folder, "rootimg")
	if err := os.Rename(root, root+".away"); err != nil {
		t.Fatal(err)
	}
	if r, err := m.Describe(t.Context(), first.Name); err != nil || r.ID != "u-1" {
		t.Errorf("got %+v, %v", r, err)
	}
	if err := os.Rename(root+".away", root); err != nil {
		t.Fatal(err)
	}
	// What is deleted is only on record.
	defined := f.images[first.Name]
	delete(f.images, first.Name)
	if r, err := m.Describe(t.Context(), first.Name); err != nil || r.ID != "u-1" {
		t.Errorf("got %+v, %v", r, err)
	}
	f.images[first.Name], f.id = defined, ""
	if err := os.MkdirAll(filepath.Join(f.images["r"]["rootimgdir"], "rootimg"), 0o755); err != nil {
		t.Fatal(err)
	}
	if r, err := m.Describe(t.Context(), "r"); err != nil || len(r.Packages) != 1 || r.ID != "" {
		t.Errorf("got %+v, %v", r, err)
	}
	var r *reason.Reason
	if _, err := m.Describe(t.Context(), "bare"); !errors.As(err, &r) || r.Code != reason.Incomplete {
		t.Errorf("got %v", err)
	}
}
