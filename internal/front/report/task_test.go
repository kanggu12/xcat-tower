//go:build linux

package report

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/kanggu12/xcat-tower/internal/core/image"
	"github.com/kanggu12/xcat-tower/internal/core/reason"
	"github.com/kanggu12/xcat-tower/internal/core/rollout"
	"github.com/kanggu12/xcat-tower/internal/core/task"
	"github.com/kanggu12/xcat-tower/internal/core/visible"
	"github.com/kanggu12/xcat-tower/internal/front/mark"
	"github.com/kanggu12/xcat-tower/internal/machine/store"
)

var noon = time.Date(2026, 12, 24, 12, 0, 0, 0, time.UTC)

func TestTook(t *testing.T) {
	for d, want := range map[time.Duration]string{
		0: "0.0 s", 1500 * time.Millisecond: "1.5 s", 42 * time.Second: "42 s", 205 * time.Second: "3 min 25 s", 125 * time.Minute: "2 h 5 min",
		-time.Second: "0.0 s", // The clock was set back.
	} {
		if got := Took(d); got != want {
			t.Errorf("%s: got %q, want %q", d, got, want)
		}
	}
}

// doing is a task that has come to the second of its steps.
func doing(result string, running bool) *store.Task {
	k := &store.Task{Plan: task.Plan{ID: "t7", Kind: "build", Images: []string{"r.1"}, By: "me", At: noon}, Running: running}
	k.Result = result
	k.Began = noon
	k.Steps = []task.Step{{Name: "define", Began: noon, Ended: noon.Add(time.Second)}, {Name: "genimage", Began: noon.Add(time.Second)}}
	return k
}

// stopped is a task that was last said to be in a phase.
func stopped(phase rollout.Phase, running bool) *store.Task {
	k := doing("", running)
	k.Phase = string(phase)
	return k
}

func TestHowFarATaskHasCome(t *testing.T) {
	for _, c := range []struct {
		k    *store.Task
		want mark.Went
	}{
		{doing("", true), mark.Going}, {doing("", false), mark.Cut}, {doing(task.OK, false), mark.Done},
		{doing(task.Broke, false), mark.Failed}, {doing(task.Stopped, false), mark.Stopped},
		{stopped(rollout.Paused, true), mark.Going}, {stopped(rollout.Paused, false), mark.Paused}, {stopped(rollout.Resting, false), mark.Held},
		{stopped(rollout.Window, false), mark.Cut},
	} {
		if got := Went(c.k); got != c.want {
			t.Errorf("%q, running %v: got %s", c.k.Result, c.k.Running, got)
		}
	}
}

func TestStep(t *testing.T) {
	x := Text{ASCII: true}
	k := doing("", true)
	for _, c := range []struct {
		s     task.Step
		going bool
		want  string
	}{
		{k.Steps[0], true, "  # define       1.0 s"},
		{k.Steps[1], true, "  + genimage     1 min 0 s"},
		{k.Steps[1], false, "  ! genimage"}, // Nobody knows when it ended.
		{task.Step{Name: "check", Began: noon, Ended: noon, Err: reason.New(reason.Incomplete, "kernel")}, false, "  ! check        0.0 s         the image has no kernel"},
	} {
		if got := x.Step(c.s, c.going, noon.Add(61*time.Second)); got != c.want {
			t.Errorf("got  %q\nwant %q", got, c.want)
		}
	}
}

