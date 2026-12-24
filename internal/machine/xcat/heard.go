package xcat

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/kanggu12/xcat-tower/internal/machine/run"
)

// Heard is what xCAT's database has about a node that is on its way.
type Heard struct {
	Assigned string // The osimage, or "".
	Netboot  string // "xnba", ...
	Status   string // "booted", ...
	StatusAt string // In its own words: the time of the management node, without a zone.
}

var heardAttrs = []string{"netboot", "provmethod", "status", "statustime"}

// noNode finds the nodes that xCAT does not have in what lsdef complains about. It
// answers for the others all the same, and ends with 1.
var noNode = regexp.MustCompile(`Could not find an object named '[^']*' of type 'node'`)

// Heard returns that for some nodes, or for all of them when there are none. One that xCAT
// does not have any more is left out.
func (x *XCAT) Heard(ctx context.Context, nodes ...string) (map[string]Heard, error) {
	args := []string{x.path("lsdef"), "-t", "node", "-l", "-i", strings.Join(heardAttrs, ",")}
	if len(nodes) > 0 {
		args = append(args, strings.Join(nodes, ","))
	}
	r, err := x.Run.Run(ctx, run.Cmd{Args: args, Env: x.Env, Timeout: answer})
	var failed *run.Failed
	gone := errors.As(err, &failed) && failed.Exit > 0 && noNode.MatchString(r.Stderr)
	if err != nil && !gone {
		return nil, err
	}
	all := map[string]Heard{}
	if gone && strings.TrimSpace(r.Stdout) == "No object definitions have been found" {
		return all, nil
	}
	objects, err := stanzas(r.Stdout, heardAttrs)
	if err != nil {
		return nil, err
	}
	for _, o := range objects {
		if len(o.attrs) == len(heardAttrs) { // Or it was cut off.
			all[o.name] = Heard{Assigned: o.attrs["provmethod"], Netboot: o.attrs["netboot"], Status: o.attrs["status"], StatusAt: o.attrs["statustime"]}
		}
	}
	return all, nil
}

// Loading reports whether a node may be loading its kernel now, by what xCAT heard last. It
// goes on to "booting" or "postbooting" when that has been loaded.
func (x *XCAT) Loading(h Heard, now time.Time) bool {
	at, err := time.ParseInLocation(Stamp, h.StatusAt, x.zone())
	return (h.Status == "netbooting" || h.Status == "powering-on") && (err != nil || now.Sub(at) < loading)
}

// Stamp is how xCAT writes the time of a status.
const Stamp = "01-02-2006 15:04:05"

// loading is longer than any node takes to load a kernel and an initrd.
const loading = 10 * time.Minute

// changing finds the processes of xCAT's daemon that change nodes. Their names are
// "xcatd SSL: nodeset to n1,n2 for root@localhost".
var changing = regexp.MustCompile(`^xcatd SSL: (?:nodeset|rsetboot|rpower|rnetboot) to (\S+) for `)

// Left reports whether xCAT still changes some of these nodes. Its daemon goes on with a
// command when the program that has asked for it is long gone.
func (x *XCAT) Left(nodes []string) bool {
	names, _ := filepath.Glob("/proc/[0-9]*/cmdline")
	for _, name := range names {
		text, err := os.ReadFile(name)
		if err != nil { // It has ended just now.
			continue
		}
		m := changing.FindSubmatch(text)
		if m != nil && slices.ContainsFunc(strings.Split(string(m[1]), ","), func(n string) bool { return slices.Contains(nodes, n) }) {
			return true
		}
	}
	return false
}

// Rest waits until xCAT does not change any of these nodes, or for as long as limit. It
// reports whether that is so.
func (x *XCAT) Rest(ctx context.Context, nodes []string, limit time.Duration) bool {
	for end := time.Now().Add(limit); x.Left(nodes); {
		if ctx.Err() != nil || time.Now().After(end) {
			return false
		}
		time.Sleep(time.Second)
	}
	return true
}

// Order has nodes changed by a command that a site has in place of xCAT's. {nodes} in it
// is where their names go. It returns why it did not work, for those nodes.
func (x *XCAT) Order(ctx context.Context, nodes, command []string) map[string]error {
	_, failed := x.changed(ctx, powering, nodes, command)
	return open(failed, filepath.Base(command[0]))
}
