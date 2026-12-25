package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/kanggu12/xcat-tower/internal/core/cluster"
	"github.com/kanggu12/xcat-tower/internal/core/fact"
	"github.com/kanggu12/xcat-tower/internal/core/queue"
	"github.com/kanggu12/xcat-tower/internal/core/reason"
	"github.com/kanggu12/xcat-tower/internal/engine/demo"
	"github.com/kanggu12/xcat-tower/internal/engine/doctor"
	"github.com/kanggu12/xcat-tower/internal/engine/look"
	"github.com/kanggu12/xcat-tower/internal/front/tui"
	"github.com/kanggu12/xcat-tower/internal/machine/config"
	"github.com/kanggu12/xcat-tower/internal/machine/xcat"
)

// call runs one command line on a cluster.
func call(t *testing.T, src doctor.Source, args ...string) (exit int, out, errOut string) {
	t.Helper()
	var o, e bytes.Buffer
	a := &app{out: &o, err: &e, host: "mn1", lookup: func(string) (string, bool) { return "", false },
		settings: t.TempDir(),
		open: func(*config.Files) (doctor.Source, error) {
			if src == nil {
				return nil, errors.New("there is no xCAT")
			}
			return src, nil
		}}
	exit = a.run(t.Context(), args)
	return exit, o.String(), e.String()
}

func TestStatus(t *testing.T) {
	exit, out, _ := call(t, demo.New(time.Now(), 200), "status")
	for _, want := range []string{
		"mn1  xCAT 2.20.1  222 nodes",
		"▲ c017       no answer",
		"▲ c030-c033  came up different  it runs " + toys.Before,
		"▲ c041       assignment broken  its boot file starts " + toys.Before,
		toys.GPU + "          4      0  4 reboot pending",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("%q is not in\n%s", want, out)
		}
	}
	if exit != exitSome {
		t.Errorf("exit %d", exit)
	}
	if strings.Contains(out, "c023") {
		t.Error("a node that is switched off is no fault")
	}
}

// People read words and programs read codes.
func TestWordsAndCodes(t *testing.T) {
	_, out, _ := call(t, demo.New(time.Now(), 200), "status", "--ascii")
	if !strings.Contains(out, "! c017       no answer") {
		t.Errorf("got\n%s", out)
	}
	_, out, _ = call(t, demo.New(time.Now(), 200), "nodes", "c017", "--json")
	if !strings.Contains(out, `"state":"no-answer","why":{"code":"ssh","about":"Connection timed out"}`) {
		t.Errorf("got %s", out)
	}
}

func TestANoderangeNarrowsIt(t *testing.T) {
	exit, out, _ := call(t, demo.New(time.Now(), 200), "nodes", "gpu01,gpu05")
	if exit != exitDone || strings.Count(out, "\n") != 3 || !strings.Contains(out, "■ gpu01") || !strings.Contains(out, "○ gpu05") {
		t.Errorf("exit %d\n%s", exit, out)
	}
}

