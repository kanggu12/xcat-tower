//go:build linux && throwaway

package work

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/kanggu12/xcat-tower/internal/core/reason"
	"github.com/kanggu12/xcat-tower/internal/core/task"
	"github.com/kanggu12/xcat-tower/internal/machine/run"
	"github.com/kanggu12/xcat-tower/internal/machine/store"
	"github.com/kanggu12/xcat-tower/internal/testutil/throwaway"
)

// In a test of Start, this program is started again to do the work.
func TestMain(m *testing.M) {
	if len(os.Args) > 2 && os.Args[1] == Command {
		os.Exit(worker(os.Args[2]))
	}
	throwaway.Main(m)
}

func worker(id string) int {
	if os.Getenv("WORK") == "refuse" {
		println("it has begun\nit goes on\nit cannot")
		return 1
	}
	s, err := store.Open(os.Getenv("STORE"), false)
	if err != nil {
		println(err.Error())
		return 1
	}
	take := s.Take
	if len(os.Args) > 3 && os.Args[3] == Given {
		take = func(id string) (*store.Record, error) { return s.Receive(id, os.NewFile(run.Given, "given")) }
	}
	r, err := take(id)
	if err != nil {
		println(err.Error())
		return 1
	}
	defer r.Close()
	println("at work")
	if err := Run(context.Background(), r, []Step{sleep("first", 200*time.Millisecond), sleep("second", 200*time.Millisecond)}); err != nil {
		return 1
	}
	return 0
}

func sleep(name string, d time.Duration) Step {
	return Step{Name: name, Do: func(ctx context.Context, say func(string) error) error {
		if err := say(name + " says"); err != nil {
			return err
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(d):
			return nil
		}
	}}
}

func fails(name string, err error) Step {
	return Step{Name: name, Do: func(context.Context, func(string) error) error { return err }}
}

func records(t *testing.T) (*store.Store, string) {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "state")
	s, err := store.Open(dir, false)
	if err != nil {
		t.Fatal(err)
	}
	return s, dir
}

// do has the steps done as a task, and returns the task after that.
func do(t *testing.T, s *store.Store, during func(id string), steps ...Step) *store.Task {
	t.Helper()
	p, err := s.New(task.Plan{Kind: task.Build}, nil)
	if err != nil {
		t.Fatal(err)
	}
	r, err := s.Take(p.ID)
	if err != nil {
		t.Fatal(err)
	}
	if during != nil {
		go during(p.ID)
	}
	if err := Run(t.Context(), r, steps); err != nil {
		t.Fatal(err)
	}
	r.Close()
	got, err := s.Task(p.ID)
	if err != nil {
		t.Fatal(err)
	}
	return got
}

func names(t *store.Task) string {
	var all []string
	for _, s := range t.Steps {
		all = append(all, s.Name)
	}
	return strings.Join(all, " ")
}

func TestStepsAreDoneInTurn(t *testing.T) {
	s, _ := records(t)
	got := do(t, s, nil, sleep("a", 0), sleep("b", 0))
	if got.Result != task.OK || names(got) != "a b" || got.Steps[1].Says != "b says" || got.Steps[1].Ended.IsZero() || got.Running {
		t.Errorf("got %+v", got)
	}
}

func TestAStepThatFailsEndsTheTask(t *testing.T) {
	s, _ := records(t)
	for err, want := range map[error]string{
		reason.New(reason.NotPacked, "i"):   "not-packed: i",
		errors.New("genimage ended with 1"): "error: genimage ended with 1",
	} {
		got := do(t, s, nil, sleep("a", 0), fails("b", err), sleep("c", 0))
		if got.Result != task.Broke || names(got) != "a b" || got.Err == nil || got.Err.Error() != want || got.Steps[1].Err == nil {
			t.Errorf("%v: got %+v", err, got)
		}
	}
}

// The steps after one that they can do without are done, and the task has failed for the
// first reason.
func TestAStepThatOthersCanDoWithout(t *testing.T) {
	s, _ := records(t)
	got := do(t, s, nil, fails("a", Pass(reason.New(reason.Busy, "i"))), sleep("b", 0), fails("c", Pass(errors.New("later"))), sleep("d", 0))
	if got.Result != task.Broke || names(got) != "a b c d" || got.Err == nil || got.Err.Error() != "busy: i" || got.Steps[0].Err == nil || got.Steps[1].Err != nil {
		t.Errorf("got %+v, %v", got, got.Err)
	}
	if got := do(t, s, nil, fails("a", Pass(errors.New("one"))), fails("b", errors.New("two")), sleep("c", 0)); names(got) != "a b" || got.Err.Error() != "error: two" {
		t.Errorf("got %+v, %v", got, got.Err)
	}
}

