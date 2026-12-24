package xcat

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/kanggu12/xcat-tower/internal/core/cluster"
)

const heardOut = `Object name: cn1
    netboot=xnba
    provmethod=rocky9.9-x86_64-netboot-compute
    status=booted
    statustime=12-24-2026 13:45:16
Object name: cn3
    netboot=xnba
    provmethod=
    status=
    statustime=
`

func TestHeard(t *testing.T) {
	ask := "lsdef -t node -l -i netboot,provmethod,status,statustime"
	d := &daemon{says: map[string]answer1{
		ask + " cn1,cn3":      {heardOut, "", 0},
		ask:                   {heardOut, "", 0},
		ask + " cn1,cn3,nope": {heardOut, "Error: [mn01]: Could not find an object named 'nope' of type 'node'.\n", 1},
		ask + " nope":         {"No object definitions have been found\n", "Error: [mn01]: Could not find an object named 'nope' of type 'node'.\n", 1},
		ask + " cn1":          {"", "Unable to open socket connection to xcatd daemon on localhost:3001.\n", 1},
	}}
	x := &XCAT{Root: "/opt/xcat", Run: d, Zone: time.UTC}
	for _, nodes := range [][]string{{"cn1", "cn3"}, {}, {"cn1", "cn3", "nope"}} {
		got, err := x.Heard(t.Context(), nodes...)
		if err != nil || len(got) != 2 || got["cn1"] != (Heard{"rocky9.9-x86_64-netboot-compute", "xnba", "booted", "12-24-2026 13:45:16"}) || got["cn3"] != (Heard{Netboot: "xnba"}) {
			t.Errorf("%q: got %+v, %v", nodes, got, err)
		}
	}
	if got, err := x.Heard(t.Context(), "nope"); err != nil || len(got) != 0 {
		t.Errorf("got %+v, %v", got, err)
	}
	// A daemon that is not there says nothing about nodes.
	if got, err := x.Heard(t.Context(), "cn1"); err == nil {
		t.Errorf("got %+v", got)
	}

	now := time.Date(2026, 12, 24, 13, 50, 0, 0, time.UTC)
	for _, c := range []struct {
		status, at string
		want       bool
	}{
		{"netbooting", "12-24-2026 13:45:16", true}, {"powering-on", "12-24-2026 13:45:16", true}, {"netbooting", "12-24-2026 13:30:16", false},
		{"booted", "12-24-2026 13:49:16", false}, {"netbooting", "yesterday", true}, {"", "", false},
	} {
		if got := x.Loading(Heard{Status: c.status, StatusAt: c.at}, now); got != c.want {
			t.Errorf("%s at %s: got %v", c.status, c.at, got)
		}
	}
}

func TestOrder(t *testing.T) {
	d := &daemon{says: map[string]answer1{"nodeboot --to net n1,n2": {"n1: ok\n", "n2: unreachable\n", 1}}}
	x := &XCAT{Root: "/opt/xcat", Run: d}
	if got := x.Order(t.Context(), []string{"n1", "n2"}, []string{"/usr/bin/nodeboot", "--to", "net", "{nodes}"}); why(got) != "n2: refused: unreachable" {
		t.Errorf("got %s", why(got))
	}
	d.late = "nodeboot"
	if got := x.Order(t.Context(), []string{"n1"}, []string{"/usr/bin/nodeboot", "{nodes}"}); why(got) != "n1: too-slow: nodeboot" {
		t.Errorf("got %s", why(got))
	}
}

// Whoever packs an image again, or makes its kernel anew, changes its stamps.
func TestStamps(t *testing.T) {
	x, dir := &XCAT{}, t.TempDir()
	i := cluster.Image{Name: "i", Provmethod: "netboot", RootImgDir: dir}
	if got, err := x.Stamps(i); err == nil {
		t.Errorf("got %v for a folder with nothing in it", got)
	}
	write(t, filepath.Join(dir, "rootimg", "opt", "xcat", "xcatinfo"), "IMAGEUUID='new'\n")
	for _, f := range []string{"kernel", "initrd-stateless.gz", "rootimg.cpio.gz"} {
		write(t, filepath.Join(dir, f), f)
	}
	before, err := x.Stamps(i)
	if err != nil || len(before) != 3 {
		t.Fatalf("got %v, %v", before, err)
	}
	later := time.Now().Add(time.Hour)
	if err := os.Chtimes(filepath.Join(dir, "rootimg.cpio.gz"), later, later); err != nil {
		t.Fatal(err)
	}
	after, err := x.Stamps(i)
	differ := 0
	for f := range before {
		if before[f] != after[f] {
			differ++
		}
	}
	if err != nil || differ != 1 {
		t.Errorf("got %v and then %v, %v", before, after, err)
	}
}