// Every command ends with a result line, however it ends.
func TestTheLastLineOfJSONIsTheResult(t *testing.T) {
	for _, c := range []struct {
		src  doctor.Source
		args string
		exit int
		part bool // Only a part could not be read. The lines before say which.
	}{
		{demo.New(time.Now(), 200), "status", exitSome, false},
		{demo.New(time.Now(), 200), "nodes gpu01", exitDone, false},
		{demo.New(time.Now(), 200), "nodes nosuch", exitUnknown, false},
		{nil, "status", exitUnknown, false},
		{broken{demo.New(time.Now(), 20)}, "status", exitUnknown, false},
		{demo.New(time.Now(), 200), "node c016", exitDone, false},
		{demo.New(time.Now(), 200), "node c017", exitSome, false},
		{demo.New(time.Now(), 200), "images", exitSome, false},
		{demo.New(time.Now(), 200), "show nosuch", exitUnknown, false},
		{demo.New(time.Now(), 200), "show " + toys.GPU, exitSome, false},
		{demo.New(time.Now(), 200), "doctor", exitSome, false},
		{queueless{demo.New(time.Now(), 200)}, "nodes gpu01", exitUnknown, true},
		{nil, "config check", exitDone, false},
		{nil, "config show", exitDone, false},
		{nil, "config show n1", exitUnknown, false},
		{demo.New(time.Now(), 20), "build r", exitRefused, false},
		{demo.New(time.Now(), 20), "tasks", exitRefused, false},
		{demo.New(time.Now(), 20), "prune --dry-run", exitRefused, false},
		{demo.New(time.Now(), 20), "build", exitUsage, false},
		{demo.New(time.Now(), 20), "build r --check r.1", exitUsage, false},
		{nil, "history", exitUnknown, false},
		{demo.New(time.Now(), 20), "nodes a b", exitUsage, false},
		{demo.New(time.Now(), 20), "node", exitUsage, false},
		{demo.New(time.Now(), 20), "nosuch", exitUsage, false},
		{demo.New(time.Now(), 20), "nodes --nosuch", exitUsage, false},
	} {
		// --json comes first: a mistake after it does not stop it from being read.
		exit, out, errOut := call(t, c.src, append([]string{"--json"}, strings.Fields(c.args)...)...)
		lines := strings.Split(strings.TrimSpace(out), "\n")
		var r struct {
			Type, Command string
			Format, Exit  int
			Error         *struct{ Code string }
		}
		if err := json.Unmarshal([]byte(lines[len(lines)-1]), &r); err != nil {
			t.Errorf("%s: %v in %q, %q", c.args, err, out, errOut)
			continue
		}
		if exit != c.exit || r.Exit != c.exit || r.Type != "result" || r.Format != 1 || (c.exit >= exitUsage && !c.part) != (r.Error != nil) || errOut != "" {
			t.Errorf("%s: exit %d, %+v, %q", c.args, exit, r, errOut)
		}
	}
}

// The images of the demo, by the day of this test.
var toys = demo.Named(time.Now())

// queueless is a cluster whose scheduler does not answer.
type queueless struct{ *demo.Cluster }

func (queueless) Queue(context.Context) (look.Queue, error) {
	return look.Queue{Kind: "slurm"}, errors.New("scontrol ended with 1")
}

// A node must not look free because nobody could say what runs on it.
func TestWithoutTheSchedulerTheJobsAreNotKnown(t *testing.T) {
	exit, out, _ := call(t, queueless{demo.New(time.Now(), 200)}, "nodes", "gpu01")
	if exit != exitUnknown || !strings.Contains(out, "the same     ?  20 days") {
		t.Errorf("exit %d\n%s", exit, out)
	}
	if _, out, _ = call(t, queueless{demo.New(time.Now(), 200)}, "status"); !strings.Contains(out, "The scheduler is not known: scontrol ended with 1") {
		t.Errorf("got\n%s", out)
	}
}

// behind has every node behind a service node that xCAT does not have as a node.
type behind struct{ *demo.Cluster }

func (b behind) Nodes(ctx context.Context) ([]cluster.Node, error) {
	all, err := b.Cluster.Nodes(ctx)
	all = slices.Clone(all)
	for i := range all {
		all[i].ServiceNode = "sn1,sn2"
	}
	return all, err
}

func (behind) Here(context.Context, string) bool { return false }

// Who looks at one node that does not start wants to know who starts it.
func TestTheServiceNodeOfANode(t *testing.T) {
	src := behind{demo.New(time.Now(), 20)}
	if _, out, _ := call(t, src, "node", "c001"); !strings.Contains(out, "Service node  sn1, sn2") {
		t.Errorf("got\n%s", out)
	}
	if _, out, _ := call(t, src, "node", "c001", "--json"); !strings.Contains(out, `"service_nodes":["sn1","sn2"]`) {
		t.Errorf("got\n%s", out)
	}
	if _, out, _ := call(t, src.Cluster, "node", "c001", "--json"); !strings.Contains(out, `"service_nodes":[]`) {
		t.Errorf("got\n%s", out)
	}
}

func TestOneNodeAndOneImage(t *testing.T) {
	_, out, _ := call(t, demo.New(time.Now(), 200), "node", "c017")
	for _, want := range []string{"▲ c017  no answer\n", "Power        on\n", "DOWN+NOT_RESPONDING", "0 jobs  Not responding", "booted"} {
		if !strings.Contains(out, want) {
			t.Errorf("%q is not in\n%s", want, out)
		}
	}
	_, out, _ = call(t, demo.New(time.Now(), 200), "show", toys.GPU)
	for _, want := range []string{toys.GPU + "\n", "Assigned   4  gpu05-gpu08\n", "Running    no node\n", "1.5G"} {
		if !strings.Contains(out, want) {
			t.Errorf("%q is not in\n%s", want, out)
		}
	}
}

