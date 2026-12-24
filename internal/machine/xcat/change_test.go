//go:build unix

package xcat

import (
	"context"
	"errors"
	"maps"
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/kanggu12/xcat-tower/internal/core/reason"
	"github.com/kanggu12/xcat-tower/internal/machine/run"
)

// answer1 is what one of xCAT's commands says and how it ends.
type answer1 struct {
	out, err string
	exit     int
}

// daemon answers for xCAT as 2.20.1 does. By the start of the command, without its path.
type daemon struct {
	says  map[string]answer1
	late  string // The command that does not end in time.
	calls []string
	kept  int
}

func (d *daemon) Run(_ context.Context, c run.Cmd) (run.Result, error) {
	line := strings.Join(c.Args, " ")
	line = line[strings.LastIndex(line[:strings.Index(line, " ")], "/")+1:]
	d.calls = append(d.calls, line)
	if c.Keep != nil {
		d.kept++
	}
	if d.late != "" && strings.HasPrefix(line, d.late) {
		return run.Result{}, &run.Failed{Name: d.late, Exit: -1, TimedOut: true, Limit: c.Timeout}
	}
	a := d.says[line]
	r := run.Result{Stdout: a.out, Stderr: a.err}
	if a.exit != 0 {
		return r, &run.Failed{Name: c.Args[0], Exit: a.exit, Stderr: a.err}
	}
	return r, nil
}

// why is the errors as text: "n1: ..., n2: ...".
func why(failed map[string]error) string {
	var all []string
	for _, n := range slices.Sorted(maps.Keys(failed)) {
		all = append(all, n+": "+failed[n].Error())
	}
	return strings.Join(all, ", ")
}

func TestAssign(t *testing.T) {
	d := &daemon{says: map[string]answer1{
		"nodeset cn1,cn2 osimage=i --noupdateinitrd": {"cn1: netboot rocky9.9-x86_64-compute\ncn2: netboot rocky9.9-x86_64-compute\n", "", 0},
		"nodeset cn1 osimage=i":                      {"cn1: netboot rocky9.9-x86_64-compute\n", "", 0},
		"nodeset cn1,cn2 osimage=bare --noupdateinitrd": {"cn1: netboot rocky9.9-x86_64-compute\n",
			"cn2: [mn01]: Error: No packed image for platform rocky9.9 found at /install/i\nError: [mn01]: Failed to generate xnba configurations for some node(s) on mn01. Check xCAT log file for more details.\n", 1},
		"nodeset cn1,cn2 osimage=none --noupdateinitrd":      {"", "Error: [mn01]: Cannot find the OS image none in the osimage table.\n", 1},
		"nodeset cn1,nope,cn2 osimage=i --noupdateinitrd":    {"", "Error: Invalid nodes and/or groups in noderange: nope\n", 1},
		"nodeset nope,none osimage=i --noupdateinitrd":       {"", "Error: Invalid nodes and/or groups in noderange: nope,none\n", 1},
		"nodeset cn1,cn2 osimage=denied --noupdateinitrd":    {"", "Error: Permission denied for request\n", 1},
		"nodeset cn1,cn2 osimage=warned --noupdateinitrd":    {"cn1: netboot x\ncn2: netboot x\n", "cn1: [mn01]: Warning: xnba might be invalid\n", 0},
		"nodeset cn1,cn2 osimage=connected --noupdateinitrd": {"", "Unable to open socket connection to xcatd daemon on localhost:3001.\nVerify that the xcatd daemon is running and that your SSL setup is correct.\nConnection failure: IO::Socket::INET: connect: Connection refused at /opt/xcat/lib/perl/xCAT/Client.pm line 282.\n", 1},
	}}
	x := &XCAT{Root: "/opt/xcat", Run: d, Keep: os.Stderr}
	for _, c := range []struct {
		nodes, image string
		fresh        bool
		want         string
		calls        int
	}{
		{"cn1,cn2", "i", false, "", 1},
		{"cn1", "i", true, "", 1},
		{"cn1,cn2", "bare", false, "cn2: refused: No packed image for platform rocky9.9 found at /install/i", 1},
		{"cn1,cn2", "none", false, "cn1: X, cn2: X", 1},
		{"cn1,nope,cn2", "i", false, "nope: refused: Invalid nodes and/or groups in noderange: nope", 2},
		{"nope,none", "i", false, "none: refused: Invalid nodes and/or groups in noderange: nope,none, nope: refused: Invalid nodes and/or groups in noderange: nope,none", 1},
		{"cn1,cn2", "denied", false, "cn1: X, cn2: X", 1},
		{"cn1,cn2", "connected", false, "cn1: X, cn2: X", 1},
		{"cn1,cn2", "warned", false, "", 1},
	} {
		d.calls, d.kept = nil, 0
		got := x.Assign(t.Context(), strings.Split(c.nodes, ","), c.image, c.fresh)
		if c.want == "cn1: X, cn2: X" { // The same for all, and it names no node.
			if len(got) != 2 || got["cn1"] == nil || got["cn1"].Error() != got["cn2"].Error() {
				t.Errorf("%s: got %s", c.image, why(got))
			}
		} else if why(got) != c.want {
			t.Errorf("%s of %s: got %s", c.image, c.nodes, why(got))
		}
		if len(d.calls) != c.calls || d.kept != c.calls {
			t.Errorf("%s: called %q, %d with the lock", c.image, d.calls, d.kept)
		}
	}
	d.late = "nodeset"
	if got := x.Assign(t.Context(), []string{"cn1"}, "i", false); why(got) != "cn1: too-slow: nodeset" {
		t.Errorf("got %s", why(got))
	}
}

