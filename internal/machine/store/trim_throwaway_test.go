//go:build linux && throwaway

package store

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/kanggu12/xcat-tower/internal/core/image"
	"github.com/kanggu12/xcat-tower/internal/core/rollout"
	"github.com/kanggu12/xcat-tower/internal/core/task"
)

// did writes down a task that did something to nodes, or made an image, some days ago. It
// has ended unless days is below zero.
func did(t *testing.T, s *Store, days int, p *rollout.Plan) string {
	t.Helper()
	at := time.Now().AddDate(0, 0, -max(days, -days))
	k, lock, err := s.Begin(task.Plan{Kind: "deploy", At: at}, map[string][]byte{"script": []byte("true\n")}, p)
	if err != nil {
		t.Fatal(err)
	}
	lock.Release()
	r, err := s.Take(k.ID)
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	r.Now = func() time.Time { return at }
	if p != nil {
		for _, n := range p.Nodes {
			add(t, r, goes(rollout.Ready, n.Name))
		}
	}
	if days >= 0 {
		add(t, r, task.Event{What: task.Ended, Result: task.OK})
	}
	if err := s.Note(Entry{At: at, Task: k.ID}); err != nil {
		t.Fatal(err)
	}
	return k.ID
}

// tasks is the folders of tasks there are, whole or not.
func tasks(t *testing.T, s *Store) string {
	t.Helper()
	found, err := os.ReadDir(s.path("tasks"))
	if err != nil {
		t.Fatal(err)
	}
	var all []string
	for _, f := range found {
		all = append(all, f.Name())
	}
	slices.Sort(all)
	return strings.Join(all, " ")
}

func TestTrim(t *testing.T) {
	s := open(t)
	now := time.Now()
	trim := func(later int) error { return s.Trim(now.AddDate(0, 0, later-100), now.AddDate(0, 0, later)) }
	was := nodes(true, "n1")
	was.Nodes[0].Ran = "a.0"
	did(t, s, 300, nil)               // t1: nothing goes by it.
	did(t, s, 299, was)               // t2: the last one that has seen n1 run something.
	did(t, s, 298, nodes(true, "n1")) // t3: what n1 had before is in the next one.
	did(t, s, 297, nodes(true, "n1")) // t4: the way back of n1.
	did(t, s, -296, nil)              // t5: it has never ended.
	made := did(t, s, 295, nil)       // t6
	lost := did(t, s, 294, nil)       // t7: the image that it made is deleted.
	did(t, s, 99, nil)                // t8: it is not old yet.
	for name, id := range map[string]string{"r.1": made, "r.2": lost} {
		if err := s.Reserve(&image.Record{Name: name, Recipe: "r", Task: id, Packages: []string{"bash"}}); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.SaveDeletion(&image.Deletion{Name: "r.2", Gone: now}); err != nil {
		t.Fatal(err)
	}
	// A link in one of them leads to something else, which is not a part of it.
	outside := filepath.Join(t.TempDir(), "kept")
	if err := os.MkdirAll(outside, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(outside, "file"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, s.Path("t1", "link")); err != nil {
		t.Fatal(err)
	}
	// And a process was killed while it deleted another one.
	if err := os.MkdirAll(s.path("tasks", gone+"t0", "requests"), 0o700); err != nil {
		t.Fatal(err)
	}

	if err := trim(0); err != nil {
		t.Fatal(err)
	}
	if got := tasks(t, s); got != "t2 t4 t5 t6 t8" {
		t.Errorf("there are %s", got)
	}
	if _, err := os.Stat(filepath.Join(outside, "file")); err != nil {
		t.Error("it went out of the records:", err)
	}
	past, err := s.Past()
	if err != nil || past["n1"].Task != "t4" || !past["n1"].Seen {
		t.Errorf("%v, the way back of n1 is %+v", err, past["n1"])
	}
	entries, err := s.Entries()
	if err != nil || len(entries) != 1 || entries[0].Task != "t8" {
		t.Errorf("%v, the list has %+v", err, entries)
	}

	// Once a day is enough.
	if err := s.write("trimmed", nil); err != nil {
		t.Fatal(err)
	}
	if err := s.Trim(now, now); err != nil {
		t.Fatal(err)
	}
	if got := tasks(t, s); got != "t2 t4 t5 t6 t8" {
		t.Errorf("there are %s an hour later", got)
	}
	// The last one stays however old it is: another task would get its number again.
	if err := trim(1000); err != nil {
		t.Fatal(err)
	}
	if got := tasks(t, s); got != "t2 t4 t5 t6 t8" {
		t.Errorf("there are %s in the end", got)
	}
	// Of an image that is long gone nobody needs the packages. That it was made here stays.
	made1, err1 := s.Image("r.1")
	made2, err2 := s.Image("r.2")
	if err1 != nil || err2 != nil || len(made1.Packages) != 1 || made2.Packages != nil || made2.Task != lost {
		t.Errorf("got %+v, %v and %+v, %v", made1, err1, made2, err2)
	}
	if id := did(t, s, 0, nil); id != "t9" {
		t.Errorf("the next one is %s", id)
	}
}

// What nobody knows is not deleted, and a task that somebody has open is not, either.
func TestTrimLeavesWhatIsNotItsOwn(t *testing.T) {
	s := open(t)
	now := time.Now()
	for range 3 {
		did(t, s, 300, nil)
	}
	if err := os.MkdirAll(s.Path("t1", "notes/more"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(s.Path("t1", "notes/more/mine"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	lock, err := s.hold(filepath.Join("tasks", "t2", "lock"), false)
	if err != nil {
		t.Fatal(err)
	}
	defer lock.Release()
	if err := s.Trim(now.AddDate(0, 0, -100), now); err == nil {
		t.Error("it says nothing about a folder that it does not know")
	}
	if _, err := os.Stat(s.path("tasks", gone+"t1", "notes/more/mine")); err != nil {
		t.Error("a file that is not its own is gone:", err)
	}
	if got := tasks(t, s); got != gone+"t1 t2 t3" {
		t.Errorf("there are %s", got)
	}
	if err := os.RemoveAll(s.path("tasks", gone+"t1")); err != nil {
		t.Fatal(err)
	}
	if err := s.Trim(now.AddDate(0, 0, -100), now); err != nil {
		t.Fatal(err)
	}
	if got := tasks(t, s); got != "t2 t3" {
		t.Errorf("there are %s: one that somebody has is not to be deleted", got)
	}
}