func TestDoctor(t *testing.T) {
	_, out, _ := call(t, demo.New(time.Now(), 200), "doctor")
	for _, want := range []string{"■ xCAT        2.20.1\n", "▲ Boot files  the next boot of these does not give them what they are assigned: c041\n", "■ Scheduler   Slurm\n", "/install has 412G free"} {
		if !strings.Contains(out, want) {
			t.Errorf("%q is not in\n%s", want, out)
		}
	}
}

func TestConfig(t *testing.T) {
	dir := t.TempDir()
	if err := os.Chmod(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	write := func(text string) {
		if err := os.WriteFile(filepath.Join(dir, "config.toml"), []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write("[rollout]\nfanout = 0\nfast = true\n")
	exit, out, _ := call(t, nil, "config", "check", dir)
	if want := dir + "/config.toml:3: rollout.fast: there is no such setting\n"; exit != exitSome || out != want {
		t.Errorf("exit %d\n%s", exit, out)
	}
	write("[rollout]\nfanout = 0\n")
	if exit, out, _ = call(t, nil, "config", "check", dir); exit != exitSome || out != dir+"/config.toml:2: rollout.fanout: has to be 1 or more\n" {
		t.Errorf("exit %d\n%s", exit, out)
	}
	write("[rollout]\nfanout = 9\n")
	if exit, out, _ = call(t, nil, "config", "check", dir); exit != exitDone || !strings.HasPrefix(out, "Nothing is wrong with "+dir) {
		t.Errorf("exit %d\n%s", exit, out)
	}
}

func TestProfileExport(t *testing.T) {
	dir := t.TempDir()
	if err := os.Chmod(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	text := `[profile.compute]
nodes = "all"
steps = ["up"]
[profile.far]
nodes = "far"
steps = ["fs"]
[profile.bare]
nodes = "bare"
[step.up]
check = "true"
[step.fs]
check = "true"
here = ["true"]
`
	if err := os.WriteFile(filepath.Join(dir, "config.toml"), []byte(text), 0o644); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		args string
		exit int
		out  string
	}{
		{"compute", exitDone, "#!/bin/sh\n"}, {"compute --json", exitDone, `{"type":"script","profile":"compute","text":"#!/bin/sh`},
		{"compute --spread=0s", exitDone, "#!/bin/sh\n"}, {"compute --spread=-1s", exitUsage, "--spread takes"},
		{"far", exitRefused, "cannot do that by themselves: fs"}, {"bare", exitUsage, "[profile.bare] has no steps"}, {"none", exitUsage, "there is no [profile.none]"},
	} {
		var o strings.Builder
		a := &app{out: &o, err: &o, lookup: func(string) (string, bool) { return "", false }, settings: dir}
		if exit := a.run(t.Context(), append([]string{"profile", "export"}, strings.Fields(c.args)...)); exit != c.exit || !strings.Contains(o.String(), c.out) {
			t.Errorf("%s: exit %d\n%s", c.args, exit, o.String())
		}
	}
}

// With settings that are wrong nothing is read, let alone done.
func TestWrongSettingsStopEveryCommand(t *testing.T) {
	var o, e bytes.Buffer
	dir := t.TempDir()
	if err := errors.Join(os.Chmod(dir, 0o755), os.WriteFile(filepath.Join(dir, "config.toml"), []byte("x = 1\n"), 0o644)); err != nil {
		t.Fatal(err)
	}
	a := &app{out: &o, err: &e, lookup: func(string) (string, bool) { return "", false }, settings: dir,
		open: func(*config.Files) (doctor.Source, error) { t.Error("opened"); return nil, errors.New("no") }}
	if exit := a.run(t.Context(), []string{"status"}); exit != exitUnknown || o.Len() > 0 || !strings.Contains(e.String(), "config.toml:1: x: there is no such setting") {
		t.Errorf("exit %d, %q, %q", exit, o.String(), e.String())
	}
}

// broken is a cluster whose nodes cannot be read.
type broken struct{ *demo.Cluster }

func (broken) Nodes(context.Context) ([]cluster.Node, error) {
	return nil, errors.New("lsdef did not finish in 30s")
}

func TestAFailedReadShowsNoCluster(t *testing.T) {
	exit, out, errOut := call(t, broken{demo.New(time.Now(), 20)}, "status")
	if exit != exitUnknown || out != "" || errOut != "xcat-tower: lsdef did not finish in 30s\n" {
		t.Errorf("exit %d, %q, %q", exit, out, errOut)
	}
}

func TestAnEmptyCluster(t *testing.T) {
	exit, out, _ := call(t, empty{demo.New(time.Now(), 20)}, "status")
	if exit != exitDone || out != "mn1  xCAT 2.20.1  0 nodes\n\nNo nodes are defined.\n" {
		t.Errorf("exit %d\n%s", exit, out)
	}
}

type empty struct{ *demo.Cluster }

func (empty) Nodes(context.Context) ([]cluster.Node, error) { return nil, nil }

// The demo needs no xCAT.
func TestTheDemoRunsWithoutXCAT(t *testing.T) {
	if exit, out, _ := call(t, nil, "status", "--demo"); exit != exitSome || !strings.HasPrefix(out, "mn01  xCAT 2.20.1  222 nodes\n") {
		t.Errorf("exit %d\n%s", exit, out)
	}
}

func TestTwoThousandNodesTakeNoTime(t *testing.T) {
	src := demo.New(time.Now(), 2000)
	began := time.Now()
	if _, out, _ := call(t, src, "status"); !strings.Contains(out, "2,202 nodes") {
		t.Errorf("got\n%s", out)
	}
	// Our own part of it, on a slow machine and with the race detector.
	if took := time.Since(began); took > time.Second {
		t.Errorf("took %s", took)
	}
}

func TestTheScreenOpensOnlyOnATerminal(t *testing.T) {
	if exit, out, _ := call(t, demo.New(time.Now(), 20)); exit != exitDone || !strings.Contains(out, "Usage:") {
		t.Errorf("without one: exit %d\n%s", exit, out)
	}
	var o, e bytes.Buffer
	opened := false
	a := &app{out: &o, err: &e, host: "here", settings: t.TempDir(), lookup: func(string) (string, bool) { return "", false },
		screen: func(_ context.Context, _ doctor.Source, o tui.Options) error { opened = o.Host == "mn01"; return nil }}
	if exit := a.run(t.Context(), []string{"--demo"}); exit != exitDone || !opened || o.Len()+e.Len() > 0 {
		t.Errorf("with one: exit %d, opened %v, %q, %q", exit, opened, o.String(), e.String())
	}
}

func TestWhereTheSignsCannotBeShown(t *testing.T) {
	for _, c := range []struct {
		env   string
		plain bool
	}{
		{"LANG=ko_KR.UTF-8 TERM=xterm-256color", false},
		{"LANG=en_US.utf8 TERM=screen", false},
		{"LANG=en_US.UTF-8 TERM=linux", true},
		{"LANG=en_US.UTF-8 LC_ALL=C", true},
		{"LANG=ko_KR.eucKR", true},
		{"", true},
	} {
		env := map[string]string{}
		for _, e := range strings.Fields(c.env) {
			k, v, _ := strings.Cut(e, "=")
			env[k] = v
		}
		if got := plain(func(k string) (string, bool) { v, ok := env[k]; return v, ok }); got != c.plain {
			t.Errorf("%s: got %v", c.env, got)
		}
	}
}

// changed is a cluster with one thing about gpu01 changed. Nothing is wrong with it
// otherwise.
type changed struct {
	*demo.Cluster
	boot  func(*xcat.Boot)
	queue func(*queue.Node)
	id    error // Why the number of its image is not known.
}

func (c changed) BootFile(tftp string, n cluster.Node) xcat.Boot {
	b := c.Cluster.BootFile(tftp, n)
	if c.boot != nil {
		c.boot(&b)
	}
	return b
}

func (c changed) Packed(i cluster.Image) xcat.Packed {
	p := c.Cluster.Packed(i)
	if c.id != nil {
		p.ID = fact.Unknown[string](c.id)
	}
	return p
}

func (c changed) Queue(ctx context.Context) (look.Queue, error) {
	q, err := c.Cluster.Queue(ctx)
	if n := q.Nodes["gpu01"]; c.queue != nil {
		c.queue(&n)
		q.Nodes = maps.Clone(q.Nodes)
		q.Nodes["gpu01"] = n
	}
	return q, err
}

// What was not read is on the screen, in the JSON and in the exit status. A script
// that restarts what is free and well must not take such a node for one.
func TestWhatIsNotKnownIsSaid(t *testing.T) {
	refused := errors.New("permission denied")
	for _, c := range []struct {
		what     string
		src      changed
		exit     int
		say      string // In the text of nodes.
		json     string // In the line of the node.
		inStatus string
	}{
		{"nothing is wrong", changed{}, exitDone, "the same", `"late":false`, ""},
		{"its boot file cannot be read", changed{boot: func(b *xcat.Boot) { b.Image = fact.Unknown[string](refused) }},
			exitUnknown, "permission denied", `"boot":{"image":null,"why":{"code":"error","about":"permission denied"}}`, "permission denied"},
		{"its boot file is on a server", changed{boot: func(b *xcat.Boot) { b.Image = fact.Unknown[string](reason.New(reason.OnServiceN, "sn1")) }},
			exitUnknown, "Boot files not read: those of gpu01 are on the service node sn1", `"why":{"code":"on-service-node","about":"sn1"}`,
			"Boot files not read: those of gpu01 are on the service node sn1"},
		{"its jobs are hidden", changed{queue: func(n *queue.Node) { n.State, n.Jobs = "MIXED", fact.Unknown[int](reason.New(reason.JobsHidden, "")) }},
			exitUnknown, " ? ", `"jobs":null,"out":false},"scheduler_why":{"code":"jobs-hidden"}`, ""},
		{"its image is being packed", changed{id: reason.New(reason.Packing, "")}, exitUnknown, "older than its number", `"why":{"code":"packing"}`, "older than its number"},
	} {
		c.src.Cluster = demo.New(time.Now(), 200)
		exit, out, _ := call(t, c.src, "nodes", "gpu01")
		if exit != c.exit || !strings.Contains(out, c.say) {
			t.Errorf("%s: exit %d\n%s", c.what, exit, out)
		}
		if exit, out, _ = call(t, c.src, "nodes", "gpu01", "--json"); exit != c.exit || !strings.Contains(out, c.json) {
			t.Errorf("%s: exit %d\n%s", c.what, exit, out)
		}
		if exit, out, _ = call(t, c.src, "status", "gpu01"); exit != c.exit || !strings.Contains(out, c.inStatus) {
			t.Errorf("%s: exit %d\n%s", c.what, exit, out)
		}
	}
	// An image that no node has counts where images are what was asked for.
	src := changed{Cluster: demo.New(time.Now(), 200), id: refused}
	if exit, _, _ := call(t, src, "images"); exit != exitUnknown {
		t.Errorf("images: exit %d", exit)
	}
	if exit, _, _ := call(t, src, "show", toys.GPU); exit != exitUnknown {
		t.Errorf("show: exit %d", exit)
	}
}

// gpu08 was given its image two days ago, and nobody has restarted it.
func TestWaitingForLongIsSaid(t *testing.T) {
	exit, out, _ := call(t, demo.New(time.Now(), 200), "status", "gpu05,gpu06,gpu07,gpu08")
	if exit != exitSome || !strings.Contains(out, "waiting for 2 days") || !strings.Contains(out, "gpu08") {
		t.Errorf("exit %d\n%s", exit, out)
	}
	if exit, out, _ = call(t, demo.New(time.Now(), 200), "status", "gpu05,gpu06,gpu07"); exit != exitDone {
		t.Errorf("those that wait since yesterday: exit %d\n%s", exit, out)
	}
	if _, out, _ = call(t, demo.New(time.Now(), 200), "nodes", "gpu08", "--json"); !strings.Contains(out, `"late":true`) {
		t.Errorf("got\n%s", out)
	}
}

func TestARangeWithoutNodes(t *testing.T) {
	if _, out, _ := call(t, empty{demo.New(time.Now(), 200)}, "nodes", "gpu01"); out != "No node is in gpu01.\n" {
		t.Errorf("got %q", out)
	}
}

// full is a disk without room after the first bytes.
type full struct{ room int }

func (f *full) Write(p []byte) (int, error) {
	if f.room -= len(p); f.room < 0 {
		return 0, errors.New("no space left on device")
	}
	return len(p), nil
}

// A list that is cut off must not pass for a shorter one.
func TestAnOutputThatCannotBeWrittenIsAnError(t *testing.T) {
	for _, args := range []string{"nodes", "nodes --json", "status", "images", "doctor", "config show", "help"} {
		var e bytes.Buffer
		a := &app{out: &full{100}, err: &e, settings: t.TempDir(), lookup: func(string) (string, bool) { return "", false },
			open: func(*config.Files) (doctor.Source, error) { return demo.New(time.Now(), 200), nil }}
		if exit := a.run(t.Context(), strings.Fields(args)); exit != exitUnknown || e.String() != "xcat-tower: the output is not complete: no space left on device\n" {
			t.Errorf("%s: exit %d, %q", args, exit, e.String())
		}
	}
}

func TestMistakesOnTheCommandLine(t *testing.T) {
	for args, say := range map[string]string{
		"--json":                        `"about":"--json goes with a command"`,
		"config check /no/such/folder":  "xcat-tower: /no/such/folder: there is no such folder\n",
		"config check /etc/hosts":       "xcat-tower: /etc/hosts: there is no such folder\n",
		"--json config check /no/thing": `"about":"/no/thing: there is no such folder"`,
		"commit":                        "name the osimage to make a copy of",
		"commit a --continue b":         "name the osimage to make a copy of",
		"commit a -e true --script /x":  "two ways to say the same",
		"commit a":                      "without a terminal it takes",
		"prune":                         "without a terminal it takes --yes",
		"--json prune a":                "without a terminal it takes --yes",
		"commit a --copy /etc/hosts":    "/etc/hosts is not FROM:TO",
		"commit a --copy /etc/hosts:x":  "/etc/hosts:x is not FROM:TO",
		"commit a --copy /no/such:/x":   "/no/such: no such file",
		"commit a --script /no/such":    "/no/such: no such file",
		"config chek":                   "chek is no command of config. It has check",
		"power rebot c001":              "rebot is no command of power. It has off, on, reboot",
		"--json profile exprt x":        "exprt is no command of profile. It has export",
		"completion klingon":            "klingon is no command of completion. It has bash",
		"power":                         "power takes one of these: off, on, reboot",
		"deploy a b --fanout 0":         "--fanout takes a number from 1 on",
		"deploy a b --canary=-3":        "--canary takes a number from 0 on",
		"deploy a b --now=-1":           "--now takes how many",
	} {
		if exit, out, errOut := call(t, nil, strings.Fields(args)...); exit != exitUsage || !strings.Contains(out+errOut, say) {
			t.Errorf("%s: exit %d, %q, %q", args, exit, out, errOut)
		}
	}
}

// The last thing that a program said is shown on one line, whatever it was.
func TestTheLineThatIsWrittenAgain(t *testing.T) {
	for in, want := range map[string]string{
		"one\ntwo\nthr":                    "two",
		"one\n\n  \n":                      "one",
		"10%\r20%\r30%\n":                  "30%",
		"\x1b[31mred\x1b[0m\n":             "red",
		"a\tb\n":                           "a b",
		"half":                             "",
		"\x1b]0;a title\x07in it\x1b[2J\n": "in it",
	} {
		s := &screenLine{}
		for _, b := range []byte(in) { // It comes in pieces.
			if _, err := s.Write([]byte{b}); err != nil {
				t.Fatal(err)
			}
		}
		if s.said != want {
			t.Errorf("%q: got %q, want %q", in, s.said, want)
		}
	}
}

// A script says --yes to whatever changes something, also where nothing would be asked.
func TestEveryChangeTakesYes(t *testing.T) {
	for _, does := range []string{"build", "commit", "import", "prune", "assign", "deploy", "pause", "resume", "retry", "rollback", "abort",
		"ready", "recover", "power on", "power off", "power reboot"} {
		for _, yes := range []string{"-y", "--yes"} {
			if exit, _, errOut := call(t, nil, append(strings.Fields(does), yes, "--help")...); exit != exitDone {
				t.Errorf("%s %s: exit %d, %q", does, yes, exit, errOut)
			}
		}
	}
}
