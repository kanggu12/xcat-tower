// Package doctor checks that everything this program needs is there and answers.
// It only reads.
package doctor

import (
	"context"
	"errors"
	"maps"
	"path"
	"slices"
	"strconv"
	"strings"

	"github.com/kanggu12/xcat-tower/internal/core/fact"
	"github.com/kanggu12/xcat-tower/internal/core/nodes"
	"github.com/kanggu12/xcat-tower/internal/core/reason"
	"github.com/kanggu12/xcat-tower/internal/core/state"
	"github.com/kanggu12/xcat-tower/internal/engine/look"
)

// The checks, in the order they are made. The names are part of --json.
const (
	Settings  = "settings"
	XCAT      = "xcat"
	Commands  = "commands"
	Site      = "site"
	Space     = "space"
	Records   = "records"
	Servers   = "service-nodes"
	Nodes     = "nodes"
	Images    = "images"
	Boot      = "boot"
	Scheduler = "scheduler"
	Profiles  = "profiles"
)

// Check is one thing that was looked at.
type Check struct {
	Name  string
	OK    fact.Of[bool] // Unknown: it could not be found out.
	About string        // What was found: a version, a number, names.
	Err   error
}

// Source is what the checks need besides what look reads.
type Source interface {
	look.Source
	Settings() []string // The files that were read.
	Missing() []string  // xCAT's commands that are not there.
	Free(dir string) (int64, error)
	Kept(ctx context.Context) (string, error) // Where the records are, or "" for who has none. An error: they cannot be used.
	Profiles(ctx context.Context) error       // An error: one is wrong, or two have the same node.
}

// Room is the least free space in /install to make another image in: a packed
// one, the folder it is made from, and some to spare.
const Room = 20 << 30

// Run makes every check. One that fails does not keep the others from being made.
func Run(ctx context.Context, src Source) []Check {
	files := src.Settings()
	all := []Check{{Name: Settings, OK: fact.Some(true), About: strings.Join(files, ", ")}}
	add := func(name string, ok bool, about string, err error) {
		c := Check{Name: name, OK: fact.Some(ok), About: about, Err: err}
		if err != nil {
			c.OK = fact.Unknown[bool](err)
		}
		all = append(all, c)
	}

	missing := src.Missing()
	add(Commands, len(missing) == 0, strings.Join(missing, ", "), nil)
	version, err := src.Version(ctx)
	add(XCAT, true, version, err)
	if err != nil {
		return all // Everything else comes from its daemon, and would fail alike.
	}
	site, err := src.Site(ctx)
	install := site["installdir"]
	if install == "" {
		install = "/install"
	}
	add(Site, site["master"] != "" && site["domain"] != "", site["master"], err)
	free, err := src.Free(install)
	add(Space, free >= Room, path.Clean(install)+" "+strconv.FormatInt(free, 10), err)
	if kept, err := src.Kept(ctx); err != nil { // Whatever changes something would stop at once.
		all = append(all, Check{Name: Records, OK: fact.Some(false), Err: err})
	} else if kept != "" {
		add(Records, true, kept, nil)
	}
	err = src.Profiles(ctx)
	var wrong *reason.Reason
	if errors.As(err, &wrong) { // The settings are wrong. Any other error is a command that failed.
		all = append(all, Check{Name: Profiles, OK: fact.Some(false), Err: err})
	} else {
		add(Profiles, true, "", err)
	}

	v, err := look.Look(ctx, src, look.Options{Packed: true})
	if err != nil {
		add(Nodes, false, "", err)
		return all
	}
	if len(v.Servers) > 0 { // Most clusters have none, and then there is nothing to say.
		var silent []string
		for s, why := range v.Servers {
			if why != nil {
				silent = append(silent, s)
			}
		}
		slices.SortFunc(silent, nodes.Compare)
		about := strconv.Itoa(len(v.Servers))
		if len(silent) > 0 {
			about = strings.Join(silent, ",")
		}
		add(Servers, len(silent) == 0, about, nil)
	}
	compute, should, answer := 0, 0, 0
	var asking error // Why nodes were not even asked.
	misplaced := []string{}
	for _, n := range v.Nodes {
		if n.Device() {
			continue
		}
		compute++
		if n.State != state.Off {
			should++
		}
		if n.Running.Known() {
			answer++
		}
		var r *reason.Reason
		if errors.As(n.Running.Why(), &r) && r.Code == reason.AskFailed {
			asking = r
		}
		if fact.Is(n.Starts, false) { // Also of one that is off, and is switched on some day.
			misplaced = append(misplaced, n.Name)
		}
	}
	// With every node switched off there is nobody to answer, and that all is well
	// cannot be said either.
	if about := strconv.Itoa(answer) + "/" + strconv.Itoa(should) + "/" + strconv.Itoa(compute); asking == nil && should == 0 && compute > 0 {
		all = append(all, Check{Name: Nodes, About: about})
	} else {
		add(Nodes, answer == should, about, asking)
	}
	// A definition with nothing packed is what copycds leaves behind, and is no
	// fault until a node is given it.
	bad := map[string]bool{}
	var unread error
	for _, n := range v.Nodes {
		i, ok := v.Images[n.Assigned]
		switch {
		case n.Assigned == "":
		case !ok, i.Packs() && i.Packed.ID.IsNone():
			bad[n.Assigned] = true
		case i.Packs() && !i.Packed.ID.Known() && unread == nil:
			unread = i.Packed.ID.Why()
		}
	}
	if len(bad) > 0 { // What is known to be wrong is said first.
		unread = nil
	}
	add(Images, len(bad) == 0, strings.Join(slices.Sorted(maps.Keys(bad)), ", "), unread)
	unread = nil
	if len(misplaced) == 0 {
		unread = v.BootErr()
	}
	add(Boot, len(misplaced) == 0, strings.Join(misplaced, ", "), unread)
	add(Scheduler, true, v.Scheduler, v.QueueErr)
	return all
}
