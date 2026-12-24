package hook

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"reflect"
	"strings"
	"testing"

	"github.com/kanggu12/xcat-tower/internal/core/reason"
	"github.com/kanggu12/xcat-tower/internal/core/settings"
	"github.com/kanggu12/xcat-tower/internal/machine/run"
)

func names(all []settings.Hook) string {
	var names []string
	for _, h := range all {
		names = append(names, h.Run[0])
	}
	return strings.Join(names, " ")
}

func TestSet(t *testing.T) {
	all := []settings.Hook{
		{On: "task.before", Run: []string{"any"}},
		{On: "task.before", Tasks: []string{"rollback", "deploy"}, Run: []string{"some"}},
		{On: "task.done", Run: []string{"after"}},
	}
	for _, c := range []struct{ on, kind, want string }{
		{"task.before", "deploy", "any some"},
		{"task.before", "build", "any"},
		{"task.before", "rollback", "some"}, // Only what was made for it.
		{"task.before", "abort", ""},
		{"task.done", "deploy", "after"},
		{"build.done", "build", ""},
	} {
		if got := names(Set(all, c.on, c.kind)); got != c.want {
			t.Errorf("%s of %s: got %q, want %q", c.on, c.kind, got, c.want)
		}
	}
	if names(all) != "any some after" {
		t.Error("the settings themselves have changed")
	}
}

// runs keeps what was run. The commands named in it fail.
type runs struct {
	bad map[string]bool
	ran []run.Cmd
}

func (r *runs) Run(_ context.Context, c run.Cmd) (run.Result, error) {
	r.ran = append(r.ran, c)
	if r.bad[c.Args[0]] {
		return run.Result{}, errors.New(c.Args[0] + " says no")
	}
	return run.Result{}, nil
}

func TestRun(t *testing.T) {
	yes, no := true, false
	hooks := []settings.Hook{
		{Run: []string{"tell", "{image} on {nodes}", "{task}"}, MustPass: &no},
		{Run: []string{"check"}, MustPass: &yes},
		{Run: []string{"later"}, MustPass: &no},
	}
	r := &runs{bad: map[string]bool{"tell": true}}
	var said []string
	say := func(s string) error { said = append(said, s); return nil }
	c := Call{On: BuildDone, Task: "t7", Kind: "build", Image: "i.1", Nodes: []string{"n1", "n2"}}
	if err := Run(t.Context(), r, nil, hooks, c, io.Discard, say); err != nil || len(r.ran) != 3 || !reflect.DeepEqual(said, []string{"tell says no"}) {
		t.Errorf("got %v, %v, %v", err, r.ran, said)
	}
	if got := r.ran[0].Args; !reflect.DeepEqual(got, []string{"tell", "i.1 on n1,n2", "t7"}) {
		t.Errorf("got %q", got)
	}
	var ids []string
	for _, c := range r.ran {
		var told Call
		if err := json.Unmarshal([]byte(c.Stdin), &told); err != nil || told.Type != "hook" || told.Format != 1 || told.Image != "i.1" {
			t.Errorf("%v: got %q", err, c.Stdin)
		}
		ids = append(ids, told.ID)
	}
	if got := strings.Join(ids, " "); got != "t7:build.done:0 t7:build.done:1 t7:build.done:2" {
		t.Errorf("got %s", got)
	}

	// One that has to pass ends it.
	r = &runs{bad: map[string]bool{"check": true}}
	err := Run(t.Context(), r, nil, hooks, c, io.Discard, say)
	var why *reason.Reason
	if !errors.As(err, &why) || why.Code != reason.Refusal || why.About != "check says no" || len(r.ran) != 2 {
		t.Errorf("got %v after %d", err, len(r.ran))
	}

	// What was stopped has not refused anything.
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if err := Run(ctx, r, nil, hooks, c, io.Discard, say); !errors.Is(err, context.Canceled) {
		t.Errorf("got %v", err)
	}
}
