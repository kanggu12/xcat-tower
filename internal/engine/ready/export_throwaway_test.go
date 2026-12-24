//go:build linux && throwaway

package ready

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/kanggu12/xcat-tower/internal/core/settings"
)

// boot runs the script of some steps, as xCAT does it on a node.
func boot(t *testing.T, spread time.Duration, names []string, steps map[string]settings.Step) (string, error) {
	t.Helper()
	for n, s := range steps {
		if s.Timeout.Duration == 0 {
			s.Timeout.Duration = 5 * time.Second
			steps[n] = s
		}
	}
	text, err := Export("compute", names, steps, func(step string) ([]byte, error) { return []byte(steps[step].Script), nil }, spread)
	if err != nil {
		t.Fatal(err)
	}
	at := filepath.Join(t.TempDir(), "ready")
	if err := os.WriteFile(at, []byte(text), 0o755); err != nil {
		t.Fatal(err)
	}
	out, err := exec.Command(at).CombinedOutput()
	if left, _ := filepath.Glob("/run/xcat-tower.??????"); len(left) != 0 {
		t.Errorf("left behind: %v", left)
	}
	return string(out), err
}

func TestTheScriptAtBoot(t *testing.T) {
	dir := t.TempDir()
	a, b, c := filepath.Join(dir, "it's a"), filepath.Join(dir, "b"), filepath.Join(dir, "c")
	two := 2
	out, err := boot(t, 0, []string{"fs", "is", "perl", "late", "daemon"}, map[string]settings.Step{
		"fs":   {Check: `test -e "` + a + `" # there`, Run: `echo "mounts" 'it'; touch "` + a + `"`},
		"is":   {Check: `test -e "` + a + `"`, Run: "touch " + dir + "/never"}, // It was done by the one before.
		"perl": {Check: "test -e " + b, Script: "#!/usr/bin/env perl\nprint \"by perl\\n\"; open(F, '>', '" + b + "');\n"},
		// It fails once, and is tried again.
		"late":   {Check: "test -e " + c, Run: "test -e " + c + "1 && touch " + c + " || { touch " + c + "1; echo not yet; exit 3; }", Retry: &two},
		"daemon": {Check: "test -e " + dir + "/d", Run: "touch " + dir + "/d; sleep 60 &"},
	})
	want := `xcat-tower: fs: mounts it
xcat-tower: fs passes
xcat-tower: is passes
xcat-tower: perl: by perl
xcat-tower: perl passes
xcat-tower: late: not yet
xcat-tower: late passes
xcat-tower: daemon passes
`
	if err != nil || out != want {
		t.Errorf("%v: got\n%s", err, out)
	}
	if _, err := os.Stat(dir + "/never"); err == nil {
		t.Error("something was done that was not needed")
	}
}

// Where a step does not pass, those after it are not begun, and xCAT is told by the status.
func TestTheScriptFails(t *testing.T) {
	dir := t.TempDir()
	for _, c := range []struct {
		step settings.Step
		want string
	}{
		{settings.Step{Check: "echo no license; false", Run: "true"}, "no license"},
		{settings.Step{Check: "false", Run: "echo no route >&2; exit 4"}, "no route"},
		{settings.Step{Check: "false", Run: "exit 4"}, "it ended with 4"},
		{settings.Step{Check: "exit 7"}, "its check ends with 7"}, // It is only waited for.
		{settings.Step{Check: "sleep 60", Run: "touch " + dir + "/done"}, "its check does not end"},
	} {
		c.step.Timeout.Duration = 2 * time.Second
		began := time.Now()
		out, err := boot(t, 0, []string{"one", "two"}, map[string]settings.Step{"one": c.step, "two": {Check: "touch " + dir + "/two"}})
		if err == nil || !strings.HasSuffix(out, "xcat-tower: one has failed: "+c.want+"\n") || time.Since(began) > 20*time.Second {
			t.Errorf("%+v: %v after %s:\n%s", c.step, err, time.Since(began), out)
		}
	}
	for _, name := range []string{"/two", "/done"} {
		if _, err := os.Stat(dir + name); err == nil {
			t.Errorf("%s was done", name)
		}
	}
}

// Somebody works at the node already, as a rollout does.
func TestTheScriptWaitsForOthers(t *testing.T) {
	up := filepath.Join(t.TempDir(), "up")
	other := exec.Command("flock", Lock, "sleep", "3")
	if err := other.Start(); err != nil {
		t.Fatal(err)
	}
	defer other.Wait()
	time.Sleep(300 * time.Millisecond)
	began := time.Now()
	if out, err := boot(t, 0, []string{"s"}, map[string]settings.Step{"s": {Check: "test -e " + up, Run: "touch " + up, Timeout: settings.Duration{Duration: 20 * time.Second}}}); err != nil {
		t.Errorf("%v: %s", err, out)
	}
	if took := time.Since(began); took < 2*time.Second {
		t.Errorf("it did not wait: %s", took)
	}
}

// Nodes that boot together do not all begin at the same time, and one that has nothing to do
// does not wait at all.
func TestTheScriptIsSpread(t *testing.T) {
	t.Setenv("NODE", "cn7")
	up := filepath.Join(t.TempDir(), "up")
	s := map[string]settings.Step{"s": {Check: "test -e " + up, Run: "touch " + up}}
	for _, least := range []time.Duration{time.Second, 0} {
		began := time.Now()
		if out, err := boot(t, 4*time.Second, []string{"s"}, s); err != nil {
			t.Errorf("%v: %s", err, out)
		}
		if took := time.Since(began); took < least || least == 0 && took > time.Second {
			t.Errorf("it took %s", took)
		}
	}
}
