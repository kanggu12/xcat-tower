package xcat

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/kanggu12/xcat-tower/internal/core/fact"
	"github.com/kanggu12/xcat-tower/internal/core/reason"
	"github.com/kanggu12/xcat-tower/internal/core/state"
	"github.com/kanggu12/xcat-tower/internal/machine/run"
)

// probe is the shell line that has a node say what it runs. Each part has a mark
// before it, and only an answer with the last mark is whole.
const probe = "echo xt-image; cat /opt/xcat/xcatinfo; echo; echo xt-boot; cat /proc/sys/kernel/random/boot_id;" +
	" echo xt-up; cat /proc/uptime; echo xt-args; cat /proc/cmdline; echo xt-root; grep ' / ' /proc/mounts;" +
	" echo xt-efi; ls -d /sys/firmware/efi 2>/dev/null; echo xt-slurmd; cat /proc/[0-9]*/comm 2>/dev/null | grep -x slurmd; echo xt-end"

const (
	// batch is how many nodes one xdsh is given: a call that goes wrong leaves only
	// its own nodes without an answer.
	batch = 256
	// calls is how many of xCAT's commands run side by side.
	calls = 4
)

// sshOptions make a node that hangs give up its place after a few seconds. xdsh's
// own time limit does not say which node it was or why.
const sshOptions = "-o ConnectTimeout=5 -o ServerAliveInterval=3 -o ServerAliveCountMax=2 -o BatchMode=yes"

// Running asks nodes what they run. heard, when it is not nil, is given the
// answers of each part as they come in.
func (x *XCAT) Running(ctx context.Context, names []string, heard func(map[string]fact.Of[state.Running])) map[string]fact.Of[state.Running] {
	all := make(map[string]fact.Of[state.Running], len(names))
	var mu sync.Mutex
	var wg sync.WaitGroup
	slots := make(chan struct{}, calls)
	for part := range slices.Chunk(names, batch) {
		wg.Add(1)
		go func() {
			defer wg.Done()
			slots <- struct{}{}
			defer func() { <-slots }()
			got := x.ask(ctx, part)
			mu.Lock()
			defer mu.Unlock()
			for n, r := range got {
				all[n] = r
			}
			if heard != nil {
				heard(got)
			}
		}()
	}
	wg.Wait()
	return all
}

// dsh runs a line of shell on nodes. It returns what each has said, and why one has said
// nothing. each is how long one node may take.
func (x *XCAT) dsh(ctx context.Context, names []string, line string, each time.Duration) (said map[string][]string, silent func(node string) error) {
	atOnce := cmp.Or(x.Fanout, 64)
	// Every round of nodes may take as long as the slowest one in it.
	limit := time.Duration(len(names)/atOnce+1)*each + answer
	r, err := x.Run.Run(ctx, run.Cmd{
		Args: []string{x.path("xdsh"), strings.Join(names, ","), "-f", strconv.Itoa(atOnce), "-o", strings.TrimSpace(x.SSHOptions + " " + sshOptions), line},
		Env:  x.Env, Timeout: limit,
	})
	said = byNode(r.Stdout, names)
	why := byNode(complaints(r.Stderr), names)
	broken := failure(r.Stderr, err, len(said)+len(why) == 0)
	if gone := lost(r.Stderr); gone != nil {
		broken = gone // Of the others each has said something, or ssh has about it.
	}
	return said, func(node string) error {
		if broken != nil && len(why[node]) == 0 {
			return broken
		}
		return complaint(why[node])
	}
}

// undispatched finds the service nodes that a command could not be handed on to. xCAT does
// not say which nodes that was for.
var undispatched = regexp.MustCompile(`Unable to dispatch hierarchical sub-command to ([^\s:]+)`)

// lost returns why nodes have said nothing whose service nodes do not answer, or nil when
// all of those do.
func lost(stderr string) error {
	var gone []string
	for _, m := range undispatched.FindAllStringSubmatch(stderr, -1) {
		if !slices.Contains(gone, m[1]) {
			gone = append(gone, m[1])
		}
	}
	if len(gone) == 0 {
		return nil
	}
	return reason.New(reason.ServerSilent, strings.Join(gone, ", "))
}

