//go:build linux

package cli

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/spf13/pflag"

	"github.com/kanggu12/xcat-tower/internal/engine/demo"
	"github.com/kanggu12/xcat-tower/internal/front/tui"
)

// Every key of the screen that does something makes a command line. Each has to be one
// that this program knows, with every flag that is used.
func TestTheCommandsOfTheScreen(t *testing.T) {
	seen := map[string]bool{}
	flags := map[string]bool{}
	do := func(_ context.Context, args ...string) (int, string) {
		c, rest, err := (&app{}).root().Find(args)
		if err != nil {
			t.Errorf("%q: %v", args, err)
			return exitUsage, ""
		}
		if err := c.ParseFlags(rest); err != nil {
			t.Errorf("%q: %v", args, err)
		}
		if err := c.ValidateArgs(c.Flags().Args()); err != nil {
			t.Errorf("%q: %v", args, err)
		}
		seen[name(c)] = true
		c.Flags().Visit(func(f *pflag.Flag) { flags[f.Name] = true })
		return exitDone, "t47  deploy\n"
	}
	for _, keys := range []string{
		"i d enter", "i d down down 5 down 2 down right down n enter", "i d down right enter", "n d down left enter", "enter w enter", "enter w left down down down down down 1 enter",
		"enter w right enter", "enter f enter", "enter f right enter", "enter y", "i b n enter", "i e a down b down c enter", "i v", "i x y e s enter", "h p enter", "h a enter",
	} {
		c := demo.New(time.Now(), 200)
		tui.Snapshot(t.Context(), c, 80, 24, tui.Options{Desk: &tui.Desk{Records: c.Records(time.Now), Do: do}}, strings.Fields(keys)...)
	}
	for _, keys := range []string{"h enter t enter", "h enter u enter"} { // Once the deployment has ended.
		c := demo.New(time.Now(), 200)
		tui.Snapshot(t.Context(), c, 80, 24, tui.Options{Desk: &tui.Desk{Records: c.Records(func() time.Time { return time.Now().Add(time.Hour) }), Do: do}}, strings.Fields(keys)...)
	}
	for _, want := range []string{"deploy", "assign", "power reboot", "power on", "power off", "recover", "ready", "diagnose", "build", "commit", "diff", "prune", "pause", "abort", "retry", "rollback"} {
		if !seen[want] {
			t.Errorf("no key has made a line for %s", want)
		}
	}
	for _, want := range []string{"dry-run", "yes", "detach", "note", "fanout", "canary", "after-canary", "now", "expect", "install", "exec", "json"} {
		if !flags[want] {
			t.Errorf("no key has used --%s", want)
		}
	}
}

// A command that the screen runs says what it says in a terminal, and is never asked
// anything.
func TestACommandForTheScreen(t *testing.T) {
	a := &app{host: "here", settings: t.TempDir(), demo: true, ascii: true, lookup: func(string) (string, bool) { return "", false }}
	if exit, text := a.runs(t.Context(), "status"); exit != exitSome || !strings.Contains(text, "mn01  xCAT 2.20.1") || !strings.Contains(text, "! c017") {
		t.Errorf("exit %d\n%s", exit, text)
	}
	if exit, text := a.runs(t.Context(), "nodes", "nobody"); exit < exitUsage || !strings.HasPrefix(text, "xcat-tower: ") {
		t.Errorf("exit %d\n%s", exit, text)
	}
	// Whatever changes nodes can be looked at in the demo, and nothing is done.
	for _, line := range []string{"deploy rocky9.6-x86_64-netboot-compute.20261218-1 compute", "assign rocky9.6-x86_64-netboot-gpu.20261222-1 gpu", "power off gpu", "power on c023", "power reboot c001"} {
		args := strings.Fields(line)
		if exit, text := a.runs(t.Context(), append(args, "--dry-run")...); exit > exitSome || !strings.HasPrefix(text, args[0]) || !strings.Contains(text, "It would run") {
			t.Errorf("%s: exit %d\n%s", line, exit, text)
		}
	}
	if exit, text := a.runs(t.Context(), "power", "off", "gpu", "--expect", "20"); exit != exitRefused || !strings.Contains(text, "nothing is done in it") {
		t.Errorf("exit %d\n%s", exit, text)
	}
	// It has no steps, and nothing that came up by itself.
	for _, line := range []string{"ready gpu --dry-run", "recover --dry-run"} {
		if exit, text := a.runs(t.Context(), strings.Fields(line)...); exit > exitRefused || !strings.Contains(text, "Nothing to do.") {
			t.Errorf("%s: exit %d\n%s", line, exit, text)
		}
	}
	d := a.desk(t.Context(), demo.New(time.Now(), 20))
	if all, err := d.Records.Tasks(); err != nil || len(all) == 0 || d.Why != nil {
		t.Errorf("%v, %v, %v", all, err, d.Why)
	}
}

// Whoever looks around in the demo sees what was done there, and learns that nothing can be.
func TestTheRecordsOfTheDemo(t *testing.T) {
	for args, want := range map[string]string{"tasks": "t47", "history": "driver 580"} {
		var out, errOut strings.Builder
		if exit := execute([]string{args, "--demo"}, nil, &out, &errOut, t.TempDir()); exit != exitDone || !strings.Contains(out.String(), want) {
			t.Errorf("%s: %d, %s%s", args, exit, out.String(), errOut.String())
		}
	}
	var out, errOut strings.Builder
	if exit := execute([]string{"pause", "t47", "--demo"}, nil, &out, &errOut, t.TempDir()); exit != exitRefused || !strings.Contains(errOut.String(), "nothing is done in it") {
		t.Errorf("pause: %d, %s", exit, errOut.String())
	}
}
