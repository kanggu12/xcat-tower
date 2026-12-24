//go:build linux && throwaway

package cli

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/kanggu12/xcat-tower/internal/core/image"
	"github.com/kanggu12/xcat-tower/internal/core/task"
	"github.com/kanggu12/xcat-tower/internal/machine/config"
	"github.com/kanggu12/xcat-tower/internal/machine/disk"
	"github.com/kanggu12/xcat-tower/internal/machine/store"
	"github.com/kanggu12/xcat-tower/internal/machine/xcat"
	"github.com/kanggu12/xcat-tower/internal/testutil/throwaway"
)

// In these tests this program is started again as the whole xcat-tower, which starts itself
// again for each task.
func TestMain(m *testing.M) {
	if os.Getenv("XCAT_TOWER_WHOLE") != "" {
		dir := config.Dir
		if root, ok := strings.CutSuffix(os.Getenv("XCATROOT"), "/xcat"); ok { // That of the lab.
			dir = root + "/settings"
		}
		os.Exit(execute(os.Args[1:], os.Stdin, os.Stdout, os.Stderr, dir))
	}
	throwaway.Main(m)
}

// lab is a machine with an xCAT that is made of files.
type lab struct {
	t       *testing.T
	dir     string
	records *store.Store
	env     []string
}

const (
	noNames = "#node,currstate,currchain,chain,ondiscover,comments,disable\n"
	params  = "#node,kernel,initrd,kcmdline,addkcmdline,dhcpstatements,adddhcpstatements,comments,disable\n"
	disks   = "#node,server,target,lun,iname,file,userid,passwd,kernel,kcmdline,initrd,comments,disable\n"
	targets = "#bprofile,kernel,initrd,kcmdline,comments,disable\n"
)

// newLab has four images of the osimage r. r.1 and r.2 are old, and cn1 is given r.2.
func newLab(t *testing.T) *lab {
	t.Helper()
	l := &lab{t: t, dir: t.TempDir()}
	l.env = append(os.Environ(), "XCAT_TOWER_WHOLE=1", "XCATROOT="+l.dir+"/xcat", "XCATHOST=", "USER=me", "SUDO_USER=", "LOGNAME=", "LC_ALL=C")
	script, err := os.ReadFile("testdata/xcat.sh")
	if err != nil {
		t.Fatal(err)
	}
	l.write("xcat/xcat.sh", string(script))
	l.must(os.Chmod(l.dir+"/xcat/xcat.sh", 0o755))
	l.must(os.MkdirAll(l.dir+"/xcat/bin", 0o755), os.MkdirAll(l.dir+"/xcat/sbin", 0o755))
	for _, name := range []string{"lsdef", "nodels", "lsxcatd", "xdsh", "rpower", "rmdef"} {
		l.must(os.Symlink("../xcat.sh", l.dir+"/xcat/bin/"+name))
	}
	for _, name := range []string{"rmimage", "tabdump"} {
		l.must(os.Symlink("../xcat.sh", l.dir+"/xcat/sbin/"+name))
	}
	l.write("xcat/lib/perl/xCAT_plugin/rmimage.pm", xcat.StandIn)
	l.write("xcat/tables/site", "#key,value,comments,disable\n"+
		fmt.Sprintf("\"installdir\",%q,,\n\"tftpdir\",%q,,\n\"xcatconfdir\",%q,,\n\"master\",\"10.0.0.1\",,\n", l.dir+"/install", l.dir+"/tftpboot", l.dir+"/etc"))
	l.write("xcat/tables/nodetype", "#node,os,arch,profile,provmethod,supportedarchs,nodetype,comments,disable\n")
	l.write("xcat/tables/chain", noNames)
	l.write("xcat/tables/bootparams", params)
	l.write("xcat/tables/iscsi", disks)
	l.write("xcat/tables/boottarget", targets)
	l.write("xcat/nodes/cn1", "groups=all\nmgt=ipmi\nprovmethod=r.2\n")
	l.must(os.MkdirAll(l.dir+"/etc", 0o755), os.MkdirAll(l.dir+"/tftpboot", 0o755))
	if l.records, err = store.Open(l.dir+"/etc/xcat-tower", false); err != nil {
		t.Fatal(err)
	}
	for i := 1; i <= 4; i++ {
		l.image(fmt.Sprintf("r.%d", i), time.Date(2026, 12, 20+i, 0, 0, 0, 0, time.UTC))
	}
	return l
}

func (l *lab) must(errs ...error) {
	l.t.Helper()
	if err := errors.Join(errs...); err != nil {
		l.t.Fatal(err)
	}
}