func (x *XCAT) ask(ctx context.Context, names []string) map[string]fact.Of[state.Running] {
	// The time before the question: counted from after it, a node that answered at
	// once would have started later than it did, by as long as the slowest one took.
	at := time.Now()
	said, silent := x.dsh(ctx, names, probe, cmp.Or(x.Wait, 15*time.Second)) // As long as ssh waits for one that hangs.
	got := make(map[string]fact.Of[state.Running], len(names))
	for _, n := range names {
		live, readErr := running(said[n], at)
		switch {
		case readErr == nil:
			got[n] = fact.Some(live)
		case len(said[n]) > 0:
			got[n] = fact.Unknown[state.Running](readErr)
		default:
			got[n] = fact.Unknown[state.Running](silent(n))
		}
	}
	return got
}

// Hung is why a node has said nothing when xdsh had to be stopped: it has asked the nodes, and
// waited for some that take the connection and then do nothing.
type Hung struct{ Why error }

func (h *Hung) Error() string { return h.Why.Error() }

func (h *Hung) Unwrap() error { return h.Why }

// failure is what went wrong with xdsh itself, or nil when it asked every node.
// Its status is the number of nodes that failed, so one that is not 0 says nothing
// yet. Nodes that were never asked must not look as if they had not answered.
func failure(stderr string, err error, silent bool) error {
	if err == nil && silent { // It says all is well, and has asked nobody.
		return reason.New(reason.AskFailed, "xdsh: no answer")
	}
	if err == nil {
		return nil
	}
	var failed *run.Failed
	if errors.As(err, &failed) && failed.TimedOut {
		return &Hung{reason.New(reason.AskFailed, err.Error())}
	}
	if failed == nil || failed.Exit < 0 {
		return reason.New(reason.AskFailed, err.Error())
	}
	// What is wrong with xCAT itself names no node: "Error: Permission denied for
	// request", or "Connection failure: ..." from a daemon that is gone.
	for line := range strings.Lines(complaints(stderr)) {
		if strings.HasPrefix(line, "Error: ") || strings.HasPrefix(line, "Connection failure: ") {
			return reason.New(reason.AskFailed, strings.TrimSpace(line))
		}
	}
	if silent { // Not one word about any node.
		return reason.New(reason.AskFailed, err.Error())
	}
	return nil
}

// Power asks the BMCs of nodes whether they are on, with a command that answers
// "node: on" as rpower does. {nodes} in it is where the names go. nil is rpower.
func (x *XCAT) Power(ctx context.Context, names, command []string) map[string]fact.Of[bool] {
	all := make(map[string]fact.Of[bool], len(names))
	if len(names) == 0 {
		return all
	}
	if len(command) == 0 {
		command = []string{x.path("rpower"), "{nodes}", "stat"}
	}
	args := make([]string, len(command))
	for i, a := range command {
		args[i] = strings.ReplaceAll(a, "{nodes}", strings.Join(names, ","))
	}
	r, err := x.Run.Run(ctx, run.Cmd{Args: args, Env: x.Env, Timeout: 2 * answer})
	said, why := byNode(r.Stdout, names), byNode(complaints(r.Stderr), names)
	if gone := lost(r.Stderr); gone != nil {
		err = gone
	}
	for _, n := range names {
		switch {
		case slices.Equal(said[n], []string{"on"}):
			all[n] = fact.Some(true)
		case slices.Equal(said[n], []string{"off"}):
			all[n] = fact.Some(false)
		case len(why[n]) > 0:
			all[n] = fact.Unknown[bool](reason.New(reason.Refused, plain(why[n][0])))
		case err != nil:
			all[n] = fact.Unknown[bool](err)
		default: // Some hardware has more words than these two.
			all[n] = fact.Unknown[bool](reason.New(reason.PowerWord, strings.Join(said[n], " ")))
		}
	}
	return all
}

