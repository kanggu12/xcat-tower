package xcat

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/kanggu12/xcat-tower/internal/core/reason"
	"github.com/kanggu12/xcat-tower/internal/machine/run"
)

const (
	// assigning is how long one nodeset may take. It needs about two seconds, and some
	// more for each node.
	assigning = 5 * time.Minute
	// powering is how long BMCs may take. xCAT gives one that is silent up after 15
	// seconds, and asks 64 at the same time.
	powering = 3 * time.Minute
)

// Assign has nodeset give nodes an osimage: in the database, and in the files that they
// boot from. fresh also has it copy the kernel and the initrd to where nodes load them. It
// writes over those that are there.
//
// It returns why it did not work, for those nodes. That is only what nodeset says: one that
// it refuses can be assigned the osimage in the database all the same.
func (x *XCAT) Assign(ctx context.Context, nodes []string, image string, fresh bool) map[string]error {
	// One that was asked for before, and that nobody waits for any more, would write over
	// what this one does.
	if !x.Rest(ctx, nodes, assigning) {
		failed := map[string]error{}
		for _, n := range nodes {
			failed[n] = reason.New(reason.TooSlow, "nodeset")
		}
		return failed
	}
	args := []string{"osimage=" + image}
	if !fresh {
		args = append(args, "--noupdateinitrd")
	}
	_, failed := x.change(ctx, assigning, nodes, "nodeset", args...)
	return failed
}

// Target is a node that is to be started.
type Target struct {
	Name string
	Mgt  string // What xCAT handles it with.
	UEFI bool   // It was started by UEFI, and has to be again.
	Disk bool   // It starts from where its BIOS has it, and is not told to use the network.
}

// start is how xCAT starts a node from the network, by its mgt.
type start int

const (
	never  start = iota
	byBMC        // Its BMC is told where to boot from, and then to restart.
	byHMC        // rnetboot does all of it.
	always       // It is set up to boot from the network each time.
)

var starts = map[string]start{"ipmi": byBMC, "openbmc": byBMC, "hmc": byHMC, "ivm": byHMC, "fsp": byHMC,
	"blade": always, "kvm": always, "esx": always, "rhevm": always}

// Starts reports whether nodes with this mgt can be started from the network.
func Starts(mgt string) bool { return starts[mgt] != never }

// Start has nodes boot, from the network but for Disk, whether they are on or off. It returns why it did
// not work, for those nodes. An error of reason.TooSlow is one that leaves open whether the
// node was told.
//
// rinstall is not used for it: that calls nodeset again.
func (x *XCAT) Start(ctx context.Context, nodes []Target) map[string]error {
	failed := map[string]error{}
	kinds := map[start][]string{}
	var told []Target
	for _, n := range nodes {
		switch how := starts[n.Mgt]; {
		case how == never:
			failed[n.Name] = fmt.Errorf("xCAT has no way to start a node with mgt=%s from the network", n.Mgt)
		case n.Disk:
			kinds[always] = append(kinds[always], n.Name)
		case how == byBMC:
			told = append(told, n)
		default:
			kinds[how] = append(kinds[how], n.Name)
		}
	}
	maps.Copy(failed, x.FromNet(ctx, told))
	for _, n := range told {
		if failed[n.Name] == nil {
			kinds[byBMC] = append(kinds[byBMC], n.Name)
		}
	}
	if names := kinds[byHMC]; len(names) > 0 {
		_, bad := x.change(ctx, assigning, names, "rnetboot")
		maps.Copy(failed, open(bad, "rnetboot"))
	}
	if names := slices.Concat(kinds[byBMC], kinds[always]); len(names) > 0 {
		_, bad := x.change(ctx, powering, names, "rpower", "boot")
		maps.Copy(failed, open(bad, "rpower"))
	}
	return failed
}

// Told reports whether the BMC of a node with this mgt has to be told to start it from the
// network.
func Told(mgt string) bool { return starts[mgt] == byBMC }

// FromNet has the BMCs of nodes start them from the network the next time. It returns why it
// did not work, for those nodes: they would start from their disk, or from what their BIOS
// has first.
func (x *XCAT) FromNet(ctx context.Context, nodes []Target) map[string]error {
	failed := map[string]error{}
	for _, uefi := range []bool{false, true} {
		var names []string
		for _, n := range nodes {
			if uefi == (n.UEFI && n.Mgt == "ipmi") { // OpenBMC has no such option.
				names = append(names, n.Name)
			}
		}
		if len(names) == 0 {
			continue
		}
		args := []string{"net"}
		if uefi {
			args = append(args, "-u")
		}
		said, bad := x.change(ctx, powering, names, "rsetboot", args...)
		for _, n := range names {
			var late *reason.Reason
			switch {
			case errors.As(bad[n], &late) && late.Code == reason.TooSlow: // It was not told to restart, for certain.
				failed[n] = reason.New(reason.Refused, "rsetboot did not end in time")
			case bad[n] != nil:
				failed[n] = bad[n]
			case !slices.Contains(said[n], "Network"):
				failed[n] = reason.New(reason.Refused, fmt.Sprintf("rsetboot says %q", strings.Join(said[n], " ")))
			}
		}
	}
	return failed
}

