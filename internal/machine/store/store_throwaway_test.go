//go:build linux && throwaway

package store

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/kanggu12/xcat-tower/internal/core/reason"
	"github.com/kanggu12/xcat-tower/internal/core/task"
)

func open(t *testing.T) *Store {
	t.Helper()
	s, err := Open(filepath.Join(t.TempDir(), "records"), false)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func begin(t *testing.T, s *Store) string {
	t.Helper()
	p, err := s.New(task.Plan{Kind: task.Build, Images: []string{"a.1"}}, map[string][]byte{"script": []byte("true\n")})
	if err != nil {
		t.Fatal(err)
	}
	return p.ID
}

func TestTasksHaveNumbersInTurn(t *testing.T) {
	s := open(t)
	var all sync.WaitGroup
	for range 12 { // At the same time, as from several terminals.
		all.Go(func() {
			if _, err := s.New(task.Plan{Kind: task.Build}, nil); err != nil {
				t.Error(err)
			}
		})
	}
	all.Wait()
	tasks, err := s.Tasks()
	if err != nil || len(tasks) != 12 || tasks[0].ID != "t12" || tasks[11].ID != "t1" {
		t.Fatalf("%v, %d tasks", err, len(tasks))
	}
}

func TestOneProcessWorksAtATask(t *testing.T) {
	s := open(t)
	id := begin(t, s)
	r, err := s.Take(id)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.Take(id); !errors.Is(err, ErrHeld) {
		t.Errorf("a second one got it: %v", err)
	}
	if got, err := s.Task(id); err != nil || !got.Running || got.Owner != 1 {
		t.Errorf("%v, got %+v", err, got)
	}
	r.Close()
	if got, err := s.Task(id); err != nil || got.Running || !got.Alive() {
		t.Errorf("cut off: %v, got %+v", err, got)
	}
	r, err = s.Take(id)
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	if got, err := s.Task(id); err != nil || got.Owner != 2 {
		t.Errorf("%v, got %+v", err, got)
	}
}

// Those who look at a task never take each other for the one that works at it.
func TestLookersDoNotLookBusy(t *testing.T) {
	s := open(t)
	id := begin(t, s)
	r, err := s.Take(id)
	if err != nil {
		t.Fatal(err)
	}
	r.Close()
	var all sync.WaitGroup
	for range 8 {
		all.Go(func() {
			for range 200 {
				if got, err := s.Task(id); err != nil || got.Running {
					t.Errorf("%v, running %v", err, got != nil && got.Running)
					return
				}
			}
		})
	}
	all.Wait()
}

func TestHalfALineSaysNothing(t *testing.T) {
	s := open(t)
	id := begin(t, s)
	r, err := s.Take(id)
	if err != nil {
		t.Fatal(err)
	}
	if err := r.Add(task.Event{What: task.Begins, Step: "define"}); err != nil {
		t.Fatal(err)
	}
	r.Close()
	name := s.Path(id, "events.jsonl")
	text, err := os.ReadFile(name)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(name, append(text, `{"seq":3,"event":"do`...), 0o600); err != nil {
		t.Fatal(err)
	}
	if got, err := s.Events(id); err != nil || len(got) != 2 {
		t.Fatalf("%v, %d events", err, len(got))
	}
	if r, err = s.Take(id); err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	got, err := s.Events(id)
	if err != nil || len(got) != 3 || got[2].Seq != 3 || got[2].Owner != 2 {
		t.Fatalf("%v, got %+v", err, got)
	}
}

// A damaged line in the middle is not passed over: what it said is not known.
func TestADamagedLineIsAnError(t *testing.T) {
	s := open(t)
	id := begin(t, s)
	if err := os.WriteFile(s.Path(id, "events.jsonl"), []byte("{\"seq\":1}\nxx\n{\"seq\":3}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Task(id); err == nil || !strings.Contains(err.Error(), "events.jsonl:2") {
		t.Errorf("got %v", err)
	}
	if _, err := s.Take(id); err == nil {
		t.Error("it was taken")
	}
}

func TestATaskWithoutAPlanWasNeverAskedFor(t *testing.T) {
	s := open(t)
	begin(t, s)
	if err := os.Mkdir(s.path("tasks", "t2"), 0o700); err != nil {
		t.Fatal(err)
	}
	if got, err := s.Tasks(); err != nil || len(got) != 1 {
		t.Errorf("%v, %d tasks", err, len(got))
	}
	if id := begin(t, s); id != "t3" { // Its number is not given to another.
		t.Errorf("got %s", id)
	}
	id, lock := ask(t, s, nodes(true, "n1"))
	lock.Release()
	if err := os.Remove(s.path("tasks", id, "plan.json")); err != nil { // Its nodes are written down first.
		t.Fatal(err)
	}
	if got, err := s.Touched([]string{"n1"}); err != nil || len(got) != 0 {
		t.Errorf("%v, %v", err, got)
	}
}

func TestRequestsComeInOrderAndOnce(t *testing.T) {
	s := open(t)
	id := begin(t, s)
	r, err := s.Take(id)
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	now := time.Unix(1_800_000_000, 0)
	for i, what := range []string{"pause", "abort"} {
		if _, err := s.Ask(id, Request{What: what, By: "kim", At: now.Add(time.Duration(i))}); err != nil {
			t.Fatal(err)
		}
	}
	got, err := r.Requests()
	if err != nil || len(got) != 2 || got[0].What != "pause" || got[1].What != "abort" {
		t.Fatalf("%v, got %+v", err, got)
	}
	if got, err = r.Requests(); err != nil || len(got) != 0 {
		t.Errorf("%v, got %+v", err, got)
	}
}

func TestWhoOnlyLooksChangesNothing(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "records")
	s, err := Open(dir, true)
	if err != nil {
		t.Fatal(err)
	}
	if got, err := s.Tasks(); err != nil || len(got) != 0 {
		t.Errorf("%v, %d tasks", err, len(got))
	}
	if got, err := s.Entries(); err != nil || len(got) != 0 {
		t.Errorf("%v, %d entries", err, len(got))
	}
	if _, err := os.Lstat(dir); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("it made the folder: %v", err)
	}
}

