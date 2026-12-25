//go:build linux

package diagnose_test

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/kanggu12/xcat-tower/internal/core/boot"
	"github.com/kanggu12/xcat-tower/internal/core/cluster"
	"github.com/kanggu12/xcat-tower/internal/core/fact"
	"github.com/kanggu12/xcat-tower/internal/core/queue"
	"github.com/kanggu12/xcat-tower/internal/core/reason"
	"github.com/kanggu12/xcat-tower/internal/core/settings"
	"github.com/kanggu12/xcat-tower/internal/core/state"
	"github.com/kanggu12/xcat-tower/internal/engine/demo"
	"github.com/kanggu12/xcat-tower/internal/engine/diagnose"
	"github.com/kanggu12/xcat-tower/internal/engine/look"
	"github.com/kanggu12/xcat-tower/internal/machine/store"
	"github.com/kanggu12/xcat-tower/internal/machine/xcat"
)

// one is the demo with a single node of it, c001.
type one struct {
	*demo.Cluster
	status string
	since  time.Time // Of its status, and of its start.
	silent bool
	power  fact.Of[bool]
	server string // The one that starts it.
	far    string // What a service node has in its logs, or
	farWhy error  // why it does not say it.
	zone   *time.Location
	queue  string
	says   map[string]xcat.Answer // By a word in what is asked.
	noAsk  error                  // Of its addresses.
}

func (o *one) Nodes(ctx context.Context) ([]cluster.Node, error) {
	all, err := o.Cluster.Nodes(ctx)
	i := slices.IndexFunc(all, func(n cluster.Node) bool { return n.Name == "c001" })
	n := all[i]
	n.Status, n.StatusAt, n.TFTPServer = o.status, o.since, o.server
	return []cluster.Node{n, {Name: "sn1"}}, err
}

func (o *one) Running(ctx context.Context, names []string, _ func(map[string]fact.Of[state.Running])) map[string]fact.Of[state.Running] {
	all := o.Cluster.Running(ctx, names, nil)
	r, _ := all["c001"].Get()
	r.Since = o.since
	if all["c001"] = fact.Some(r); o.silent {
		all["c001"] = fact.Unknown[state.Running](reason.New(reason.SSH, "timed out"))
	}
	return all
}

func (o *one) Power(context.Context, []cluster.Node) map[string]fact.Of[bool] {
	return map[string]fact.Of[bool]{"c001": o.power}
}

func (o *one) Queue(context.Context) (look.Queue, error) {
	n := queue.Node{State: "IDLE", Jobs: fact.Some(0)}
	if o.queue != "" {
		n = queue.Node{State: "DOWN", Reason: o.queue, Jobs: fact.Some(0)}
	}
	return look.Queue{Kind: "slurm", Name: func(n string) string { return n }, Nodes: map[string]queue.Node{"c001": n}}, nil
}

func (o *one) Addresses(context.Context, []string) ([]boot.Who, error) {
	return []boot.Who{{Name: "c001", MACs: []string{"52:54:00:78:01:13"}, IPs: []string{"10.78.1.13"}}}, o.noAsk
}

func (o *one) Range(context.Context, string) ([]string, error) { return []string{"c001"}, nil }

func (o *one) LogsOf(_ context.Context, server string, who []boot.Who, files []string, _ time.Time) ([]string, *time.Location, error) {
	if server != "sn1" || len(who) != 1 || who[0].Name != "c001" || !slices.Contains(files, "/var/log/messages") {
		return nil, nil, fmt.Errorf("asked %s for %v in %v", server, who, files)
	}
	return strings.Split(o.far, "\n"), cmp.Or(o.zone, time.Local), o.farWhy
}

func (o *one) Members(context.Context) (map[string]string, error) {
	return map[string]string{"c001": "compute"}, nil
}

func (o *one) Shell(_ context.Context, names []string, line string, _ time.Duration) map[string]fact.Of[xcat.Answer] {
	all := map[string]fact.Of[xcat.Answer]{}
	for _, n := range names {
		all[n] = fact.Some(xcat.Answer{})
		for word, a := range o.says {
			if strings.Contains(line, word) {
				all[n] = fact.Some(a)
			}
		}
	}
	return all
}

type touched map[string]store.Touch

func (r touched) Touched([]string) (map[string]store.Touch, error) { return r, nil }