// What a step has come to that is not cut off is on record, and not who wanted to stop it.
func TestAnErrorThatStands(t *testing.T) {
	for _, c := range []struct {
		err          error
		result, want string
	}{
		{errors.New("cut off"), task.Stopped, reason.Aborted},
		{Stands(reason.New(reason.Busy, "i")), task.Broke, reason.Busy},
		{Pass(Stands(reason.New(reason.Busy, "i"))), task.Broke, reason.Busy},
		{Pass(reason.New(reason.Busy, "i")), task.Stopped, reason.Aborted},
	} {
		s, _ := records(t)
		id := make(chan string, 1) // The step learns its task from here.
		got := do(t, s, func(of string) { id <- of }, Step{Name: "a", Do: func(ctx context.Context, _ func(string) error) error {
			if _, err := s.Ask(<-id, store.Request{What: Abort, By: "me", At: time.Now()}); err != nil {
				t.Error(err)
			}
			<-ctx.Done()
			return c.err
		}}, sleep("b", 0))
		var why *reason.Reason
		if got.Result != c.result || !errors.As(got.Err, &why) || why.Code != c.want || names(got) != "a" {
			t.Errorf("%v: got %+v, %v", c.err, got, got.Err)
		}
	}
}

func TestAbort(t *testing.T) {
	s, _ := records(t)
	got := do(t, s, func(id string) {
		time.Sleep(100 * time.Millisecond)
		if _, err := s.Ask(id, store.Request{What: Abort, By: "alice", At: time.Now()}); err != nil {
			t.Error(err)
		}
	}, sleep("a", time.Minute), sleep("b", 0))
	if got.Result != task.Stopped || names(got) != "a" || got.Err == nil || got.Err.Error() != "aborted: alice" || got.Asked != Abort {
		t.Errorf("got %+v, %v", got, got.Err)
	}
	if took := got.Ended.Sub(got.Began); took > 5*time.Second {
		t.Errorf("it took %s", took)
	}
}

// A program that is running when somebody aborts ends too, and so does the step.
func TestAbortEndsTheProgram(t *testing.T) {
	s, _ := records(t)
	got := do(t, s, func(id string) {
		time.Sleep(100 * time.Millisecond)
		_, _ = s.Ask(id, store.Request{What: Abort, By: "alice", At: time.Now()})
	}, Step{Name: "a", Do: func(ctx context.Context, _ func(string) error) error {
		_, err := run.Local{}.Run(ctx, run.Cmd{Args: []string{"sleep", "300"}, Timeout: time.Hour})
		return err
	}})
	if got.Result != task.Stopped || got.Err.Error() != "aborted: alice" {
		t.Errorf("got %+v, %v", got, got.Err)
	}
}

func TestStart(t *testing.T) {
	s, dir := records(t)
	p, err := Start(s, task.Plan{Kind: task.Build}, map[string][]byte{"settings.json": []byte("{}")}, nil, []string{"STORE=" + dir, "XCAT_TOWER_THROWAWAY=1"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	var seen []string
	var out strings.Builder
	got, err := Follow(t.Context(), s, p.ID, View{Event: func(e task.Event) { seen = append(seen, e.What) }, Output: &out})
	if err != nil {
		t.Fatal(err)
	}
	if got.Result != task.OK || names(got) != "first second" || out.String() != "at work\n" {
		t.Errorf("got %+v, %q", got, out.String())
	}
	if want := "started begins says done begins says done ended"; strings.Join(seen, " ") != want {
		t.Errorf("saw %v", seen)
	}
}

func TestStartOfWhatCannotStart(t *testing.T) {
	s, dir := records(t)
	p, err := Start(s, task.Plan{Kind: task.Build}, nil, nil, []string{"STORE=" + dir, "WORK=refuse"}, nil)
	var r *reason.Reason
	if !errors.As(err, &r) || r.Code != reason.NotStarted || r.About != "it cannot" {
		t.Errorf("got %v", err)
	}
	if got, err := s.Task(p.ID); err != nil || got.Running || got.Result != "" || !got.Began.IsZero() {
		t.Errorf("got %+v, %v", got, err)
	}
}

// Asking a task that no process works at starts one, and it knows of the request.
func TestAskOfATaskThatWasCutOff(t *testing.T) {
	s, dir := records(t)
	p, err := s.New(task.Plan{Kind: task.Build}, nil)
	if err != nil {
		t.Fatal(err)
	}
	env := []string{"STORE=" + dir, "XCAT_TOWER_THROWAWAY=1"}
	if err := Ask(t.Context(), s, p.ID, store.Request{What: Abort, By: "alice", At: time.Now()}, env); err != nil {
		t.Fatal(err)
	}
	got, err := Follow(t.Context(), s, p.ID, View{})
	if err != nil || got.Result != task.Stopped || got.Owner != 1 {
		t.Errorf("%v, got %+v", err, got)
	}
	if err := Ask(t.Context(), s, p.ID, store.Request{What: "pause", By: "alice", At: time.Now()}, env); !errors.Is(err, store.ErrEnded) {
		t.Errorf("got %v", err)
	}
}

// Asking one that is at work starts no other.
func TestAskOfATaskAtWork(t *testing.T) {
	s, dir := records(t)
	do(t, s, func(id string) {
		time.Sleep(100 * time.Millisecond)
		if err := Ask(t.Context(), s, id, store.Request{What: "pause", By: "alice", At: time.Now()}, []string{"STORE=" + dir, "WORK=refuse"}); err != nil {
			t.Error(err)
		}
	}, sleep("a", 2*time.Second))
}