func (l *lab) write(name, text string) {
	l.t.Helper()
	at := filepath.Join(l.dir, name)
	l.must(os.MkdirAll(filepath.Dir(at), 0o755), os.WriteFile(at, []byte(text), 0o644))
}

// image makes one with what is kept about it.
func (l *lab) image(name string, at time.Time) {
	l.t.Helper()
	folder := "install/netboot/os/x86_64/" + name
	l.write(folder+"/rootimg/opt/xcat/xcatinfo", "IMAGEUUID='id-"+name+"'\nIMAGENAME='"+name+"'\n")
	for _, f := range []string{"kernel", "rootimg.gz"} {
		l.write(folder+"/"+f, "x")
	}
	l.write("xcat/osimages/"+name, "osarch=x86_64\nosvers=os\nprofile="+name+"\nprovmethod=netboot\nrootimgdir="+l.dir+"/"+folder+"\n")
	id, err := disk.Know(l.dir + "/" + folder)
	l.must(err)
	l.must(l.records.SaveImage(&image.Record{Name: name, Recipe: "r", Kind: task.Build, Folder: l.dir + "/" + folder, Ident: id, ID: "id-" + name, At: at, Whole: at, Copied: at, Unpacked: 1}))
}

func (l *lab) is(name string) bool {
	_, folder := os.Lstat(l.dir + "/install/netboot/os/x86_64/" + name)
	_, defined := os.Lstat(l.dir + "/xcat/osimages/" + name)
	if (folder == nil) != (defined == nil) {
		l.t.Errorf("%s is half gone: %v, %v", name, folder, defined)
	}
	return folder == nil
}

// left are the images that are there.
func (l *lab) left() string {
	var all []string
	for _, n := range []string{"r.1", "r.2", "r.3", "r.4"} {
		if l.is(n) {
			all = append(all, n)
		}
	}
	return strings.Join(all, " ")
}

// tower runs the program, and returns its status and what it has written.
func (l *lab) tower(args ...string) (int, string) {
	l.t.Helper()
	c := l.command(args...)
	out, err := c.CombinedOutput()
	var ended *exec.ExitError
	if err != nil && !errors.As(err, &ended) {
		l.t.Fatal(err)
	}
	return c.ProcessState.ExitCode(), string(out)
}

func (l *lab) command(args ...string) *exec.Cmd {
	self, err := os.Executable()
	l.must(err)
	c := exec.Command(self, args...)
	c.Env = l.env
	return c
}

// want runs the program and makes sure of its status, that the last line of --json has the
// same, and of the images that are there after it.
func (l *lab) want(exit int, left string, args ...string) string {
	l.t.Helper()
	got, out := l.tower(args...)
	if got != exit {
		l.t.Errorf("%v: exit %d, not %d:\n%s", args, got, exit, out)
	}
	if now := l.left(); left != "" && now != left {
		l.t.Errorf("%v: there are %s, not %s:\n%s", args, now, left, out)
	}
	if slices.Contains(args, "--json") {
		lines := strings.Split(strings.TrimSpace(out), "\n")
		var r struct {
			Type string
			Exit int
		}
		if err := json.Unmarshal([]byte(lines[len(lines)-1]), &r); err != nil || r.Type != "result" || r.Exit != exit {
			l.t.Errorf("%v: the last line is %q", args, lines[len(lines)-1])
		}
	}
	return out
}

// say has a command of xCAT's do something first.
func (l *lab) say(command, text string) { l.write("xcat/say/"+command, text) }

// until waits for something that another process does.
func (l *lab) until(what string, is func() bool) {
	l.t.Helper()
	for end := time.Now().Add(20 * time.Second); !is(); time.Sleep(20 * time.Millisecond) {
		if time.Now().After(end) {
			l.t.Fatalf("it never came to it that %s", what)
		}
	}
}

// worker is the process that works at a task.
func (l *lab) worker(id string) int {
	l.t.Helper()
	all, err := filepath.Glob("/proc/[0-9]*/cmdline")
	l.must(err)
	for _, f := range all {
		// Tests run side by side, and each lab has a t1.
		env, _ := os.ReadFile(filepath.Join(filepath.Dir(f), "environ"))
		if !strings.Contains(string(env), "XCATROOT="+l.dir+"/xcat\x00") {
			continue
		}
		if text, err := os.ReadFile(f); err == nil && strings.Contains(string(text), "\x00work\x00"+id+"\x00") {
			pid, err := strconv.Atoi(filepath.Base(filepath.Dir(f)))
			l.must(err)
			return pid
		}
	}
	l.t.Fatal("no process works at " + id)
	return 0
}

