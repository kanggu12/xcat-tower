//go:build linux

// Package diagnose finds out why nodes do not work: from what xCAT, their BMCs and the
// scheduler say about them, from the logs of the machine that starts them, from their
// consoles, and from the nodes themselves where they answer.
package diagnose

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/kanggu12/xcat-tower/internal/core/boot"
	"github.com/kanggu12/xcat-tower/internal/core/fact"
	"github.com/kanggu12/xcat-tower/internal/core/reason"
	"github.com/kanggu12/xcat-tower/internal/core/settings"
	"github.com/kanggu12/xcat-tower/internal/core/state"
	"github.com/kanggu12/xcat-tower/internal/engine/look"
	"github.com/kanggu12/xcat-tower/internal/engine/ready"
	"github.com/kanggu12/xcat-tower/internal/machine/disk"
	"github.com/kanggu12/xcat-tower/internal/machine/logs"
	"github.com/kanggu12/xcat-tower/internal/machine/store"
	"github.com/kanggu12/xcat-tower/internal/machine/xcat"
)

// Source is what a diagnosis reads beside what every look does.
type Source interface {
	look.Source
	Addresses(ctx context.Context, names []string) ([]boot.Who, error)
	Shell(ctx context.Context, names []string, line string, limit time.Duration) map[string]fact.Of[xcat.Answer]
	Members(ctx context.Context) (map[string]string, error)
}

// Doctor makes diagnoses.
type Doctor struct {
	On      Source
	Records interface {
		Touched(names []string) (map[string]store.Touch, error)
	}
	Set   *settings.Settings
	Rules []boot.Rule
	Now   func() time.Time
	Root  string // Before the paths of logs and consoles, in tests.
}

// Finding is what was found out about a node.
type Finding struct {
	look.Node
	Causes []error // What is wrong, what says most first. None: nothing was found.

	Start   boot.Start // Its last start, by the logs.
	Since   time.Time  // They were read from here on.
	LogsErr error      // Why they could not be, or not all of them.

	Console    *logs.Console // nil: there is none.
	ConsoleErr error
	Heard      []boot.Heard // What of it says why.
	Old        bool         // Nothing was written to it since the start.

	Touch *store.Touch // What a task did to it last.

	// Lost are files that have capabilities in its image and none on the node. Most ways of
	// packing an image lose them, so this alone is no fault.
	Lost []string
}

const (
	// longest is how far back the logs are read, and early what a clock may differ, and what
	// happens before xCAT hears of a start.
	longest, early = 7 * 24 * time.Hour, 15 * time.Minute
	// inside is how long a node may take for one question.
	inside = time.Minute
)

// Look diagnoses the nodes of a noderange.
func (d *Doctor) Look(ctx context.Context, noderange string) (*look.View, []Finding, error) {
	v, err := look.Look(ctx, d.On, look.Options{Range: noderange, Power: true})
	if err != nil {
		return nil, nil, err
	}
	found := make([]Finding, 0, len(v.Nodes))
	names := make([]string, 0, len(v.Nodes))
	for _, n := range v.Nodes {
		if !n.Device() { // Nothing here fits one.
			found, names = append(found, Finding{Node: n}), append(names, n.Name)
		}
	}
	if len(found) == 0 {
		return v, nil, nil
	}
	d.logs(ctx, found, names)
	touched, err := d.Records.Touched(names)
	if err != nil {
		return nil, nil, err
	}
	for i := range found {
		f := &found[i]
		if t, ok := touched[f.Name]; ok {
			f.Touch = &t
		}
		f.Console, f.ConsoleErr = logs.Last(d.Root, d.Set.Diagnose.ConsoleDir, f.Name)
		if c := f.Console; c != nil {
			// A console that nobody writes to any more has what was wrong some other time.
			begin := f.Since
			if len(f.Start.Events) > 0 {
				begin = f.Start.Events[0].At
			}
			if f.Old = c.At.Before(begin.Add(-5 * time.Second)); !f.Old {
				f.Heard = boot.Find(c.Lines, d.Rules, len(f.Start.Events) == 0 || f.Start.Furthest() >= boot.Initrd)
			}
		}
	}
	inner, err := d.inside(ctx, v, found)
	if err != nil {
		return nil, nil, err
	}
	for i := range found {
		in := inner[found[i].Name]
		found[i].Causes, found[i].Lost = found[i].causes(in), in.lost
	}
	if ctx.Err() != nil {
		return nil, nil, reason.New(reason.Stopped, "")
	}
	return v, found, nil
}

