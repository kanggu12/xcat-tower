//go:build unix

package xcat

import (
	"context"
	"errors"
	"os"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/kanggu12/xcat-tower/internal/core/cluster"
	"github.com/kanggu12/xcat-tower/internal/machine/run"
)

// told answers each of xCAT's commands with what a test wrote for it.
type told struct {
	answers map[string]string // By the command's name.
	fails   map[string]error
	stderr  string
	takes   time.Duration
	mu      sync.Mutex
	calls   []string
}

func (f *told) Run(_ context.Context, c run.Cmd) (run.Result, error) {
	name := c.Args[0][strings.LastIndexByte(c.Args[0], '/')+1:]
	f.mu.Lock()
	f.calls = append(f.calls, strings.Join(c.Args, " "))
	f.mu.Unlock()
	time.Sleep(f.takes)
	return run.Result{Stdout: f.answers[name], Stderr: f.stderr}, f.fails[name]
}

func with(answers map[string]string) (*XCAT, *told) {
	f := &told{answers: answers, fails: map[string]error{}}
	return &XCAT{Root: "/opt/xcat", Run: f, Zone: time.UTC}, f
}

// recorded is what a real xCAT 2.20.1 wrote.
func recorded(t *testing.T, name string) string {
	t.Helper()
	b, err := os.ReadFile("testdata/" + name)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestNodes(t *testing.T) {
	x, f := with(map[string]string{"lsdef": recorded(t, "nodes.txt"), "nodels": "cn1\ncn2\ncn3\n"})
	got, err := x.Nodes(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	want := cluster.Node{Name: "cn1", Groups: []string{"compute", "all"}, Arch: "x86_64", Mgt: "ipmi", Netboot: "xnba",
		Assigned: "rocky9.9-x86_64-netboot-compute", Status: "booted", StatusAt: time.Date(2026, 12, 24, 13, 45, 16, 0, time.UTC)}
	if len(got) != 3 || !reflect.DeepEqual(got[0], want) {
		t.Errorf("got %+v", got)
	}
	if len(f.calls) != 2 {
		t.Errorf("%d calls: %v", len(f.calls), f.calls)
	}
}

func TestImages(t *testing.T) {
	x, _ := with(map[string]string{"lsdef": recorded(t, "images.txt")})
	got, err := x.Images(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	diskless := 0
	for _, i := range got {
		if i.Diskless() {
			diskless++
			if i.Profile != "compute" || i.OS != "rocky9.9" || i.RootImgDir != "/install/netboot/rocky9.9/x86_64/compute" {
				t.Errorf("got %+v", i)
			}
		}
	}
	if len(got) != 5 || diskless != 1 {
		t.Errorf("%d images, %d diskless", len(got), diskless)
	}
}

func TestAnEmptyXCATHasNoNodes(t *testing.T) {
	x, _ := with(map[string]string{"lsdef": nothing + "\n"})
	if got, err := x.Nodes(t.Context()); err != nil || len(got) != 0 {
		t.Errorf("got %v, %v", got, err)
	}
	if got, err := x.Images(t.Context()); err != nil || len(got) != 0 {
		t.Errorf("got %v, %v", got, err)
	}
}

// one is a complete answer about one node, with some of it changed.
func one(name string, set map[string]string) string {
	s := "Object name: " + name + "\n"
	for _, a := range nodeAttrs {
		s += "    " + a + "=" + set[a] + "\n"
	}
	return s
}

func TestStatusAndServiceNode(t *testing.T) {
	x, _ := with(map[string]string{"nodels": "n1\nn2\n", "lsdef": one("n1", map[string]string{
		"provmethod": "rocky9.9-x86_64-netboot-compute", "status": "booted", "statustime": "12-24-2026 13:02:11", "xcatmaster": "sn1"}) +
		one("n2", map[string]string{"servicenode": "sn2,sn3", "xcatmaster": "sn1"})})
	got, err := x.Nodes(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if n := got[0]; n.Assigned != "rocky9.9-x86_64-netboot-compute" || n.Status != "booted" ||
		!n.StatusAt.Equal(time.Date(2026, 12, 24, 13, 2, 11, 0, time.UTC)) || n.ServiceNode != "sn1" {
		t.Errorf("got %+v", n)
	}
	if got[1].ServiceNode != "sn2,sn3" {
		t.Errorf("got %+v", got[1])
	}
}

// One field that somebody filled in by hand is no reason to say nothing about all
// the nodes.
func TestAStrangeStatusTimeIsNoTime(t *testing.T) {
	x, _ := with(map[string]string{"nodels": "n1\n", "lsdef": one("n1", map[string]string{"status": "booted", "statustime": "yesterday", "tftpdir": "/tftp2"})})
	got, err := x.Nodes(t.Context())
	if err != nil || len(got) != 1 || got[0].Status != "booted" || !got[0].StatusAt.IsZero() || got[0].TFTPDir != "/tftp2" {
		t.Errorf("got %+v, %v", got, err)
	}
}

// Whatever is not understood is an error. None of it may become a node, or a
// shorter list of nodes.
func TestAnAnswerThatCannotBeReadIsAnError(t *testing.T) {
	good := one("n1", nil)
	for name, answer := range map[string]string{
		"nothing at all":            "",
		"an error among the answer": "Error: Unable to open socket connection to xcatd daemon on localhost:3001.\n" + good,
		"a warning after it":        good + "Warning: the table is locked\n",
		"cut in the middle":         good[:len(good)-30],
		"an attribute nobody asked": good + "    bmcpassword=x\n",
		"a node named twice":        good + good,
		"a node with no name":       "Object name: \n",
		"a blank before a name":     "Object name:  n1\n" + strings.TrimPrefix(good, "Object name: n1\n"),
		"an attribute with no node": "    arch=x86_64\n",
	} {
		x, _ := with(map[string]string{"lsdef": answer, "nodels": "n1\n"})
		if got, err := x.Nodes(t.Context()); err == nil {
			t.Errorf("%s: read as %+v", name, got)
		}
	}
}

func TestBothListsOfNodesHaveToAgree(t *testing.T) {
	x, _ := with(map[string]string{"lsdef": one("n1", nil), "nodels": "n1\nn2\n"})
	if _, err := x.Nodes(t.Context()); err == nil {
		t.Error("a list of nodes that was cut short was taken for the whole cluster")
	}
}

func TestACommandThatFailedIsAnError(t *testing.T) {
	broken := errors.New("lsdef did not finish in 30s")
	x, f := with(map[string]string{"nodels": "n1\nn2\n"})
	for _, none := range []string{"", " ", ",", "-a"} { // nodels would list every node, or take it for an option.
		if got, err := x.Range(t.Context(), none); err == nil || len(f.calls) > 0 {
			t.Errorf("%q: got %v", none, got)
		}
	}
	for _, failing := range []string{"lsdef", "nodels"} {
		// What it wrote before it failed is a good answer, and is still not used.
		x, f := with(map[string]string{"lsdef": one("n1", nil), "nodels": "n1\n"})
		f.fails[failing] = broken
		if _, err := x.Nodes(t.Context()); !errors.Is(err, broken) {
			t.Errorf("%s failed: got %v", failing, err)
		}
	}
}

func TestSite(t *testing.T) {
	x, f := with(map[string]string{"tabdump": "#key,value,comments,disable\n" +
		`"domain","cluster.test",,` + "\n" + `"nodestatus","n","quote "" and , here","1"` + "\n" + `"tftpdir","/tftpboot",,` + "\n"})
	got, err := x.Site(t.Context())
	if err != nil || got["domain"] != "cluster.test" || got["tftpdir"] != "/tftpboot" {
		t.Errorf("got %v, %v", got, err)
	}
	if v, ok := got["nodestatus"]; ok {
		t.Errorf("a row that is switched off counts: %q", v)
	}
	if !slices.Equal(f.calls, []string{"/opt/xcat/sbin/tabdump site"}) {
		t.Errorf("called %v", f.calls)
	}
	for _, bad := range []string{"", "#node,groups\n", "Error: no such table\n"} {
		x, _ := with(map[string]string{"tabdump": bad})
		if got, err := x.Site(t.Context()); err == nil {
			t.Errorf("%q read as %v", bad, got)
		}
	}
}

func TestVersion(t *testing.T) {
	x, _ := with(map[string]string{"lsxcatd": "Version 2.20.1 (git commit 778776c709e66a8a8e36eceeb633112bf7ec394b)\n"})
	if v, err := x.Version(t.Context()); v != "2.20.1" || err != nil {
		t.Errorf("got %q, %v", v, err)
	}
}

func TestTheEnvironmentIsXCATs(t *testing.T) {
	env := Environ("/opt/xcat", []string{"PATH=/home/me/bin", "LANG=ko_KR.UTF-8", "HOME=/root", "XCATHOST=mn2:3001", "PERL5OPT=-d"})
	for _, want := range []string{"XCATROOT=/opt/xcat", "HOME=/root", "XCATHOST=mn2:3001", "LC_ALL=C"} {
		if !slices.Contains(env, want) {
			t.Errorf("%s is missing from %v", want, env)
		}
	}
	for _, e := range env {
		if strings.HasPrefix(e, "PERL5OPT") || strings.Contains(e, "/home/me") {
			t.Errorf("%s was passed on", e)
		}
	}
}

// Whatever xCAT writes, reading it ends and makes up no node.
func FuzzStanzas(f *testing.F) {
	f.Add(one("n1", nil))
	f.Add(nothing)
	f.Add("Object name: n1\n    arch=\n    status=a=b\r\n")
	f.Fuzz(func(t *testing.T, out string) {
		got, err := stanzas(out, nodeAttrs)
		if err != nil {
			return
		}
		for _, o := range got {
			if !strings.Contains(out, "Object name: "+o.name) {
				t.Errorf("%q is not in %q", o.name, out)
			}
		}
	})
}
