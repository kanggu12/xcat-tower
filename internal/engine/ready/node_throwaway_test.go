//go:build linux && throwaway

package ready

import (
	"bytes"
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/kanggu12/xcat-tower/internal/core/settings"
	"github.com/kanggu12/xcat-tower/internal/machine/run"
	"github.com/kanggu12/xcat-tower/internal/machine/xcat"
)

// node answers for xdsh: this machine is the only node, n1.
type node struct{}

func (node) Run(ctx context.Context, c run.Cmd) (run.Result, error) {
	out, err := exec.CommandContext(ctx, "sh", "-c", c.Args[len(c.Args)-1]).Output()
	var b strings.Builder
	for l := range strings.Lines(string(out)) {
		b.WriteString("n1: " + l)
	}
	return run.Result{Stdout: b.String()}, err
}

func one(t *testing.T, s settings.Step) (string, time.Duration, string) {
	t.Helper()
	none := 0
	s.Retry, s.Fanout = &none, 1
	if s.Timeout.Duration == 0 {
		s.Timeout.Duration = 20 * time.Second
	}
	var log bytes.Buffer
	c := &Crew{Nodes: &xcat.XCAT{Root: "/opt/xcat", Run: node{}}, Steps: map[string]settings.Step{"s": s}, Pace: 50 * time.Millisecond, Log: &log,
		Script: func(string) ([]byte, error) { return []byte(s.Script), nil }}
	began := time.Now()
	why := ""
	if got := through(c, t.Context(), []string{"n1"}, []string{"s"}); got["n1"] != nil {
		why = got["n1"].Error()
	}
	return why, time.Since(began), log.String()
}

// The lines as a real shell has them, with what people write in their settings.
func TestOnARealShell(t *testing.T) {
	dir := t.TempDir()
	up := filepath.Join(dir, "it's up")
	check := `test -e "` + up + `" # not a comment for what comes after`
	why, _, log := one(t, settings.Step{Check: check, Run: `echo 'one "two"'; printf 'no end'; touch "` + up + `" # done`})
	if why != "" || log != "n1: s: one \"two\"\nn1: s: no end\n" {
		t.Errorf("got %q, %q", why, log)
	}
	if why, _, _ := one(t, settings.Step{Check: "false", Run: "echo no license >&2; exit 3"}); why != "not-ready: s: no license" {
		t.Errorf("got %q", why)
	}
	if left, _ := filepath.Glob("/run/xcat-tower.?*"); len(left) != 1 || left[0] != Lock {
		t.Errorf("left behind: %v", left)
	}
}

func TestAScript(t *testing.T) {
	up := filepath.Join(t.TempDir(), "up")
	why, _, log := one(t, settings.Step{Check: "test -e " + up, Script: "#!/usr/bin/env perl\nprint \"by perl, \\$x\\n\"; open(F, '>', '" + up + "');\n"})
	if why != "" || log != "n1: s: by perl, $x\n" {
		t.Errorf("got %q, %q", why, log)
	}
	if left, _ := filepath.Glob("/run/xcat-tower.?*"); len(left) != 1 {
		t.Errorf("left behind: %v", left)
	}
}

// A step starts a daemon that keeps its output open. Neither it nor the next one waits for it.
func TestADaemon(t *testing.T) {
	up := filepath.Join(t.TempDir(), "up")
	for range 2 {
		why, took, _ := one(t, settings.Step{Check: "test -e " + up, Run: "sleep 30 & touch " + up})
		if why != "" || took > 5*time.Second {
			t.Errorf("got %q after %s", why, took)
		}
		if err := os.Remove(up); err != nil {
			t.Fatal(err)
		}
	}
}

// What the node does by itself when it boots is waited for, but not without end.
func TestTheLockOfTheNode(t *testing.T) {
	up := filepath.Join(t.TempDir(), "up")
	boot := exec.Command("flock", Lock, "sleep", "2")
	if err := boot.Start(); err != nil {
		t.Fatal(err)
	}
	time.Sleep(200 * time.Millisecond)
	if why, took, _ := one(t, settings.Step{Check: "test -e " + up, Run: "touch " + up}); why != "" || took < time.Second {
		t.Errorf("got %q after %s", why, took)
	}
	_ = boot.Wait()
	boot = exec.Command("flock", Lock, "sleep", "8")
	if err := boot.Start(); err != nil {
		t.Fatal(err)
	}
	time.Sleep(200 * time.Millisecond)
	s := settings.Step{Check: "false", Run: "true"}
	s.Timeout.Duration = 2 * time.Second
	if why, _, _ := one(t, s); why != "not-ready: s: it did not end in 2s" {
		t.Errorf("got %q", why)
	}
	_ = boot.Wait()
}
