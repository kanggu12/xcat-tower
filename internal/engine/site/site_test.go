package site

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"

	"github.com/kanggu12/xcat-tower/internal/core/cluster"
	"github.com/kanggu12/xcat-tower/internal/core/fact"
	"github.com/kanggu12/xcat-tower/internal/core/reason"
	"github.com/kanggu12/xcat-tower/internal/core/settings"
	"github.com/kanggu12/xcat-tower/internal/machine/config"
	"github.com/kanggu12/xcat-tower/internal/machine/run"
	"github.com/kanggu12/xcat-tower/internal/machine/xcat"
)

// fake answers for the commands by their whole line.
type fake struct {
	mu    sync.Mutex
	lines map[string]string
	calls []string
}

func (f *fake) Run(_ context.Context, c run.Cmd) (run.Result, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	line := strings.Join(c.Args, " ")
	f.calls = append(f.calls, line)
	out, ok := f.lines[line]
	if !ok {
		return run.Result{}, &run.Failed{Name: c.Args[0], Exit: 1}
	}
	return run.Result{Stdout: out}, nil
}

func with(profiles map[string]settings.Profile, lines map[string]string) (*Site, *fake) {
	f := &fake{lines: lines}
	s := settings.Default()
	s.Profile = profiles
	s.Fill()
	return &Site{XCAT: &xcat.XCAT{Root: "/opt/xcat", Run: f}, Files: &config.Files{Settings: s}}, f
}

func power(status ...string) settings.Power { return settings.Power{Status: status} }

func TestEachNodeIsAskedWithItsOwnCommand(t *testing.T) {
	s, f := with(map[string]settings.Profile{
		"pdu":   {Nodes: "rack1", Power: power("pdu", "{nodes}", "status")},
		"plain": {Nodes: "rack2"},
	}, map[string]string{
		"/opt/xcat/bin/nodels rack1":      "a1\na2\na3\n",
		"/opt/xcat/bin/nodels rack2":      "b1\n",
		"pdu a1,a2 status":                "a1: off\na2: on\n",
		"/opt/xcat/bin/rpower b1,b2 stat": "b1: on\nb2: off\n",
	})
	got := s.Power(t.Context(), []cluster.Node{{Name: "a1"}, {Name: "a2", Mgt: "ipmi"}, {Name: "b1", Mgt: "ipmi"}, {Name: "b2", Mgt: "ipmi"}, {Name: "b3"}})
	for n, on := range map[string]bool{"a1": false, "a2": true, "b1": true, "b2": false} {
		if !fact.Is(got[n], on) {
			t.Errorf("%s: got %+v", n, got[n])
		}
	}
	// b3 has no BMC, and no command that would know.
	if got["b3"].Known() || len(f.calls) != 4 {
		t.Errorf("b3 %+v, called\n%s", got["b3"], strings.Join(f.calls, "\n"))
	}
}

// With the range of a profile unread, a node could be asked with the wrong command.
func TestNoNodeIsAskedWhenAProfileIsNotKnown(t *testing.T) {
	s, f := with(map[string]settings.Profile{"pdu": {Nodes: "rack1", Power: power("pdu", "{nodes}")}}, nil)
	got := s.Power(t.Context(), []cluster.Node{{Name: "b1", Mgt: "ipmi"}})
	if got["b1"].Known() || got["b1"].Why() == nil || len(f.calls) != 1 {
		t.Errorf("got %+v, called %v", got, f.calls)
	}
}

func TestProfile(t *testing.T) {
	s, f := with(map[string]settings.Profile{"a": {Nodes: "g1"}, "b": {Nodes: "g2"}}, map[string]string{
		"/opt/xcat/bin/nodels g1": "n1\nn2\n", "/opt/xcat/bin/nodels g2": "n3\n",
	})
	for node, want := range map[string]string{"n1": "a", "n3": "b", "n4": ""} {
		if got, err := s.Profile(t.Context(), node); got != want || err != nil {
			t.Errorf("%s: got %q, %v", node, got, err)
		}
	}
	f.lines["/opt/xcat/bin/nodels g2"] = "n2\nn3\n"
	var r *reason.Reason
	if _, err := s.Profile(t.Context(), "n1"); !errors.As(err, &r) || r.Code != reason.TwoProfiles || r.About != "n2: a, b" {
		t.Errorf("got %v", err)
	}
}

func TestQueueName(t *testing.T) {
	s, _ := with(nil, nil)
	if got := s.queueName("n1.cluster.example"); got != "n1" {
		t.Errorf("got %s", got)
	}
	s.Files.Scheduler.NodeName = "{node}-ib"
	if got := s.queueName("n1"); got != "n1-ib" {
		t.Errorf("got %s", got)
	}
}
