package config

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/kanggu12/xcat-tower/internal/core/settings"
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
ssh_options = "-o 'ProxyCommand=ssh gw'"
drain_wait = "-1m"
[build]
name = "a b"
env = { p = "a,b", q = "http://me:pw@proxy", r = "me:pw@proxy", "s t" = "1" }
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
[watch]
after = "soon"
prometheus = "tower.prom"
[[hook]]
on = "watch.changed"
run = ["true"]
tasks = ["deploy"]
[screen]
theme = "blue"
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
config.toml:19 scheduler.ssh_options quotes 
config.toml:20 scheduler.drain_wait no-time -1m
config.toml:22 build.name name-chars a b
config.toml:23 build.env.q env-secret 
config.toml:23 build.env.r env-secret 
config.toml:23 build.env.s t name-chars s t
config.toml:25 rollout.canary too-small 1
config.toml:26 rollout.after_canary one-of go, stop
config.toml:29 profile.gpu.steps no-step nope
config.toml:31 profile.gpu.power.on no-nodes 
config.toml:31 profile.gpu.power.on no-command no-such-command
config.toml:32 profile.viz.nodes empty 
config.toml:34 step.data only-one run, script, here
config.toml:34 step.data.check empty 
config.toml:36 step.data.script not-absolute data.sh
config.toml:36 step.data.script no-file data.sh
config.toml:37 step.a b name-chars a b
config.toml:40 watch.after no-time soon
config.toml:41 watch.prometheus not-absolute tower.prom
config.toml:45 hook[2].tasks not-here build.done, task.before, canary.done, node.failed, task.done, task.stopped
config.toml:47 screen.theme one-of dark, light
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
		// One that is not read must not look as if it held.
		{map[string]string{"protect.toml": "x", ".a.toml": "x", "b.toml~": "x"}, "protect.toml:0  misplaced \n"},
		{map[string]string{"config.toml": "diagnose.rules = \"/elsewhere/rules.toml\"\n", "rules.toml": "x"}, "rules.toml:0  misplaced \n"},
		// One setting in two files: which one holds would depend on their names.
		{map[string]string{"config.toml": "[rollout]\ncanary = 1\n", "conf.d/a.toml": "# more\n[rollout]\nfanout = 2\ncanary = 3\n"},
			"conf.d/a.toml:4 rollout.canary twice DIR/config.toml:2\n"},
		{map[string]string{"config.toml": steps, "conf.d/a.toml": steps}, "conf.d/a.toml:3 step.data.check twice DIR/config.toml:3\nconf.d/a.toml:4 "},
		{map[string]string{"config.toml": "[scheduler]\nhosts = [\"a\"]\n", "conf.d/a.toml": "scheduler.hosts = [\"b\"]\n"}, "conf.d/a.toml:1 scheduler.hosts twice DIR/config.toml:2\n"},
	} {
		if got := problems(t, write(t, c.files)); !strings.HasPrefix(got, c.want) {
			t.Errorf("%v: got\n%s", c.files, got)
		}
	}
}