// What xCAT 2.20.1 says when the files of a node are on service nodes: each of them works at
// every node, and one that cannot has the whole command fail.
func TestAssignWithServiceNodes(t *testing.T) {
	lacks := "cn1: [sn2]: Error: Did you run \"genimage\" before running \"packimage\"? kernel cannot be found at /install/i/kernel on sn2\n" +
		"cn3: [sn2]: Error: Did you run \"genimage\" before running \"packimage\"? kernel cannot be found at /install/i/kernel on sn2\n" +
		"Error: [sn2]: Failed to generate xnba configurations for some node(s) on sn2. Check xCAT log file for more details.\n"
	gone := "Error: [mn01]: Unable to dispatch hierarchical sub-command to sn2:3001.  Error: Connection failure: IO::Socket::INET: connect: timeout at /opt/xcat/lib/perl/xCAT/Client.pm line 248.\n. \n"
	said := "cn1: netboot rocky9.9-x86_64-compute\ncn3: netboot rocky9.9-x86_64-compute\ncn1: netboot rocky9.9-x86_64-compute\ncn3: netboot rocky9.9-x86_64-compute\n"
	d := &daemon{says: map[string]answer1{"nodeset cn1,cn3 osimage=i": {said, lacks, 1}, "nodeset cn1,cn3 osimage=j": {said, gone, 1}, "rpower cn1,cn3 on": {"cn1: on\n", gone, 1}}}
	x := &XCAT{Root: "/opt/xcat", Run: d, Of: func(n string) []string { return map[string][]string{"cn1": {"sn1"}, "cn3": {"sn2"}}[n] }}
	if got := x.Assign(t.Context(), []string{"cn1", "cn3"}, "i", true); why(got) != `cn3: refused: Did you run "genimage" before running "packimage"? kernel cannot be found at /install/i/kernel on sn2` {
		t.Errorf("one lacks the image: %s", why(got))
	}
	// This machine has said that it has done it, which says nothing about the one that is gone.
	if got := x.Assign(t.Context(), []string{"cn1", "cn3"}, "j", true); why(got) != "" {
		t.Errorf("one is gone: %s", why(got))
	}
	if got := x.Turn(t.Context(), []string{"cn1", "cn3"}, true); why(got) != "cn3: server-silent: sn2" {
		t.Errorf("one is gone, and it is asked for the power: %s", why(got))
	}
	x.Of = nil // Not known: then it is said of both.
	if got := x.Assign(t.Context(), []string{"cn1", "cn3"}, "i", true); len(got) != 2 {
		t.Errorf("got %s", why(got))
	}
}

func TestStart(t *testing.T) {
	d := &daemon{says: map[string]answer1{
		"rsetboot cn1,cn3,cn4,o1 net":  {"cn1: Network\no1: Network\ncn4: BIOS default\n", "cn3: [mn01]: Error: timeout\n", 1},
		"rsetboot cn2 net -u":          {"cn2: Network\n", "", 0},
		"rnetboot h1":                  {"h1: Success\n", "", 0},
		"rpower cn1,o1,cn2,k1,d1 boot": {"cn1: reset\no1: reset\nk1: on\nd1: reset\n", "cn2: [mn01]: Error: timeout\n", 1},
	}}
	x := &XCAT{Root: "/opt/xcat", Run: d}
	got := x.Start(t.Context(), []Target{{"cn1", "ipmi", false, false}, {"cn2", "ipmi", true, false}, {"cn3", "ipmi", false, false}, {"cn4", "ipmi", false, false},
		{"o1", "openbmc", true, false}, {"h1", "hmc", false, false}, {"k1", "kvm", true, false}, {"x1", "switch", false, false}, {"d1", "ipmi", true, true}})
	// cn2 may have been told, and cn3 surely was not.
	want := "cn2: too-slow: rpower, cn3: refused: timeout, cn4: refused: rsetboot says \"BIOS default\", x1: xCAT has no way to start a node with mgt=switch from the network"
	if why(got) != want {
		t.Errorf("got %s", why(got))
	}
	if len(d.calls) != 4 {
		t.Errorf("called %q", d.calls)
	}
	// None of those that were not set up is restarted.
	d = &daemon{says: map[string]answer1{"rsetboot cn1 net": {"", "cn1: [mn01]: Error: timeout\n", 1}}}
	x.Run = d
	if got := x.Start(t.Context(), []Target{{"cn1", "ipmi", false, false}}); len(got) != 1 || len(d.calls) != 1 {
		t.Errorf("got %s after %q", why(got), d.calls)
	}
	d = &daemon{late: "rsetboot"}
	x.Run = d
	var r *reason.Reason
	if got := x.Start(t.Context(), []Target{{"cn1", "ipmi", false, false}}); !errors.As(got["cn1"], &r) || r.Code != reason.Refused || len(d.calls) != 1 {
		t.Errorf("got %s after %q", why(got), d.calls)
	}
}

func TestTurn(t *testing.T) {
	d := &daemon{says: map[string]answer1{
		"rpower cn1,cn2 off": {"cn1: off\ncn2: off\n", "", 0},
		"rpower cn1,cn2 on":  {"cn1: on\n", "cn2: [mn01]: Error: timeout\n", 1},
	}}
	x := &XCAT{Root: "/opt/xcat", Run: d}
	if got := x.Turn(t.Context(), []string{"cn1", "cn2"}, false); len(got) != 0 {
		t.Errorf("got %s", why(got))
	}
	if got := x.Turn(t.Context(), []string{"cn1", "cn2"}, true); why(got) != "cn2: too-slow: rpower" {
		t.Errorf("got %s", why(got))
	}
}