// byNode sorts lines of the form "node: text" by node. Other lines, and those
// that name a node nobody asked, are dropped.
func byNode(out string, names []string) map[string][]string {
	asked := make(map[string]bool, len(names))
	for _, n := range names {
		asked[n] = true
	}
	lines := map[string][]string{}
	for line := range strings.Lines(out) {
		if n, text, ok := strings.Cut(strings.TrimRight(line, "\r\n"), ": "); ok && asked[n] {
			lines[n] = append(lines[n], text)
		}
	}
	return lines
}

// complaints takes away the "[mn]: " that xdsh puts before some lines of its
// error output, so that all of them start with the node.
func complaints(stderr string) string {
	var b strings.Builder
	for line := range strings.Lines(stderr) {
		if strings.HasPrefix(line, "[") {
			if _, rest, ok := strings.Cut(line, "]: "); ok {
				line = rest
			}
		}
		b.WriteString(line)
	}
	return b.String()
}

// complaint picks what to say about a node that gave no answer. ssh's own words are
// best; its warnings about names and languages come with every node.
func complaint(lines []string) error {
	for _, l := range slices.Backward(lines) {
		low := strings.ToLower(l)
		switch {
		case strings.Contains(l, "REMOTE HOST IDENTIFICATION HAS CHANGED"), strings.Contains(l, "Host key verification failed"):
			return reason.New(reason.HostKey, "")
		case strings.HasPrefix(l, "ssh: "):
			// "ssh: connect to host n1 port 22: Connection timed out"
			return reason.New(reason.SSH, l[strings.LastIndex(l, ": ")+2:])
		case strings.Contains(low, "warning"), strings.TrimSpace(l) == "":
			continue
		}
		return reason.New(reason.Refused, strings.TrimSpace(l))
	}
	return reason.New(reason.Silent, "")
}

// running reads one node's answer to probe, which came at the time at.
func running(lines []string, at time.Time) (state.Running, error) {
	parts, mark := map[string][]string{}, ""
	for _, l := range lines {
		if m, ok := strings.CutPrefix(l, "xt-"); ok {
			mark = m
			parts[mark] = []string{}
			continue
		}
		if mark != "" && strings.TrimSpace(l) != "" {
			parts[mark] = append(parts[mark], l)
		}
	}
	if parts["end"] == nil {
		return state.Running{}, reason.New(reason.CutShort, "")
	}
	one := func(mark string) string {
		if len(parts[mark]) == 0 {
			return ""
		}
		return parts[mark][0]
	}
	r := state.Running{BootID: one("boot"), Args: one("args")}
	r.Root = state.RootOf(r.Args)
	up, _, _ := strings.Cut(one("up"), " ")
	seconds, err := strconv.ParseFloat(up, 64)
	if err != nil || r.BootID == "" {
		return state.Running{}, reason.New(reason.Unreadable, fmt.Sprintf("up %q, boot %q", one("up"), r.BootID))
	}
	// Counted back from here, so that a wrong clock on the node does not matter.
	r.Since = at.Add(-time.Duration(seconds * float64(time.Second)))
	r.Slurmd, r.UEFI = len(parts["slurmd"]) > 0, len(parts["efi"]) > 0
	info := variables(parts["image"])
	r.Image, r.ID = info["IMAGENAME"], info["IMAGEUUID"]
	// The last line is the root that is on top: the first is the kernel's own rootfs.
	if m := parts["root"]; len(m) > 0 {
		f := strings.Fields(m[len(m)-1])
		r.Disk = len(f) > 2 && onDisk(f[0], f[2])
	}
	return r, nil
}

// onDisk reports whether a root filesystem is on a disk of the node itself.
func onDisk(source, kind string) bool {
	if kind == "zfs" {
		return true // It names a pool where others name a device.
	}
	for _, memory := range []string{"/dev/ram", "/dev/loop", "/dev/zram"} {
		if strings.HasPrefix(source, memory) {
			return false
		}
	}
	return strings.HasPrefix(source, "/dev/")
}

// variables reads the lines NAME='value' of an xcatinfo file.
func variables(lines []string) map[string]string {
	v := map[string]string{}
	for _, l := range lines {
		if name, value, ok := strings.Cut(strings.TrimSpace(l), "="); ok {
			v[name] = strings.Trim(value, `'"`)
		}
	}
	return v
}