// logs reads what the logs have about the last start of nodes.
func (d *Doctor) logs(ctx context.Context, found []Finding, names []string) {
	now := d.Now()
	fail := func(err error) {
		for i := range found {
			found[i].LogsErr = err
		}
	}
	who, err := d.On.Addresses(ctx, names)
	if err != nil {
		fail(err)
		return
	}
	site, err := d.On.Site(ctx)
	if err != nil {
		fail(err)
		return
	}
	since := now
	for _, f := range found {
		at := f.StatusAt // xCAT hears of a start as soon as it makes one, or when the initrd runs.
		if r, ok := f.Running.Get(); ok {
			if at = r.Since; now.Sub(at) > longest { // It is long past, and the others need not be read for it.
				continue
			}
		}
		if at.IsZero() {
			at = now.Add(-24 * time.Hour)
		}
		if at.Before(since) {
			since = at
		}
	}
	since = since.Add(-early)
	if last := now.Add(-longest); since.Before(last) {
		since = last
	}
	r := boot.NewReader(who, now)
	_, err = logs.Read(ctx, d.Root, since, func(line string) time.Time { at, _ := r.When(line); return at }, r.Line)
	size := sizes(site)
	for i := range found {
		f := &found[i]
		f.Since, f.LogsErr = since, err
		var here []boot.Event
		for _, e := range r.Events(f.Name) {
			if !e.At.Before(since) { // The rest of a log is read from a line somewhat before that.
				here = append(here, e)
			}
		}
		f.Start = boot.Last(here)
		f.Start.Whole(size)
		if server := cmp.Or(f.TFTPServer, f.ServiceNode); server != "" && !d.On.Here(ctx, server) {
			f.LogsErr = reason.New(reason.Elsewhere, server)
		}
	}
}

// sizes returns how large the files are that nodes ask the web server for.
func sizes(site map[string]string) func(string, time.Time) int64 {
	known := map[string]fs.FileInfo{}
	dirs := map[string]string{"/install/": cmp.Or(site["installdir"], "/install"), "/tftpboot/": cmp.Or(site["tftpdir"], "/tftpboot")}
	return func(file string, at time.Time) int64 {
		file = path.Clean("/" + file)
		st, ok := known[file]
		for of, dir := range dirs {
			if rest, in := strings.CutPrefix(file, of); in && !ok {
				st, _ = os.Stat(filepath.Join(dir, rest)) // nil: it is gone.
			}
		}
		known[file] = st
		if st == nil || !st.Mode().IsRegular() || st.ModTime().After(at) { // It was another one then.
			return -1
		}
		return st.Size()
	}
}

// inner is what a node says about itself.
type inner struct {
	step  error // The first step of its profile whose check does not pass.
	units []string
	lost  []string // Files that have lost their capabilities.
}

const failed = "systemctl --failed --plain --no-legend --no-pager 2>/dev/null | awk '{print $1}'"