// open marks those errors that leave open whether a command has reached a BMC.
func open(failed map[string]error, name string) map[string]error {
	for n, err := range failed {
		if strings.Contains(strings.ToLower(err.Error()), "time") { // "timeout", "timed out".
			failed[n] = reason.New(reason.TooSlow, name)
		}
	}
	return failed
}

// Turn has rpower switch nodes on or off. It returns why it did not work, for those nodes.
func (x *XCAT) Turn(ctx context.Context, nodes []string, on bool) map[string]error {
	word := "off"
	if on {
		word = "on"
	}
	_, failed := x.change(ctx, powering, nodes, "rpower", word)
	return open(failed, "rpower")
}

// wrongNames finds the nodes that xCAT does not have. It does nothing at all then, also not
// for the others.
var wrongNames = regexp.MustCompile(`(?m)Invalid nodes and/or groups in noderange: (\S+)`)

// change runs one of xCAT's commands that change nodes. It returns what was said about each
// node, and for those that it did not work for why.
func (x *XCAT) change(ctx context.Context, limit time.Duration, nodes []string, name string, args ...string) (said map[string][]string, failed map[string]error) {
	return x.changed(ctx, limit, nodes, append([]string{x.path(name), "{nodes}"}, args...))
}

// changed does the same with any command.
func (x *XCAT) changed(ctx context.Context, limit time.Duration, nodes, command []string) (said map[string][]string, failed map[string]error) {
	args := make([]string, len(command))
	for i, a := range command {
		args[i] = strings.ReplaceAll(a, "{nodes}", strings.Join(nodes, ","))
	}
	name := filepath.Base(command[0])
	r, err := x.Run.Run(ctx, run.Cmd{Args: args, Env: x.Env, Timeout: limit, Keep: x.Keep, Also: x.Also})
	failed = map[string]error{}
	if m := wrongNames.FindStringSubmatch(r.Stderr); m != nil && err != nil {
		gone := strings.Split(m[1], ",")
		var rest []string
		for _, n := range nodes {
			if slices.Contains(gone, n) {
				failed[n] = reason.New(reason.Refused, plain(m[0]))
			} else {
				rest = append(rest, n)
			}
		}
		if len(rest) > 0 && len(rest) < len(nodes) { // Once more, without those.
			more, bad := x.changed(ctx, limit, rest, command)
			maps.Copy(failed, bad)
			return more, failed
		}
	}
	said = byNode(r.Stdout, nodes)
	why := byNode(complaints(r.Stderr), nodes)
	if x.Of != nil {
		for n, lines := range why {
			why[n] = slices.DeleteFunc(lines, func(l string) bool { return x.foreign(n, l) })
		}
	}
	gone := lost(r.Stderr)
	var late *run.Failed
	for _, n := range nodes {
		switch {
		case failed[n] != nil:
		case len(why[n]) > 0 && err != nil: // With an end of 0 it is only a warning.
			failed[n] = reason.New(reason.Refused, plain(why[n][len(why[n])-1]))
		case err == nil || len(said[n]) > 0:
		case errors.As(err, &late) && late.TimedOut:
			failed[n] = reason.New(reason.TooSlow, name)
		case gone != nil: // Nobody has told the node anything.
			failed[n] = gone
		default:
			failed[n] = err
		}
	}
	return said, failed
}

// foreign reports whether a line about a node comes from a service node that is not its own:
// "[sn2]: Error: ...".
func (x *XCAT) foreign(node, line string) bool {
	in, ok := strings.CutPrefix(line, "[")
	by, _, end := strings.Cut(in, "]: ")
	if !ok || !end {
		return false
	}
	short := func(s string) string { s, _, _ = strings.Cut(s, "."); return s }
	host, _ := os.Hostname()
	return short(by) != short(host) && !slices.ContainsFunc(x.Of(node), func(s string) bool { return short(s) == short(by) })
}

// plain takes away what xCAT puts before its words: "[mn01]: Error: ".
func plain(line string) string {
	if strings.HasPrefix(line, "[") {
		if _, rest, ok := strings.Cut(line, "]: "); ok {
			line = rest
		}
	}
	for strings.HasPrefix(strings.ToLower(line), "error: ") {
		line = line[len("error: "):]
	}
	return strings.TrimSpace(line)
}