// The logs are those of a real node that was made to fail in each of these ways.
func TestLook(t *testing.T) {
	now := time.Now().Truncate(time.Second)
	on, off := fact.Some(true), fact.Some(false)
	silence := fact.Unknown[bool](reason.New(reason.Refused, "timeout"))
	rules := []boot.Rule{{Match: regexp.MustCompile("on unknown-block(.*)"), Says: "it had no initrd$1"}}
	for name, c := range map[string]struct {
		is      one
		log     string // A file of core/boot/testdata, which ends some minutes ago.
		console string // As log.
		written time.Duration
		rules   []boot.Rule
		want    string
	}{
		"it is well":            {is: one{status: "booted", power: on}, log: "good.log"},
		"it was up all along":   {is: one{status: "booted", power: on, since: now.Add(-900 * time.Hour)}},
		"a postscript failed":   {is: one{status: "failed", power: on}, log: "badpost.log", want: "post-failed fails 3; no-postscript isnotthere"},
		"it is off":             {is: one{status: "booted", power: off, silent: true}, log: "good.log"},
		"it has gone":           {is: one{status: "booted", power: on, silent: true}, log: "good.log", want: "went-silent *"},
		"gone, and its BMC too": {is: one{status: "booted", power: silence, silent: true}, log: "good.log", want: "bmc-silent timeout; went-silent *"},
		"no trace":              {is: one{status: "booted", power: on, silent: true}, want: "no-trace *"},
		"no address":            {is: one{status: "powering-on", power: on, silent: true}, log: "nodhcp.log", want: "no-offer network prov0: no free leases"},
		"no kernel":             {is: one{status: "powering-on", power: on, silent: true}, log: "nokernel.log", want: "file-refused 404 *"},
		"no root image":         {is: one{status: "netbooting", power: on, silent: true}, log: "noroot.log", want: "file-refused 404 *"},
		"a bad initrd": {is: one{status: "powering-on", power: on, silent: true, since: now.Add(-3 * time.Hour)}, log: "badinitrd.log", console: "badinitrd.console",
			want: "console-says *Unable to mount root fs on unknown-block(0,0); kernel-silent"},
		"the site has a name for it": {is: one{status: "powering-on", power: on, silent: true, since: now.Add(-3 * time.Hour)}, log: "badinitrd.log", console: "badinitrd.console", rules: rules,
			want: "console-says it had no initrd(0,0); kernel-silent"},
		"it is on its way":            {is: one{status: "powering-on", power: on, silent: true}, log: "badinitrd.log"},
		"its console is from before":  {is: one{status: "powering-on", power: on, silent: true, since: now.Add(-3 * time.Hour)}, log: "badinitrd.log", console: "badinitrd.console", written: time.Hour, want: "kernel-silent"},
		"another server starts it":    {is: one{status: "booted", power: on, silent: true, server: "10.9.9.9"}, want: "elsewhere 10.9.9.9"},
		"a service node starts it":    {is: one{status: "netbooting", power: on, silent: true, server: "sn1", far: "noroot.log"}, want: "file-refused 404 *"},
		"in another time zone":        {is: one{status: "netbooting", power: on, silent: true, server: "sn1", far: "nodhcp.log", zone: time.FixedZone("", 5*3600+1800)}, want: "no-offer network prov0: no free leases"},
		"its logs cannot be read":     {is: one{status: "booted", power: on, silent: true, server: "sn1", farWhy: reason.New(reason.CutShort, "")}, want: "logs-unread sn1: cut-short"},
		"and what is known here":      {is: one{status: "powering-on", power: on, silent: true, server: "sn1", farWhy: reason.New(reason.CutShort, "")}, log: "nokernel.log", want: "file-refused 404 *"},
		"it cannot be told from logs": {is: one{status: "booted", power: on, silent: true, noAsk: reason.New(reason.Refused, "lsdef")}, want: "refused lsdef"},
		"Slurm has put it out":        {is: one{status: "booted", power: on, queue: "Node unexpectedly rebooted"}, log: "good.log", want: "slurm-out Node unexpectedly rebooted"},
		"a step does not pass": {is: one{status: "booted", power: on, says: map[string]xcat.Answer{"mountpoint": {Exit: 1, Said: []string{"not mounted"}}, "last": {Exit: 1}}}, log: "good.log",
			want: "not-ready scratch: not mounted"},
		"its services are not known": {is: one{status: "booted", power: on, says: map[string]xcat.Answer{"systemctl": {Exit: 1, Said: []string{"Failed to connect to bus"}}}}, log: "good.log",
			want: "units-unknown Failed to connect to bus"},
		"systemd hangs": {is: one{status: "booted", power: on, says: map[string]xcat.Answer{"systemctl": {Exit: 124}}}, log: "good.log", want: "units-unknown its check does not end"},
		"services have failed": {is: one{status: "booted", power: on, says: map[string]xcat.Answer{"systemctl": {Said: []string{"a.service", "b.service"}}}}, log: "good.log",
			want: "units-failed a.service b.service"},
	} {
		t.Run(name, func(t *testing.T) {
			root := t.TempDir()
			if c.is.Cluster = demo.New(now, 20); c.is.since.IsZero() {
				c.is.since = now.Add(-10 * time.Minute)
			}
			if c.is.far != "" {
				c.is.far = shifted(t, c.is.far, now.Add(-3*time.Minute).In(cmp.Or(c.is.zone, time.Local)))
			}
			ends := now.Add(-3 * time.Minute)
			if c.log != "" {
				put(t, filepath.Join(root, "var/log/messages"), shifted(t, c.log, ends), ends)
			}
			if c.console != "" {
				put(t, filepath.Join(root, "var/log/consoles/c001"), read(t, c.console), ends.Add(-c.written))
			}
			set := settings.Default()
			set.Profile = map[string]settings.Profile{"compute": {Steps: []string{"network", "scratch", "last"}}}
			set.Step = map[string]settings.Step{"network": {Check: "true"}, "scratch": {Check: "mountpoint -q /scratch"}, "last": {Check: "last"}}
			d := diagnose.Doctor{On: &c.is, Records: touched{}, Set: set, Rules: c.rules, Now: func() time.Time { return now }, Root: root}
			_, found, err := d.Look(t.Context(), "c001")
			if err != nil || len(found) != 1 {
				t.Fatal(err, found)
			}
			var got []string
			for _, err := range found[0].Causes {
				var r *reason.Reason
				if !errors.As(err, &r) {
					t.Errorf("%v has no code", err)
					continue
				}
				got = append(got, strings.TrimSpace(r.Code+" "+r.About))
			}
			if want := "^" + strings.ReplaceAll(regexp.QuoteMeta(c.want), `\*`, ".+") + "$"; !regexp.MustCompile(want).MatchString(strings.Join(got, "; ")) {
				t.Errorf("got %q, want %q (%s, came to %s)", got, c.want, found[0].State, found[0].Start.Furthest())
			}
		})
	}
}