// Each file stands by itself: it does not matter what the one before it ended with.
func TestFilesJoin(t *testing.T) {
	dir := write(t, map[string]string{
		"config.toml":   "[[hook]]\non = \"task.done\"\nrun = [\"true\"]\n[scheduler]\nkind = \"none\"",
		"conf.d/a.toml": "\xef\xbb\xbfrollout.fanout = 3\nremote = { fanout = 4 }\n",
		"conf.d/b.toml": "[rollout]\ncanary = 2\n[[hook]]\non = \"task.stopped\"\nrun = [\"/no/such/file\"]\n",
	})
	if got, want := problems(t, dir), "conf.d/b.toml:5 hook[1].run no-file /no/such/file\n"; got != want {
		t.Fatalf("got\n%s", got)
	}
	if err := os.WriteFile(filepath.Join(dir, "conf.d", "b.toml"), []byte("[rollout]\ncanary = 2\n[[hook]]\non = \"task.stopped\"\nrun = [\"true\"]\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	f, err := Read(dir)
	if err != nil {
		t.Fatal(err)
	}
	if f.Rollout.Fanout != 3 || f.Rollout.Canary != 2 || f.Remote.Fanout != 4 || f.Scheduler.Kind != "none" || len(f.Hook) != 2 || f.Hook[1].On != "task.stopped" {
		t.Errorf("got %+v", f.Settings)
	}
	if got := strings.TrimPrefix(f.Where("hook[1].on"), dir+"/"); got != "conf.d/b.toml:4" {
		t.Errorf("the second hook is at %s", got)
	}
}

// A link that leads nowhere is a site whose settings cannot be read, and not one
// without settings.
func TestALinkThatLeadsNowhereIsAnError(t *testing.T) {
	for _, name := range []string{"config.toml", "conf.d", "conf.d/a.toml"} {
		dir := write(t, nil)
		p := filepath.Join(dir, name)
		if err := errors.Join(os.MkdirAll(filepath.Dir(p), 0o755), os.Symlink("/no/such/place", p)); err != nil {
			t.Fatal(err)
		}
		if f, err := Read(dir); err == nil {
			t.Errorf("%s: got %+v", name, f)
		}
	}
	at := filepath.Join(t.TempDir(), "etc")
	if f, err := Read(at); err != nil || len(f.Names) != 0 {
		t.Errorf("without a folder: got %+v, %v", f, err)
	}
	if err := os.Symlink("/no/such/place", at); err != nil {
		t.Fatal(err)
	}
	if f, err := Read(at); err == nil {
		t.Errorf("the folder itself: got %+v", f)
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

// Who can write to a folder on the way to a file can put another one there.
func TestEveryFolderOnTheWayCounts(t *testing.T) {
	open := func(p string, mode os.FileMode) {
		t.Helper()
		if err := os.Chmod(p, mode); err != nil {
			t.Fatal(err)
		}
	}
	dir := write(t, map[string]string{"etc/conf.d/a.toml": steps, "else/where/config.toml": good})
	etc, where := filepath.Join(dir, "etc"), filepath.Join(dir, "else", "where")
	if err := os.Symlink("../else/where/config.toml", filepath.Join(etc, "config.toml")); err != nil {
		t.Fatal(err)
	}
	if _, err := Read(etc); err != nil {
		t.Fatalf("a link to a file that is safe: %v", err)
	}
	for _, p := range []string{etc, where, filepath.Dir(where), dir} {
		open(p, 0o777)
		if got := problems(t, etc); !strings.Contains(got, " exposed ") {
			t.Errorf("%s open to all: got\n%s", p, got)
		}
		open(p, 0o777|os.ModeSticky) // Like /tmp: nobody can touch the files of others.
		if _, err := Read(etc); err != nil {
			t.Errorf("%s with the sticky bit: %v", p, err)
		}
		open(p, 0o755)
	}
}

// plain needs nothing from another file.
const plain = "[remote]\nfanout = 8\n"

// The kernel goes up from where a link leads, and not from where it stands. What is
// looked at has to be the file that it opens.
func TestALinkAndTheWayUp(t *testing.T) {
	dir := write(t, map[string]string{"etc/f": plain, "far/away/x": "", "far/f": plain})
	etc := filepath.Join(dir, "etc")
	for name, to := range map[string]string{"l": "../far/away", "config.toml": "l/../f"} {
		if err := os.Symlink(to, filepath.Join(etc, name)); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := Read(etc); err != nil {
		t.Fatalf("with both of them safe: %v", err)
	}
	if err := os.Chmod(filepath.Join(dir, "far", "f"), 0o666); err != nil {
		t.Fatal(err)
	}
	if got := problems(t, etc); !strings.Contains(got, " exposed ") {
		t.Errorf("got\n%s", got)
	}
}

// In a folder like /tmp anybody can make a link. It takes root to make one of
// somebody else.
func TestALinkOfSomebodyElseIsNotFollowed(t *testing.T) {
	if os.Geteuid() != 0 {
		t.Skip("only root can give a link away")
	}
	dir := write(t, map[string]string{"tmp/x": "", "safe/config.toml": plain})
	tmp := filepath.Join(dir, "tmp")
	link := filepath.Join(tmp, "config.toml")
	if err := os.Symlink("../safe/config.toml", link); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(tmp, 0o777|os.ModeSticky); err != nil {
		t.Fatal(err)
	}
	if _, err := Read(tmp); err != nil {
		t.Fatalf("a link of its own: %v", err)
	}
	if err := os.Lchown(link, 1234, 0); err != nil {
		t.Fatal(err)
	}
	// Most kernels refuse to open it by themselves.
	if f, err := Read(tmp); err == nil {
		t.Errorf("got %+v", f)
	}
	if _, ok := guarded(link); ok {
		t.Error("the link counts as safe")
	}
}

// Tables in one line are part of the same list as those with a head of their own.
func TestTablesInOneLineAreCounted(t *testing.T) {
	dir := write(t, map[string]string{
		"conf.d/a.toml": "\nhook = [{on = \"nothing\", run = [\"/a\"]}]\n",
		"conf.d/b.toml": "\n\n[[hook]]\non = \"build.done\"\nrun = [\"/b\"]\n",
	})
	got := problems(t, dir)
	if !strings.Contains(got, "a.toml:2 hook[0].on ") || !strings.Contains(got, "b.toml:5 hook[1].run ") {
		t.Errorf("got\n%s", got)
	}
}

// A file of somebody else is not read, whoever may write to it. It takes root to
// make one.
func TestAFileOfSomebodyElseIsNotRead(t *testing.T) {
	if os.Geteuid() != 0 {
		t.Skip("only root can give a file away")
	}
	dir := write(t, map[string]string{"config.toml": good, "conf.d/steps.toml": steps})
	for _, name := range []string{"config.toml", "conf.d", "conf.d/steps.toml"} {
		p := filepath.Join(dir, name)
		if err := os.Chown(p, 1234, 0); err != nil {
			t.Fatal(err)
		}
		if got := problems(t, dir); !strings.Contains(got, " exposed ") {
			t.Errorf("%s: got\n%s", name, got)
		}
		if err := os.Chown(p, 0, 0); err != nil {
			t.Fatal(err)
		}
	}
}

func FuzzIndex(f *testing.F) {
	f.Add(good + steps)
	f.Add("a.b.c = {d = {e = 1}}\n[[x.y]]\n[x.y.z]\n[[x.y]]\nq = 1")
	f.Fuzz(func(t *testing.T, text string) {
		// It runs on what was read already, and has to do no harm on anything else.
		index([]byte(text), func(l int) place { return place{"f", l} }, map[string]int{})
	})
}

// A task keeps a copy of the settings, and what works at it goes by that one.
func TestACopyOfTheSettingsIsTheSame(t *testing.T) {
	f, err := Read(write(t, map[string]string{"config.toml": good, "conf.d/steps.toml": steps}))
	if err != nil {
		t.Fatal(err)
	}
	text, err := json.Marshal(f.Settings)
	if err != nil {
		t.Fatal(err)
	}
	copied := &settings.Settings{}
	if err := json.Unmarshal(text, copied); err != nil || !reflect.DeepEqual(copied, f.Settings) {
		t.Errorf("%v: got %+v\nwant %+v", err, copied, f.Settings)
	}
}
