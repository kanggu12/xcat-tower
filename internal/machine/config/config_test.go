package config

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// write puts files into a new folder and returns it.
func write(t *testing.T, files map[string]string) string {
	t.Helper()
	dir := t.TempDir()
	if err := os.Chmod(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	for name, text := range files {
		p := filepath.Join(dir, name)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

// problems is what Read says is wrong, a line for each.
func problems(t *testing.T, dir string) string {
	t.Helper()
	f, err := Read(dir)
	var bad *Invalid
	if !errors.As(err, &bad) || f != nil {
		t.Fatalf("got %+v, %v", f, err)
	}
	var b strings.Builder
	for _, p := range bad.Problems {
		fmt.Fprintf(&b, "%s:%d %s %s %s\n", strings.TrimPrefix(p.File, dir+"/"), p.Line, p.Path, p.Code, strings.ReplaceAll(p.About, dir, "DIR"))
	}
	return b.String()
}

func TestNoFileIsTheDefaults(t *testing.T) {
	for _, dir := range []string{t.TempDir(), "/no/such/folder"} {
		f, err := Read(dir)
		if err != nil || len(f.Names) != 0 || f.Rollout.Fanout != 25 || f.Remote.Timeout.String() != "15s" || !*f.Scheduler.Resume {
			t.Errorf("got %+v, %v", f, err)
		}
	}
}

const good = `
[remote]
ssh_options = "-o Port=2222"
[[hook]]
on = "task.before"
run = ["true"]
[[hook]]
on = "task.done"
run = ["true"]
timeout = "90s"
[scheduler]
drain_wait = "10m"
[build]
env = { https_proxy = "socks5h://127.0.0.1:18080" }
[profile.compute]
nodes = "compute"
steps = ["data"]
[profile.compute.power]
status = ["true", "{nodes}"]
`

const steps = `
[step.data]
check = "mountpoint -q /data"
retry = 0
`

func TestRead(t *testing.T) {
	dir := write(t, map[string]string{"config.toml": good, "conf.d/steps.toml": steps, "conf.d/old.toml~": "nonsense", "conf.d/.x.toml": "nonsense"})
	f, err := Read(dir)
	if err != nil {
		t.Fatal(err)
	}
	if f.Remote.SSHOptions != "-o Port=2222" || f.Scheduler.DrainWait.Duration != 10*time.Minute || f.Rollout.Fanout != 25 || f.State.KeepDays != 400 {
		t.Errorf("got %+v", f.Settings)
	}
	// What a hook does without must_pass depends on when it runs.
	if h := f.Hook; !*h[0].MustPass || *h[1].MustPass || h[0].Timeout.String() != "5m" || h[1].Timeout.String() != "1m30s" {
		t.Errorf("got %+v", h)
	}
	if s := f.Step["data"]; *s.Retry != 0 || s.Timeout.String() != "5m" {
		t.Errorf("got %+v", s)
	}
	for path, want := range map[string]string{
		"remote.ssh_options":           "config.toml:3",
		"hook[1].timeout":              "config.toml:10",
		"build.env.https_proxy":        "config.toml:14",
		"profile.compute.power.status": "config.toml:19",
		"step.data.check":              "conf.d/steps.toml:3",
		"rollout.fanout":               "",
	} {
		if got := strings.TrimPrefix(f.Where(path), dir+"/"); got != want {
			t.Errorf("%s is at %q, want %q", path, got, want)
		}
	}
}

func TestEverythingWrongIsNamedWithItsLine(t *testing.T) {
	dir := write(t, map[string]string{"config.toml": `[state]
dir = "tower"
keep_days = 0
[[protect]]
nodes = "store01"
block = ["power"]
[[hook]]
on = "task.don"
run = []
[[hook]]
on = "task.done"
run = ["/no/such/hook.sh"]
must_pass = true
timeout = "5"
[scheduler]
kind = "pbs"
hosts = ["-oProxyCommand=x"]
node_name = "ib"
drain_wait = "-1m"
[build]
name = "a b"
env = { p = "a,b", q = "http://me:pw@proxy" }
[rollout]
canary = 0
after_canary = "ask"
[profile.gpu]
nodes = "gpu"
steps = ["data", "nope"]
[profile.gpu.power]
on = ["no-such-command", "all"]
[profile.viz]
boot = "by-hand"
[step.data]
run = "a"
script = "data.sh"
[step."a b"]
check = "true"
`})
	want := `config.toml:2 state.dir not-absolute tower
config.toml:3 state.keep_days too-small 1
config.toml:4 protect[0].reason empty 
config.toml:6 protect[0].block one-of ["image"], ["image", "power"]
config.toml:8 hook[0].on one-of build.done, task.before, canary.done, node.failed, task.done, task.stopped, watch.changed
config.toml:9 hook[0].run empty 
config.toml:12 hook[1].run no-file /no/such/hook.sh
config.toml:13 hook[1].must_pass not-here build.done, canary.done, task.before
config.toml:14 hook[1].timeout no-time 5
config.toml:16 scheduler.kind one-of slurm, none
config.toml:17 scheduler.hosts name-chars -oProxyCommand=x
config.toml:18 scheduler.node_name no-node 
config.toml:19 scheduler.drain_wait no-time -1m
config.toml:21 build.name name-chars a b
config.toml:22 build.env.p env-chars 
config.toml:22 build.env.q env-secret 
config.toml:24 rollout.canary too-small 1
config.toml:25 rollout.after_canary one-of go, stop
config.toml:28 profile.gpu.steps no-step nope
config.toml:30 profile.gpu.power.on no-nodes 
config.toml:30 profile.gpu.power.on no-command no-such-command
config.toml:31 profile.viz.nodes empty 
config.toml:33 step.data only-one run, script, here
config.toml:33 step.data.check empty 
config.toml:35 step.data.script not-absolute data.sh
config.toml:35 step.data.script no-file data.sh
config.toml:36 step.a b name-chars a b
`
	if got := problems(t, dir); got != want {
		t.Errorf("got\n%s", got)
	}
}

func TestFilesThatCannotBeRead(t *testing.T) {
	for _, c := range []struct {
		files map[string]string
		want  string
	}{
		// All the unknown keys at once, and in every file.
		{map[string]string{"config.toml": "[rollout]\nfan_out = 3\ncanary = 1\ncanaries = 2\n", "conf.d/a.toml": "x = 1\n"},
			"config.toml:2 rollout.fan_out unknown-key \nconfig.toml:4 rollout.canaries unknown-key \nconf.d/a.toml:1 x unknown-key \n"},
		{map[string]string{"config.toml": "[rollout]\ncanary = \"one\"\n"}, "config.toml:2 "},
		{map[string]string{"config.toml": "[rollout\n"}, "config.toml:1 "},
		{map[string]string{"config.toml": "[rollout]\ncanary = 1\n", "conf.d/a.toml": "# more\n[rollout]\nfanout = 2\n"}, "conf.d/a.toml:2 "},
		{map[string]string{"config.toml": steps, "conf.d/a.toml": steps}, "conf.d/a.toml:2 "},
	} {
		if got := problems(t, write(t, c.files)); !strings.HasPrefix(got, c.want) {
			t.Errorf("%v: got\n%s", c.files, got)
		}
	}
}

// The commands in the files run as root, so nobody else may write to them.
func TestAFileThatOthersCanWriteToIsNotRead(t *testing.T) {
	dir := write(t, map[string]string{"config.toml": good, "conf.d/steps.toml": steps})
	for name, mode := range map[string]os.FileMode{"config.toml": 0o664, "conf.d/steps.toml": 0o646, "conf.d": 0o777} {
		p := filepath.Join(dir, name)
		before, err := os.Stat(p)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.Chmod(p, mode); err != nil {
			t.Fatal(err)
		}
		if got := problems(t, dir); !strings.Contains(got, ":0  exposed ") {
			t.Errorf("%s with %o: got\n%s", name, mode, got)
		}
		if err := os.Chmod(p, before.Mode()); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := Read(dir); err != nil {
		t.Errorf("put back as it was: %v", err)
	}
}

func FuzzIndex(f *testing.F) {
	f.Add(good + steps)
	f.Add("a.b.c = {d = {e = 1}}\n[[x.y]]\n[x.y.z]\n[[x.y]]\nq = 1")
	f.Fuzz(func(t *testing.T, text string) {
		// It runs on what was read already, and has to do no harm on anything else.
		index([]byte(text), func(l int) place { return place{"f", l} })
	})
}