func (l *lab) exists(name string) func() bool {
	return func() bool { _, err := os.Lstat(filepath.Join(l.dir, name)); return err == nil }
}

func TestPrune(t *testing.T) {
	l := newLab(t)
	l.want(exitUsage, "r.1 r.2 r.3 r.4", "prune")
	l.want(exitUsage, "r.1 r.2 r.3 r.4", "prune", "--json")
	if out := l.want(exitDone, "r.1 r.2 r.3 r.4", "prune", "--dry-run"); !strings.Contains(out, "r.1") || !strings.Contains(out, "2 stay") && !strings.Contains(out, "3 stay") {
		t.Errorf("got\n%s", out)
	}
	if l.exists("xcat/log")() {
		t.Error("a dry run has done something")
	}
	l.want(exitDone, "r.2 r.3 r.4", "prune", "--yes", "--json")
	l.want(exitDone, "r.2 r.3 r.4", "prune", "--yes", "--json") // There is nothing more to do.
	l.want(exitRefused, "r.2 r.3 r.4", "prune", "r.2", "--yes", "--json")
	l.want(exitRefused, "r.2 r.3 r.4", "prune", "none", "--yes")
	l.want(exitRefused, "r.2 r.3 r.4", "prune", "r.2", "r.3", "--dry-run", "--json")
	l.want(exitSome, "r.2 r.4", "prune", "r.2", "r.3", "--yes", "--json") // One of them has stayed.
	if text, err := os.ReadFile(l.dir + "/xcat/log"); err != nil || string(text) != "rmimage r.1\nrmdef r.1\nrmimage r.3\nrmdef r.3\n" {
		t.Errorf("xCAT was asked for %q, %v", text, err)
	}
	if out := l.want(exitDone, "", "audit"); !strings.Contains(out, "r.1") || !strings.Contains(out, "me") {
		t.Errorf("got\n%s", out)
	}
}

// Whoever sits at a terminal is asked, and only the whole word is a yes.
func TestPruneAsks(t *testing.T) {
	l := newLab(t)
	self, err := os.Executable()
	l.must(err)
	for _, c := range []struct{ said, left string }{{"y", "r.1 r.2 r.3 r.4"}, {"", "r.1 r.2 r.3 r.4"}, {"no", "r.1 r.2 r.3 r.4"}, {"yes", "r.2 r.3 r.4"}} {
		// script gives it a terminal.
		cmd := exec.Command("script", "-qec", self+" prune", "/dev/null")
		cmd.Env, cmd.Stdin = append(l.env, "TERM=xterm"), strings.NewReader(c.said+"\n")
		out, err := cmd.CombinedOutput()
		if err != nil || l.left() != c.left || c.said != "yes" && !strings.Contains(string(out), "Nothing was deleted.") {
			t.Errorf("%q: %v, there are %s:\n%s", c.said, err, l.left(), out)
		}
	}
}

func TestPruneWhenSomethingIsNotKnown(t *testing.T) {
	const all = "r.1 r.2 r.3 r.4"
	l := newLab(t)
	l.say("rpower", "echo 'cn1: Error: timeout' >&2; exit 1\n")
	l.want(exitUnknown, all, "prune", "--yes", "--json")
	l.want(exitUnknown, all, "prune", "--yes", "--without", "-x")
	l.want(exitDone, "r.2 r.3 r.4", "prune", "--yes", "--without", "cn1")

	l = newLab(t)
	l.say("tabdump", "[ \"$1\" != chain ] || exit 1\n")
	l.want(exitUnknown, all, "prune", "--yes", "--json")

	l = newLab(t)
	l.write("xcat/lib/perl/xCAT_plugin/rmimage.pm", xcat.StandIn+"# Changed.\n")
	l.want(exitRefused, all, "prune", "--yes", "--json")

	l = newLab(t)
	l.env = append(l.env, "XCATHOST=192.0.2.1:3001")
	l.want(exitRefused, all, "prune", "--yes", "--json")

	// Its daemon has gone since, and says no before it has begun.
	l = newLab(t)
	l.say("rmimage", "echo 'Unable to open socket connection to xcatd daemon on localhost:3001.'; echo 'Connection failure: connect' >&2; exit 111\n")
	l.want(exitSome, all, "prune", "--yes", "--json")
	if d, err := l.records.Deletion("r.1"); d != nil || err != nil {
		t.Errorf("got %+v, %v", d, err)
	}
}

