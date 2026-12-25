//go:build linux && throwaway

package cli

import (
	"bytes"
	"encoding/json"
	"os"
	"strings"
	"syscall"
	"testing"
	"time"
)

// heard is what the hook was told: "+node cn2 no-answer", "-out cn1 left-out".
func (l *lab) heard() string {
	l.t.Helper()
	text, _ := os.ReadFile(l.dir + "/heard")
	if len(text) == 0 { // The hook may have opened it, and is about to write.
		return ""
	}
	os.Remove(l.dir + "/heard")
	var all []string
	for line := range strings.Lines(string(text)) {
		type group struct {
			What, State, Code string
			Names             []string
		}
		var c struct {
			ID        string
			New, Gone []group
		}
		if err := json.Unmarshal([]byte(line), &c); err != nil || !strings.HasPrefix(c.ID, "watch:") {
			l.t.Fatalf("%v: %s", err, line)
		}
		for sign, some := range map[string][]group{"+": c.New, "-": c.Gone} {
			for _, g := range some {
				all = append(all, strings.Join([]string{sign + g.What, strings.Join(g.Names, ","), g.State, g.Code}, " "))
			}
		}
	}
	return strings.Join(all, "; ")
}

// What is wrong is told once, also when several look, and once more when nobody has heard it.
func TestWatch(t *testing.T) {
	l := newCluster(t, "cn1", "cn2")
	l.write("settings/config.toml", `
[[hook]]
on = "watch.changed"
run = ["/bin/sh", "-c", "[ -e `+l.dir+`/deaf ] && exit 3; cat >> `+l.dir+`/heard"]

[watch]
after = "1ms"
prometheus = "`+l.dir+`/tower.prom"
`)
	quiet := func(exit int, want string) string {
		t.Helper()
		out := l.want(exit, "", "watch", "--once")
		time.Sleep(2 * time.Millisecond)
		if got := l.heard(); got != want {
			t.Errorf("the hook was told %q, want %q\n%s", got, want, out)
		}
		return out
	}
	l.has(quiet(exitDone, ""), "Nothing needs attention.")
	l.write("xcat/slurm/cn1", "DOWN\nNode unexpectedly rebooted\n")
	l.write("xcat/hung/cn2", "")
	l.has(quiet(exitSome, ""), "cn1", "unavailable in Slurm", "cn2", "no answer")
	l.write("deaf", "")
	l.has(quiet(exitSome, ""), "hook watch.changed")
	l.must(os.Remove(l.dir + "/deaf"))
	quiet(exitSome, "+node cn2 no-answer ssh; +out cn1  slurm-out")
	quiet(exitSome, "")
	text, err := os.ReadFile(l.dir + "/tower.prom")
	l.must(err)
	l.has(string(text), "xcat_tower_up 1\n", `name="cn2",state="no-answer"`)

	// Somebody watches while it is put right.
	c := l.command("watch", "--every", "1s", "--ascii")
	var out bytes.Buffer
	c.Stdout, c.Stderr = &out, &out
	l.must(c.Start())
	l.until("it has looked", func() bool {
		text, _ := os.ReadFile(l.dir + "/etc/xcat-tower/watch.json")
		return strings.Count(string(text), "told") == 2
	})
	time.Sleep(time.Second)
	l.must(os.Remove(l.dir + "/xcat/hung/cn2"))
	l.write("xcat/slurm/cn1", "IDLE\n")
	var told string
	l.until("the hook was told", func() bool { told += l.heard(); return told != "" })
	l.must(c.Process.Signal(syscall.SIGINT), c.Wait())
	if told != "-node cn2 no-answer ssh; -out cn1  slurm-out" {
		t.Errorf("the hook was told %q", told)
	}
	l.has(out.String(), "Needs attention", "# cn2  no answer: resolved", "# cn1  unavailable in Slurm: resolved")

	// Nothing is said about nodes while xCAT does not answer.
	l.write("xcat/slurm/cn1", "DOWN\nNode unexpectedly rebooted\n")
	quiet(exitSome, "")
	quiet(exitSome, "+out cn1  slurm-out")
	l.must(os.Rename(l.dir+"/xcat/bin/lsdef", l.dir+"/lsdef"), os.WriteFile(l.dir+"/xcat/bin/lsdef", []byte("#!/bin/sh\necho 'Connection refused' >&2; exit 1\n"), 0o755))
	l.has(quiet(exitUnknown, ""), "xcat", "does not answer", "cn1", "unavailable in Slurm")
	quiet(exitUnknown, "+read xcat  error")
	// The daemon is behind all of its commands, also the one that says where the records are.
	kept := l.dir + "/xcat/sbin/tabdump"
	l.must(os.Rename(kept, l.dir+"/tabdump"), os.WriteFile(kept, []byte("#!/bin/sh\necho 'Connection refused' >&2; exit 1\n"), 0o755))
	l.want(exitUnknown, "", "watch", "--once") // These are not in the usual folder, so nobody knows where.
	l.must(os.MkdirAll("/etc/xcat", 0o755), os.Rename(l.dir+"/etc/xcat-tower", "/etc/xcat/xcat-tower"))
	l.has(quiet(exitUnknown, ""), "xcat", "does not answer")
	l.want(exitDone, "", "tasks")
	l.must(os.Rename("/etc/xcat/xcat-tower", l.dir+"/etc/xcat-tower"), os.Rename(l.dir+"/tabdump", kept))
	text, _ = os.ReadFile(l.dir + "/tower.prom")
	if !strings.Contains(string(text), "xcat_tower_up 0\n") || strings.Contains(string(text), "cn1") {
		t.Errorf("got\n%s", text)
	}
	l.must(os.Rename(l.dir+"/lsdef", l.dir+"/xcat/bin/lsdef"))
	quiet(exitSome, "-read xcat  error")
	l.does(exitUsage, "", "watch", "--every", "1ms")
}
