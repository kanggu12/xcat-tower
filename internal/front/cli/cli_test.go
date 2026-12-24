package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/kanggu12/xcat-tower/internal/core/cluster"
	"github.com/kanggu12/xcat-tower/internal/engine/demo"
	"github.com/kanggu12/xcat-tower/internal/engine/doctor"
	"github.com/kanggu12/xcat-tower/internal/engine/look"
	"github.com/kanggu12/xcat-tower/internal/front/tui"
	"github.com/kanggu12/xcat-tower/internal/machine/config"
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
		"▲ c030-c033  came up different  it runs rocky9.6-x86_64-netboot-compute.20261120-2",
		"▲ c041       assignment broken  its boot file starts rocky9.6-x86_64-netboot-compute.20261120-2",
		"rocky9.6-x86_64-netboot-gpu.20261222-1          4      0  4 reboot pending",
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

func TestTheWordsAreInTheReadersLanguage(t *testing.T) {
	_, out, _ := call(t, demo.New(time.Now(), 200), "status", "--lang", "ko", "--ascii")
	if !strings.Contains(out, "! c017       답 없음") || strings.Contains(out, "no answer") {
		t.Errorf("got\n%s", out)
	}
	// What programs read stays as it is.
	_, ko, _ := call(t, demo.New(time.Now(), 200), "nodes", "c017", "--json", "--lang", "ko")
	if !strings.Contains(ko, `"state":"no-answer","why":{"code":"ssh","about":"Connection timed out"}`) {
		t.Errorf("got %s", ko)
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
		{demo.New(time.Now(), 200), "show " + gpuImage, exitDone, false},
		{demo.New(time.Now(), 200), "doctor", exitSome, false},
		{queueless{demo.New(time.Now(), 200)}, "nodes gpu01", exitUnknown, true},
		{nil, "config check", exitDone, false},
		{nil, "config show", exitDone, false},
		{nil, "config show n1", exitUnknown, false},
		{demo.New(time.Now(), 20), "nodes a b", exitUsage, false},
		{demo.New(time.Now(), 20), "node", exitUsage, false},
		{demo.New(time.Now(), 20), "nosuch", exitUsage, false},
		{demo.New(time.Now(), 20), "nodes --nosuch", exitUsage, false},
		{demo.New(time.Now(), 20), "nodes --lang xx", exitUsage, false},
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

const gpuImage = "rocky9.6-x86_64-netboot-gpu.20261222-1"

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

func TestOneNodeAndOneImage(t *testing.T) {
	_, out, _ := call(t, demo.New(time.Now(), 200), "node", "c017")
	for _, want := range []string{"▲ c017  no answer\n", "Power        on\n", "DOWN+NOT_RESPONDING", "0 jobs  Not responding", "booted"} {
		if !strings.Contains(out, want) {
			t.Errorf("%q is not in\n%s", want, out)
		}
	}
	_, out, _ = call(t, demo.New(time.Now(), 200), "show", gpuImage)
	for _, want := range []string{gpuImage + "\n", "Assigned          4  gpu05-gpu08\n", "Running           no node\n", "1.5G"} {
		if !strings.Contains(out, want) {
			t.Errorf("%q is not in\n%s", want, out)
		}
	}
}

func TestDoctor(t *testing.T) {
	_, out, _ := call(t, demo.New(time.Now(), 200), "doctor")
	for _, want := range []string{"■ xCAT        2.20.1\n", "▲ Boot files  these start something else than they are assigned: c041\n", "■ Scheduler   Slurm\n", "/install has 412G free"} {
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
	} {
		if exit, out, errOut := call(t, nil, strings.Fields(args)...); exit != exitUsage || !strings.Contains(out+errOut, say) {
			t.Errorf("%s: exit %d, %q, %q", args, exit, out, errOut)
		}
	}
}
