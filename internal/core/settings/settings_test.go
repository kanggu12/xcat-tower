package settings

import (
	"strings"
	"testing"
)

func TestTheDefaultsAreRight(t *testing.T) {
	s := Default()
	s.Fill()
	if bad := s.Check(); len(bad) > 0 {
		t.Errorf("got %+v", bad)
	}
	var b strings.Builder
	for _, i := range s.Flat() {
		b.WriteString(i.Path + "=" + i.Value + "\n")
	}
	for _, want := range []string{"scheduler.drain_wait=24h\n", "scheduler.drain_fanout=50\n", "scheduler.resume=true\n", "rollout.stop_after_failures=min(5, 10%)\n"} {
		if !strings.Contains(b.String(), want) {
			t.Errorf("%q is not in\n%s", want, b.String())
		}
	}
}

// What a node is shown is what holds for it, and nothing about other nodes.
func TestTheSettingsOfOneProfile(t *testing.T) {
	s := Default()
	s.Profile = map[string]Profile{
		"a": {Nodes: "a", Steps: []string{"mount"}, Leave: []string{"stop"}, Power: Power{On: []string{"pdu", "{nodes}"}}},
		"b": {Nodes: "b", Steps: []string{"other"}},
	}
	s.Step = map[string]Step{"mount": {Check: "x"}, "stop": {Check: "y"}, "other": {Check: "z"}}
	s.Fill()
	var paths []string
	for _, i := range s.Of("a").Flat() {
		if strings.HasPrefix(i.Path, "profile") || strings.HasPrefix(i.Path, "step") {
			paths = append(paths, i.Path+"="+i.Value)
		}
	}
	want := `profile.a.nodes=a profile.a.leave=["stop"] profile.a.steps=["mount"] profile.a.leave_must_pass=false profile.a.power.on=["pdu" "{nodes}"]` +
		` step.mount.check=x step.mount.timeout=5m step.mount.retry=2 step.mount.fanout=25 step.stop.check=y step.stop.timeout=5m step.stop.retry=2 step.stop.fanout=25`
	if got := strings.Join(paths, " "); got != want {
		t.Errorf("got\n%s", got)
	}
	if len(s.Profile) != 2 || len(s.Step) != 3 {
		t.Error("the settings themselves have changed")
	}
}

func TestDurationsReadAsTheyAreWritten(t *testing.T) {
	for in, want := range map[string]string{"90s": "1m30s", "22m": "22m", "24h": "24h", "1h30m": "1h30m", "10s": "10s", "100m": "1h40m"} {
		var d Duration
		_ = d.UnmarshalText([]byte(in))
		if d.String() != want {
			t.Errorf("%s: got %s", in, d)
		}
	}
}