// While one deletes, nobody else does, and nobody builds on what goes.
func TestTwoAtTheSameTime(t *testing.T) {
	l := newLab(t)
	l.say("rmimage", "touch $at/began; while [ ! -e $at/go ]; do sleep 0.05; done\n")
	l.want(exitDone, "", "prune", "--yes", "--detach", "--json")
	l.until("rmimage runs", l.exists("xcat/began"))
	l.want(exitHeld, "", "prune", "--yes", "--json")
	l.want(exitRefused, "", "commit", "r.1", "--install", "x", "--json")
	l.want(exitRefused, "", "build", "--check", "r.1", "--json")
	l.write("xcat/go", "")
	l.until("it is gone", func() bool { at, err := l.records.Pruning(); return err == nil && !at })
	if l.left() != "r.2 r.3 r.4" {
		t.Errorf("there are %s", l.left())
	}
}

// What is being deleted goes to its end, and nothing after it begins.
func TestAbortWhileItDeletes(t *testing.T) {
	l := newLab(t)
	l.say("rmimage", "touch $at/began; while [ ! -e $at/go ]; do sleep 0.05; done\n")
	l.want(exitDone, "", "prune", "r.1", "r.3", "--yes", "--detach")
	l.until("rmimage runs", l.exists("xcat/began"))
	c := l.command("abort", "t1", "--json")
	l.must(c.Start())
	time.Sleep(500 * time.Millisecond)
	l.write("xcat/go", "")
	if err := c.Wait(); err != nil || l.left() != "r.2 r.3 r.4" {
		t.Errorf("got %v, there are %s", err, l.left())
	}
}

// The same, and it leaves half an image. That is worth more than that somebody has ended it.
func TestAbortWhileItFails(t *testing.T) {
	l := newLab(t)
	l.say("rmimage", "touch $at/began; while [ ! -e $at/go ]; do sleep 0.05; done; rm $(sed -n 's/^rootimgdir=//p' $at/osimages/$1)/kernel; exit 1\n")
	l.want(exitDone, "", "prune", "r.1", "r.3", "--yes", "--detach")
	l.until("rmimage runs", l.exists("xcat/began"))
	c := l.command("abort", "t1", "--json")
	l.must(c.Start())
	time.Sleep(500 * time.Millisecond)
	l.write("xcat/go", "")
	_ = c.Wait()
	if c.ProcessState.ExitCode() != exitSome || l.left() != "r.1 r.2 r.3 r.4" {
		t.Errorf("exit %d, there are %s", c.ProcessState.ExitCode(), l.left())
	}
	if d, err := l.records.Deletion("r.1"); err != nil || !d.Half() {
		t.Errorf("got %+v, %v", d, err)
	}
	l.want(exitRefused, "", "build", "--check", "r.1", "--json")
	l.say("rmimage", ":\n")
	l.write("install/netboot/os/x86_64/r.1/kernel.x", "") // The rest is still what it was.
	l.must(os.Remove(l.dir + "/install/netboot/os/x86_64/r.1/kernel.x"))
	if out := l.want(exitDone, "", "prune", "--dry-run", "--json"); !strings.Contains(out, `"image":"r.1","folder":"`+l.dir+`/install/netboot/os/x86_64/r.1","goes":true,"why":null,"half_gone":true`) {
		t.Errorf("got %s", out)
	}
}

// The process is killed, and xCAT goes on by itself. Nobody has deleted the definition then.
func TestTheProcessIsKilled(t *testing.T) {
	l := newLab(t)
	l.say("rmimage", `dir=$(sed -n 's/^rootimgdir=//p' "$at/osimages/$1")
setsid sh -c 'while [ ! -e "$0/go" ]; do sleep 0.05; done; rm -r "$1/rootimg" "$1/kernel" "$1/rootimg.gz"' "$at" "${dir:?}" </dev/null >/dev/null 2>&1 &
touch "$at/began"
wait
exit
`)
	l.want(exitDone, "", "prune", "r.1", "--yes", "--detach")
	l.until("rmimage runs", l.exists("xcat/began"))
	l.must(syscall.Kill(l.worker("t1"), syscall.SIGKILL))
	l.until("it is gone", func() bool { at, err := l.records.Pruning(); return err == nil && !at })
	l.want(exitSome, "", "abort", "t1", "--json")
	l.write("xcat/go", "")
	l.until("rmimage has ended", func() bool { return !l.exists("install/netboot/os/x86_64/r.1/kernel")() })
	l.want(exitRefused, "", "commit", "r.1", "--install", "x", "--json")
	l.want(exitDone, "r.2 r.3 r.4", "prune", "--yes", "--json")
}