func TestTasksAndHistory(t *testing.T) {
	var b bytes.Buffer
	x := Text{W: &b, ASCII: true}
	x.Tasks([]*store.Task{doing("", true), doing(task.OK, false)}, noon.Add(time.Minute))
	x.History(Builds(map[string]*image.Record{
		"r.1": {Name: "r.1", Recipe: "r", At: noon, Whole: noon, Checked: noon, Files: []image.File{{Name: "rootimg.cpio.gz", Size: 1 << 30}}, Kernel: "6.1", By: "me", Note: "the first"},
		"r.2": {Name: "r.2", Recipe: "r", At: noon.Add(time.Second), Whole: noon, Rejected: "no driver", Note: "the second"},
		"r.0": {Name: "r.0", Recipe: "r", Note: "brought, and nobody knows from when"},
		"a.1": {Name: "a.1", Recipe: "a", At: noon},
		"a.2": {Name: "a.2", Recipe: "a", At: noon.Add(time.Second), Whole: noon},
		"a.3": {Name: "a.3", Recipe: "a", At: noon.Add(2 * time.Second), Whole: noon},
		"a.4": {Name: "a.4", Recipe: "a", At: noon.Add(3 * time.Second), Whole: noon, Checked: noon},
	}, ""), map[string]*image.Deletion{"a.3": {Began: noon, Gone: noon}, "a.4": {Began: noon}, "r.1": {}}, noon.Add(time.Hour))
	want := `  TASK  ACTION  OSIMAGE  NODES  STATE      STARTED  BY  AT
+ t7    build   r.1             running  1 min ago  me  genimage
# t7    build   r.1             done     1 min ago  me
  OSIMAGE  STATE                BUILT  SIZE  KERNEL  BY  NOTE
! a.4      partly deleted  59 min ago
  a.3      deleted         59 min ago
- a.2      not checked     59 min ago
! a.1      unfinished         1 h ago

! r.2      rejected        59 min ago                    no driver
# r.1      ready              1 h ago  1.0G  6.1     me  the first
! r.0      unfinished                                    brought, and nobody knows from when
`
	if b.String() != want {
		t.Errorf("got\n%s\nwant\n%s", b.String(), want)
	}
	if got := Builds(map[string]*image.Record{"r.1": {Recipe: "r"}, "a.1": {Recipe: "a"}}, "a"); len(got) != 1 {
		t.Errorf("got %v", got)
	}
}

// Every line is an object of its own, and none has a time that has not come.
func TestTaskLines(t *testing.T) {
	var b bytes.Buffer
	l := NewLines(&b)
	l.Task(doing("", true))
	l.Event("t7", task.Event{Seq: 3, What: task.Begins, Step: "define"})
	l.Build(&image.Record{Name: "r.1", Recipe: "r", From: "r.0"}, nil)
	l.Audit([]store.Entry{{By: "me", Command: []string{"build", "r"}}})
	l.Done("build", 1, "t7", true, reason.New(reason.NoRoom, "2/1"))
	lines := strings.Split(strings.TrimSpace(b.String()), "\n")
	for i, want := range []string{
		`"type":"task","id":"t7","kind":"build","state":"running"`, `"type":"event","task":"t7","seq":3`, `"type":"build","name":"r.1"`,
		`"type":"entry"`, `"type":"result","format":1,"command":"build","exit":1`,
	} {
		if !json.Valid([]byte(lines[i])) || !strings.Contains(lines[i], want) || strings.Contains(lines[i], "0001-01-01") && i != 1 && i != 3 {
			t.Errorf("%s is not in %s", want, lines[i])
		}
	}
	if !strings.Contains(lines[0], `"ended":null`) || !strings.Contains(lines[4], `"error":{"code":"no-room","about":"2/1"},"task":"t7","changed":true`) {
		t.Errorf("got\n%s", b.String())
	}
}

func TestTheTextOfADiff(t *testing.T) {
	var b bytes.Buffer
	x := Text{W: &b, ASCII: true}
	x.Diff("a", "b", &image.Changes{
		Kernel:   []image.Change{{Old: "6.1", New: "6.2"}},
		Packages: []image.Change{{Name: "vim", Old: "8", New: "9"}, {Name: "tmux", New: "3"}, {Name: "nano", Old: "5"}},
		Attrs:    []image.Change{{Name: "addkcmdline", Old: "quiet", New: "quiet debug"}},
		Lists:    []image.Text{{Path: "/p", Lines: []string{"-nano", "+tm\x1bux"}}},
	})
	x.Diff("a", "a", &image.Changes{})
	want := `a -> b
  Kernel  6.1 -> 6.2

3 packages
  vim   8 -> 9
+ tmux  3
- nano  5

Definition
  addkcmdline  quiet -> quiet debug

/p
- nano
+ tm` + visible.Text("\x1b") + `ux
a -> a
No differences on record.
`
	if b.String() != want {
		t.Errorf("got\n%s\nwant\n%s", b.String(), want)
	}
}

// Somebody who has just asked a task to stop sees that it has heard, while nodes are on their way.
func TestATaskThatWasAskedToStop(t *testing.T) {
	for want, k := range map[string]*store.Task{
		"running": stopped(rollout.Window, true), "pausing": stopped(rollout.Stopping, true), "aborting": stopped(rollout.Aborting, true),
		"paused": stopped(rollout.Paused, false), "interrupted": stopped(rollout.Stopping, false),
	} {
		if got := Stands(k); got != want {
			t.Errorf("%s is said to be %q", want, got)
		}
	}
}
