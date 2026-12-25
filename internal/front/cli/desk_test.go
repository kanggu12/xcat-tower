//go:build linux

package cli

import (
	"context"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/spf13/cobra"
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
		"i down d enter", "i down d down down 5 down 2 down right down n enter", "i down d down right enter", "n d down left enter", "enter w enter", "enter w left down down down down down 1 enter",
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
	for _, line := range []string{"deploy " + toys.Last + " compute", "assign " + toys.GPU + " gpu", "deploy " + toys.GPU + " gpu --canary-nodes gpu01,gpu03", "rollback t44", "rollback t44 c001-c004", "rollback t47", "power off gpu", "power on c023", "power reboot c001"} {
		args := strings.Fields(line)
		if exit, text := a.runs(t.Context(), append(args, "--dry-run")...); exit > exitSome || !strings.HasPrefix(text, args[0]) || !strings.Contains(text, "Commands, run in batches") {
			t.Errorf("%s: exit %d\n%s", line, exit, text)
		}
	}
	if exit, text := a.runs(t.Context(), "power", "off", "gpu", "--expect", "20"); exit != exitRefused || !strings.Contains(text, "this is a demo") {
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
	if exit := execute([]string{"pause", "t47", "--demo"}, nil, &out, &errOut, t.TempDir()); exit != exitRefused || !strings.Contains(errOut.String(), "this is a demo") {
		t.Errorf("pause: %d, %s", exit, errOut.String())
	}
}

// asked is a cluster that only writes down for what somebody asked it.
type asked []string

func (a *asked) Range(_ context.Context, noderange string) ([]string, error) {
	*a = append(*a, noderange)
	return []string{noderange}, nil
}

// A noderange has commas, and what comes after one can take nodes out of it.
func TestTheNodesThatGoFirst(t *testing.T) {
	o := &rolling{}
	c := &cobra.Command{Use: "x"}
	o.first(c)
	if err := c.ParseFlags([]string{"--canary-nodes", "compute,-c001", "--canary-nodes=gpu01"}); err != nil {
		t.Fatal(err)
	}
	var a asked
	if err := o.named(t.Context(), &a); err != nil || !slices.Equal(a, []string{"compute,-c001", "gpu01"}) || !slices.Equal(o.want.First, a) {
		t.Errorf("got %q, %q, %v", a, o.want.First, err)
	}
}

// What is only shown is told to be refused where it would be, and a name that nobody has built
// anything from can be a typing error.
func TestWhatTheDemoAnswers(t *testing.T) {
	names := demo.Named(time.Now())
	of := names.Last[:strings.LastIndexByte(names.Last, '.')]
	for _, c := range []struct {
		args string
		exit int
		want string
	}{
		{"power off gpu --expect 20 --dry-run", exitDone, "Nodes      20  gpu01-gpu20"},
		{"power off gpu --expect 7 --dry-run", exitRefused, "20"},
		{"power off c023 --expect 1 --dry-run", exitDone, "Nothing to do."},
		{"history " + of, exitDone, "kernel update"},
		{"history " + names.Last, exitDone, "kernel update"},
		{"history " + of + "x", exitSome, "No images have been built from " + of + "x."},
		{"rollback t44 c001 --dry-run", exitDone, "rollback  " + names.Before},
		{"rollback t46 --dry-run", exitRefused, "xcat-tower: "}, // A build.
		{"retry t44 --dry-run", exitDone, "Nodes     1  c023"},
		{"retry t45 --dry-run", exitDone, "Nothing to do."},
		{"retry t46 --dry-run", exitRefused, "t46 is not a task for nodes"},
		// Those that do not answer can run anything, also here.
		{"prune --dry-run", exitUnknown, "what these nodes run: c017,"},
		{"prune --without c017,c190,c191 --dry-run", exitDone, "To delete"},
		{"recover sn1 --dry-run", exitRefused, "Slurm does not have it\n"},
		{"deploy " + names.GPU + " gpu01 --note driver --dry-run", exitDone, `Reason="xcat-tower tN: driver"`},
		{"retry t47 --dry-run", exitRefused, "t47 has not ended"},
		{"rollback t99 --dry-run", exitUnknown, "there is no task t99"},
	} {
		var out, errOut strings.Builder
		if exit := execute(append(strings.Fields(c.args), "--demo"), nil, &out, &errOut, t.TempDir()); exit != c.exit || !strings.Contains(out.String()+errOut.String(), c.want) {
			t.Errorf("%s: %d\n%s%s", c.args, exit, out.String(), errOut.String())
		}
	}
}

// A script whose variable is empty has not asked for every node.
func TestAnEmptyArgumentIsNotEverything(t *testing.T) {
	names := demo.Named(time.Now())
	for _, args := range [][]string{{"power", "reboot", ""}, {"power", "off", " "}, {"deploy", names.GPU, ""}, {"deploy", names.GPU, ","}, {"assign", names.GPU, ""}, {"ready", ""}, {"recover", ""},
		{"rollback", "t44", ""}, {"retry", "t44", ""}, {"deploy", names.GPU, "gpu", "--canary-nodes", ""}, {"status", ""}} {
		var out, errOut strings.Builder
		if exit := execute(append(args, "--demo", "--dry-run"), nil, &out, &errOut, t.TempDir()); exit != exitUsage {
			t.Errorf("%q: %d\n%s%s", args, exit, out.String(), errOut.String())
		}
		out.Reset()
		errOut.Reset()
		if args[0] == "status" { // It has no plan.
			continue
		}
		if execute(append(args, "--demo", "--dry-run"), nil, &out, &errOut, t.TempDir()); !strings.Contains(errOut.String(), "an argument is empty") {
			t.Errorf("%q says %q", args, errOut.String())
		}
	}
	// The shell completes an empty word.
	var out, errOut strings.Builder
	if exit := execute([]string{"__complete", "node", ""}, nil, &out, &errOut, t.TempDir()); exit != exitDone {
		t.Errorf("completion: %d, %s", exit, errOut.String())
	}
}

// There is one result, also where the number is wrong.
func TestOneResult(t *testing.T) {
	var out, errOut strings.Builder
	exit := execute(strings.Fields("power off c001-c003 --expect 7 --dry-run --json --demo"), nil, &out, &errOut, t.TempDir())
	if n := strings.Count(out.String(), `"type":"result"`); exit != exitRefused || n != 1 || !strings.Contains(out.String(), `"exit":3,"error":{"code":"count","about":"3"}`) {
		t.Errorf("exit %d, %d results\n%s", exit, n, out.String())
	}
}

// The help of a command begins with what it does.
func TestTheHelpBeginsWithWhatItDoes(t *testing.T) {
	var out, errOut strings.Builder
	execute([]string{"power", "off", "--help"}, nil, &out, &errOut, t.TempDir())
	if !strings.HasPrefix(out.String(), "Power nodes off once their jobs have finished.\n\n") {
		t.Errorf("%s", out.String())
	}
}
