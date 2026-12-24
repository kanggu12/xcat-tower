package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/kanggu12/xcat-tower/internal/core/cluster"
	"github.com/kanggu12/xcat-tower/internal/engine/demo"
	"github.com/kanggu12/xcat-tower/internal/engine/look"
)

// call runs one command line on a cluster.
func call(t *testing.T, src look.Source, args ...string) (exit int, out, errOut string) {
	t.Helper()
	var o, e bytes.Buffer
	a := &app{out: &o, err: &e, host: "mn1", lookup: func(string) (string, bool) { return "", false },
		source: func() (look.Source, error) {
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
		src  look.Source
		args string
		exit int
	}{
		{demo.New(time.Now(), 200), "status", exitSome},
		{demo.New(time.Now(), 200), "nodes gpu01", exitDone},
		{demo.New(time.Now(), 200), "nodes nosuch", exitUnknown},
		{nil, "status", exitUnknown},
		{broken{demo.New(time.Now(), 20)}, "status", exitUnknown},
		{demo.New(time.Now(), 20), "nodes a b", exitUsage},
		{demo.New(time.Now(), 20), "nodes --nosuch", exitUsage},
		{demo.New(time.Now(), 20), "nodes --lang xx", exitUsage},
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
		if exit != c.exit || r.Exit != c.exit || r.Type != "result" || r.Format != 1 || (c.exit >= exitUsage) != (r.Error != nil) || errOut != "" {
			t.Errorf("%s: exit %d, %+v, %q", c.args, exit, r, errOut)
		}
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