func TestRecordsOfOthersAreLeftAlone(t *testing.T) {
	s := open(t)
	if err := os.WriteFile(s.path("format"), []byte("99\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	var newer *Newer
	for _, read := range []bool{true, false} {
		if _, err := Open(s.dir, read); !errors.As(err, &newer) || newer.Format != 99 {
			t.Errorf("read %v: got %v", read, err)
		}
	}
	if err := os.WriteFile(s.path("format"), []byte("1\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(s.dir, 0o770); err != nil {
		t.Fatal(err)
	}
	if _, err := Open(s.dir, false); err == nil {
		t.Error("a folder that a group can write to was taken")
	}
	link := filepath.Join(t.TempDir(), "link")
	if err := os.Symlink(s.dir, link); err != nil {
		t.Fatal(err)
	}
	if _, err := Open(link, false); err == nil {
		t.Error("a link was taken")
	}
}

// Somebody who names a folder in the settings makes it as folders are made.
func TestAnEmptyFolderIsClosedToOthers(t *testing.T) {
	dir := t.TempDir()
	if err := os.Chmod(dir, 0o755); err != nil { // Whatever the umask is.
		t.Fatal(err)
	}
	if _, err := Open(dir, true); err != nil {
		t.Errorf("an empty folder cannot be looked at: %v", err)
	}
	if st, err := os.Stat(dir); err != nil || st.Mode().Perm() != 0o755 {
		t.Errorf("it was changed by looking: %v, %v", st.Mode(), err)
	}
	if _, err := Open(dir, false); err != nil {
		t.Errorf("an empty folder was not taken: %v", err)
	}
	if st, err := os.Stat(dir); err != nil || st.Mode().Perm() != 0o700 {
		t.Errorf("it is still open: %v, %v", st.Mode(), err)
	}
	// One with something in it may have been written to by others.
	if err := os.Chmod(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	for _, read := range []bool{true, false} {
		if _, err := Open(dir, read); err == nil || !strings.Contains(err.Error(), "chmod go= "+dir) {
			t.Errorf("read %v: got %v", read, err)
		}
	}
	theirs := t.TempDir()
	if err := os.Chown(theirs, 4242, 4242); err != nil {
		t.Fatal(err)
	}
	if _, err := Open(theirs, false); err == nil {
		t.Error("the folder of another user was taken")
	}
}

func TestAudit(t *testing.T) {
	s := open(t)
	var all sync.WaitGroup
	for range 20 {
		all.Go(func() {
			if err := s.Note(Entry{By: "kim", Command: []string{"build", "a"}, Result: reason.Stopped}); err != nil {
				t.Error(err)
			}
		})
	}
	all.Wait()
	if got, err := s.Entries(); err != nil || len(got) != 20 || got[7].By != "kim" {
		t.Errorf("%v, %d entries", err, len(got))
	}
}

// Somebody can set the clock back while a task goes on. The times that its process works with
// have to tell all the same how long ago something was.
func TestTimesOutliveTheClock(t *testing.T) {
	s := open(t)
	id, lock := ask(t, s, nodes(true, "n1"))
	lock.Release()
	for range 2 { // The second process has what the first one wrote down.
		r, err := s.Take(id)
		if err != nil {
			t.Fatal(err)
		}
		e, err := r.Put(task.Event{What: task.Turns, To: "window"})
		if err != nil {
			t.Fatal(err)
		}
		all, err := r.Events()
		if err != nil {
			t.Fatal(err)
		}
		for _, e := range append(all[:len(all)-1], e) {
			if !strings.Contains(e.At.String(), " m=") { // How time shows that it has a reading that no clock changes.
				t.Errorf("%s has only what the clock said: %s", e.What, e.At)
			}
		}
		r.Close()
	}
}