// A node that a task has restarted, and that does not come back.
func TestLost(t *testing.T) {
	now := time.Now().Truncate(time.Second)
	for name, c := range map[string]struct{ log, console, want string }{
		"no root image": {log: "noroot.log", want: "file-refused: 404 /install/netboot/rocky9.9/x86_64/r9.20261224-1/rootimg.cpio.gz"},
		"a bad initrd":  {log: "badinitrd.log", console: "badinitrd.console", want: "console-says: "},
		"no console":    {log: "badinitrd.log", want: "kernel-silent"},
		"no trace":      {},
	} {
		root := t.TempDir()
		ends := now.Add(-3 * time.Minute)
		if c.log != "" {
			put(t, filepath.Join(root, "var/log/messages"), shifted(t, c.log, ends), ends)
		}
		if c.console != "" {
			put(t, filepath.Join(root, "var/log/consoles/c001"), read(t, c.console), ends)
		}
		d := diagnose.Doctor{On: &one{Cluster: demo.New(now, 20)}, Set: settings.Default(), Now: func() time.Time { return now }, Root: root}
		none := func(string) []string { return nil }
		got := d.Lost(t.Context(), []string{"c001"}, none, now.Add(-time.Hour))["c001"]
		if text := fmt.Sprint(got); c.want == "" && got != nil || !strings.HasPrefix(text, c.want) {
			t.Errorf("%s: got %q", name, text)
		}
		// What was before it was restarted is of no use.
		if got := d.Lost(t.Context(), []string{"c001"}, none, now.Add(-time.Minute)); len(got) != 0 && c.console == "" {
			t.Errorf("%s: got %v from before", name, got)
		}
	}
}

// One behind a service node has its trace there.
func TestLostBehindAServiceNode(t *testing.T) {
	now := time.Now().Truncate(time.Second)
	o := &one{Cluster: demo.New(now, 20), far: shifted(t, "noroot.log", now.Add(-3*time.Minute))}
	d := diagnose.Doctor{On: o, Set: settings.Default(), Now: func() time.Time { return now }, Root: t.TempDir()}
	got := d.Lost(t.Context(), []string{"c001"}, func(string) []string { return []string{"sn1"} }, now.Add(-time.Hour))["c001"]
	if got == nil || !strings.HasPrefix(got.Error(), "file-refused: 404 ") {
		t.Errorf("got %v", got)
	}
}

func read(t *testing.T, name string) string {
	t.Helper()
	text, err := os.ReadFile(filepath.Join("../../core/boot/testdata", name))
	if err != nil {
		t.Fatal(err)
	}
	return string(text)
}

func put(t *testing.T, path, text string, at time.Time) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(text), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(path, at, at); err != nil {
		t.Fatal(err)
	}
}

// shifted is a log of cn3 as one of c001 whose last line is of another time.
func shifted(t *testing.T, name string, ends time.Time) string {
	r := boot.NewReader(nil, time.Date(2026, 12, 25, 0, 0, 0, 0, time.UTC))
	lines := strings.Split(strings.TrimSpace(strings.ReplaceAll(read(t, name), "cn3", "c001")), "\n")
	var last time.Time
	for _, l := range lines {
		if at, _ := r.When(l); at.After(last) {
			last = at
		}
	}
	for i, l := range lines {
		at, _ := r.When(l)
		at = at.Add(ends.Sub(last)).In(ends.Location())
		if l[3] == ' ' { // "Dec 24 20:54:51 mn1 ..."
			lines[i] = at.Format(time.Stamp) + l[15:]
			continue
		}
		from, to := strings.IndexByte(l, '['), strings.IndexByte(l, ']')
		lines[i] = l[:from+1] + at.Format("02/Jan/2006:15:04:05 -0700") + l[to:]
	}
	return strings.Join(lines, "\n") + "\n"
}