// inside asks the nodes that answer.
func (d *Doctor) inside(ctx context.Context, v *look.View, found []Finding) (map[string]inner, error) {
	all := map[string]inner{}
	byImage, byProfile := map[string][]string{}, map[string][]string{}
	var up []string
	profiles, err := d.On.Members(ctx)
	if err != nil {
		return nil, err
	}
	for _, f := range found {
		if !f.Running.Known() {
			continue
		}
		up = append(up, f.Name)
		if f.Runs != "" {
			byImage[f.Runs] = append(byImage[f.Runs], f.Name)
		}
		if p := profiles[f.Name]; p != "" {
			byProfile[p] = append(byProfile[p], f.Name)
		}
	}
	if len(up) == 0 {
		return all, nil
	}
	for n, a := range d.On.Shell(ctx, up, failed, inside) {
		if a, ok := a.Get(); ok && a.Exit == 0 {
			i := all[n]
			i.units = words(a.Said)
			all[n] = i
		}
	}
	for _, name := range slices.Sorted(maps.Keys(byImage)) {
		dir := v.Images[name].RootImgDir
		if dir == "" {
			continue
		}
		files, err := disk.Capable(ctx, filepath.Join(dir, "rootimg"))
		if err != nil || len(files) == 0 {
			continue // Its folder is gone, and with it what could be compared.
		}
		quoted := make([]string, len(files))
		for i, f := range files {
			quoted[i] = xcat.Quote(f)
		}
		for n, a := range d.On.Shell(ctx, byImage[name], "command -v getcap >/dev/null || exit 9; for f in "+strings.Join(quoted, " ")+`; do [ ! -f "$f" ] || [ -n "$(getcap "$f")" ] || echo "$f"; done`, inside) {
			if a, ok := a.Get(); ok && a.Exit == 0 {
				i := all[n]
				i.lost = words(a.Said)
				all[n] = i
			}
		}
	}
	for _, name := range slices.Sorted(maps.Keys(byProfile)) {
		left := byProfile[name]
		for _, step := range d.Set.Profile[name].Steps { // Each needs the ones before it, as a rule.
			if len(left) == 0 {
				break
			}
			answers := d.On.Shell(ctx, left, d.Set.Step[step].Check, inside)
			left = slices.DeleteFunc(slices.Clone(left), func(n string) bool {
				a, ok := answers[n].Get()
				if ok && a.Exit == 0 {
					return false
				}
				why := "the node does not answer"
				if ok {
					why = ready.Came(a)
				}
				i := all[n]
				i.step = reason.New(reason.NotReady, step+": "+why)
				all[n] = i
				return true
			})
		}
	}
	return all, nil
}

func words(lines []string) []string { return strings.Fields(strings.Join(lines, " ")) }

// causes puts together what is wrong.
func (f *Finding) causes(in inner) []error {
	var all []error
	add := func(err error) {
		if err != nil && !slices.ContainsFunc(all, func(o error) bool { return o.Error() == err.Error() }) {
			all = append(all, err)
		}
	}
	wrong := func() {
		for _, e := range f.Start.Wrong() {
			// One that is on its way has always come to something last.
			if !e.Quiet || f.State != state.Booting {
				add(reason.New(e.Bad, e.What))
			}
		}
	}
	console := func() {
		for _, h := range f.Heard {
			add(reason.New(reason.ConsoleSays, cmp.Or(h.Says, h.Line)))
		}
	}
	if r, ok := f.Running.Get(); ok {
		if f.State.NeedsLook() {
			add(f.Why)
		}
		// What it is up with now is the start that the logs have, or an older one.
		if f.Start.Heard().After(r.Since.Add(-early)) && f.Start.Furthest() >= boot.Services {
			wrong()
		}
		add(in.step)
		if q, ok := f.Queue.Get(); ok {
			if why := q.Alone(); why != "" {
				add(reason.New(reason.SlurmOut, why))
			}
		}
		if len(in.units) > 0 {
			add(reason.New(reason.UnitsFailed, strings.Join(in.units, " ")))
		}
		return all
	}
	if f.State == state.Off {
		return nil // That is what it is, and nothing about a start says more.
	}
	if f.State == state.Unknown {
		add(f.Why)
	}
	if err := f.Power.Why(); err != nil && !errors.Is(err, fact.ErrNotAsked) { // Its BMC is silent, too.
		add(reason.New(reason.BMCSilent, power(err)))
	}
	switch f.Start.Furthest() {
	case boot.Nowhere:
		if f.State == state.Booting {
			break // xCAT is about to say it.
		}
		if add(f.LogsErr); f.LogsErr == nil {
			add(reason.New(reason.NoTrace, f.Since.Local().Format("Jan 2 15:04")))
		}
	case boot.Done:
		if wrong(); len(f.Start.Wrong()) == 0 {
			add(reason.New(reason.WentSilent, f.Start.Heard().Local().Format("Jan 2 15:04")))
		}
	default:
		wrong()
	}
	console()
	var on *reason.Reason
	if err := f.BootErr(); f.Assigned != "" && !(errors.As(err, &on) && on.Code == reason.OnServiceN) { // As it would not start next time either.
		add(err)
	}
	return all
}

// power is the words of a reason about a BMC.
func power(err error) string {
	var r *reason.Reason
	if errors.As(err, &r) && r.About != "" {
		return r.About
	}
	return fmt.Sprint(err)
}
