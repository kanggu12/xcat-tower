//go:build linux

package report

import (
	"bytes"
	"encoding/json"
	"testing"
	"time"

	"github.com/kanggu12/xcat-tower/internal/core/boot"
	"github.com/kanggu12/xcat-tower/internal/core/cluster"
	"github.com/kanggu12/xcat-tower/internal/core/reason"
	"github.com/kanggu12/xcat-tower/internal/core/rollout"
	"github.com/kanggu12/xcat-tower/internal/core/state"
	"github.com/kanggu12/xcat-tower/internal/core/task"
	"github.com/kanggu12/xcat-tower/internal/engine/diagnose"
	"github.com/kanggu12/xcat-tower/internal/engine/look"
	"github.com/kanggu12/xcat-tower/internal/machine/logs"
	"github.com/kanggu12/xcat-tower/internal/machine/store"
)

func finding(name string, s state.State, causes ...error) diagnose.Finding {
	n := look.Node{Node: cluster.Node{Name: name, Status: "netbooting"}, State: s}
	if s == state.NoAnswer {
		n.Why = reason.New(reason.SSH, "No route to host")
	}
	return diagnose.Finding{Node: n, Causes: causes}
}

func TestDiagnosisOfSeveral(t *testing.T) {
	refused := reason.New(reason.FileRefused, "404 /install/a")
	var b bytes.Buffer
	Text{W: &b, ASCII: true}.Diagnosis(&look.View{}, []diagnose.Finding{
		finding("cn1", state.Same), finding("cn2", state.NoAnswer, refused), finding("cn3", state.Off), finding("cn4", state.NoAnswer, refused, reason.New(reason.BMCSilent, "timeout")),
		finding("cn5", state.NoAnswer, refused),
	})
	want := `! cn2,cn5  no answer
    it was not given a file: 404 /install/a

# cn1  match
    nothing wrong was found

- cn3  off

! cn4  no answer
    it was not given a file: 404 /install/a
    its BMC does not answer either: timeout
`
	if b.String() != want {
		t.Errorf("got\n%s\nwant\n%s", b.String(), want)
	}
}

func TestDiagnosisOfOne(t *testing.T) {
	at := time.Date(2026, 12, 24, 23, 59, 50, 0, time.Local)
	f := finding("cn2", state.NoAnswer, reason.New(reason.FileRefused, "404 /install/a"))
	in := func(s int, step boot.Step, what, bad string) boot.Event {
		return boot.Event{At: at.Add(time.Duration(s) * time.Second), Step: step, What: what, Bad: bad}
	}
	f.Start = boot.Start{Tries: 3, Events: []boot.Event{
		in(0, boot.On, "", ""), in(3, boot.Asks, "", ""), in(3, boot.Asks, "", ""), in(4, boot.Address, "10.0.0.2", ""), in(12, boot.System, "404 /install/a", reason.FileRefused),
		in(17, boot.System, "404 /install/a", reason.FileRefused),
	}}
	f.Touch = &store.Touch{Task: &store.Task{Plan: task.Plan{ID: "t7", Kind: task.Deploy}}, State: rollout.Failed, Why: task.Why{Code: reason.BMCSilent, About: "timeout"}, At: at}
	f.Console = &logs.Console{Path: "/var/log/consoles/cn2", At: at, Lines: []string{"0", "1", "2", "3", "4", "5", "6", "7", "8"}}
	v := &look.View{At: at.Add(time.Minute)}
	var b bytes.Buffer
	Text{W: &b, ASCII: true}.Diagnosis(v, []diagnose.Finding{f})
	want := `! cn2  no answer

  ! it was not given a file: 404 /install/a

Last start
  Dec 24
  23:59:50  # switched on
  23:59:53  # asks
  23:59:54  # address       10.0.0.2
  Dec 25
  00:00:02  ! initrd runs   it was not given a file: 404 /install/a  tried 3 times

  Why          ssh: No route to host
  Runs         unknown                not asked yet
  Assigned     no osimage
  xCAT status  netbooting
  Last task    t7 deploy  failed      its BMC does not answer either: timeout, 1 min ago

Console  /var/log/consoles/cn2, 1 min ago
  1
  2
  3
  4
  5
  6
  7
  8
`
	if b.String() != want {
		t.Errorf("got\n%s\nwant\n%s", b.String(), want)
	}

	b.Reset()
	NewLines(&b).Diagnosis(v, []diagnose.Finding{f, finding("cn9", state.Off)})
	d := json.NewDecoder(&b)
	var first, second diagnosis
	if err := d.Decode(&first); err != nil {
		t.Fatal(err)
	}
	if err := d.Decode(&second); err != nil {
		t.Fatal(err)
	}
	if first.CameTo != "system" || len(first.Steps) != 6 || first.Causes[0].Code != reason.FileRefused || first.Task.Why.Code != reason.BMCSilent || len(first.Console.Lines) != 9 {
		t.Errorf("got %+v", first)
	}
	// What is not there is there as null or [], so that programs need not ask for it.
	if second.Causes == nil || second.Steps == nil || second.Console != nil || second.Task != nil || second.CameTo != "nowhere" {
		t.Errorf("got %+v", second)
	}
}
