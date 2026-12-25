// Package xcat is the only one that calls xCAT's commands and reads its files.
package xcat

import (
	"context"
	"encoding/csv"
	"errors"
	"fmt"
	"io"
	"os"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/kanggu12/xcat-tower/internal/core/cluster"
	"github.com/kanggu12/xcat-tower/internal/machine/run"
)

// answer is how long a command that only reads xCAT's database may take. The
// daemon answers one of these in well under a second; a daemon that is stuck
// does not answer at all.
const answer = 30 * time.Second

// XCAT is an xCAT installation on this machine.
type XCAT struct {
	Root string // "/opt/xcat"
	Run  run.Runner
	Env  []string // The environment of every command.
	// Zone is where the times in xCAT's database are read: it writes the local
	// time of the management node without saying so.
	Zone *time.Location
	// SSHOptions come before the ones used here, and ssh takes the first it is given.
	SSHOptions string
	Fanout     int           // Nodes that one xdsh asks at the same time. 0 is 64.
	Wait       time.Duration // For one node to answer. 0 is 15 seconds.
	// Keep stays open in the commands that change nodes, as run.Cmd has it, and Also gets
	// what they say.
	Keep *os.File
	Also io.Writer
	// Of returns the service nodes of a node, when it is not nil. nodeset has all of them
	// work at every node, and what one that has nothing to do with it says is left out.
	Of func(node string) []string

	sums    sums
	placing sync.Mutex
}

// Environ is the environment xCAT's commands are given, made from this
// program's own. They need XCATROOT, and sudo's PATH may lack their folders.
func Environ(root string, own []string) []string {
	env := []string{
		"XCATROOT=" + root,
		"PATH=" + root + "/bin:" + root + "/sbin:/usr/sbin:/usr/bin:/sbin:/bin",
		"LC_ALL=C", // Their words are read here, and Perl warns about a missing locale.
	}
	for _, e := range own {
		name, _, _ := strings.Cut(e, "=")
		switch {
		// Which daemon and which user it is stays as the administrator set it.
		case name == "HOME", name == "USER", name == "LOGNAME", name == "PERL5LIB",
			name == "XCATHOST", name == "XCATCFG", name == "SSH_AUTH_SOCK":
			env = append(env, e)
		}
	}
	return env
}

// inSbin are the commands used here that xCAT keeps in sbin. The others are in bin.
var inSbin = map[string]bool{"nodeset": true, "packimage": true, "rmimage": true, "tabdump": true}

// path is where a command is.
func (x *XCAT) path(name string) string {
	if inSbin[name] {
		return x.Root + "/sbin/" + name
	}
	return x.Root + "/bin/" + name
}

// call runs one of xCAT's commands and returns what it answered.
func (x *XCAT) call(ctx context.Context, limit time.Duration, name string, args ...string) (string, error) {
	r, err := x.Run.Run(ctx, run.Cmd{Args: append([]string{x.path(name)}, args...), Env: x.Env, Timeout: limit})
	return r.Stdout, err
}

var nodeAttrs = []string{"arch", "groups", "hwtype", "mgt", "netboot", "nodetype", "provmethod", "servicenode", "status", "statustime", "tftpdir", "tftpserver", "xcatmaster"}

// Nodes returns every node, in the order of xCAT.
func (x *XCAT) Nodes(ctx context.Context) ([]cluster.Node, error) {
	// A list that was cut short looks like a smaller cluster. nodels lists the
	// names by another way through xCAT, and both have to agree.
	type names struct {
		all []string
		err error
	}
	second := make(chan names, 1)
	go func() {
		out, err := x.call(ctx, answer, "nodels")
		second <- names{strings.Fields(out), err}
	}()
	out, err := x.call(ctx, answer, "lsdef", "-t", "node", "-l", "-i", strings.Join(nodeAttrs, ","))
	list := <-second
	if err = errors.Join(err, list.err); err != nil {
		return nil, err
	}
	objects, err := stanzas(out, nodeAttrs)
	for n := 1; err == nil && mute(objects) && n < looks; n++ {
		if out, err = x.call(ctx, answer, "lsdef", "-t", "node", "-l", "-i", strings.Join(nodeAttrs, ",")); err == nil {
			objects, err = stanzas(out, nodeAttrs)
		}
	}
	if err != nil {
		return nil, err
	}
	nodes := make([]cluster.Node, 0, len(objects))
	defined := make([]string, 0, len(objects))
	for _, o := range objects {
		// With -i every attribute is printed, set or not. One that is missing means
		// that the answer ends in the middle of this node.
		if len(o.attrs) != len(nodeAttrs) {
			return nil, fmt.Errorf("lsdef: the answer about %s is not complete", o.name)
		}
		nodes, defined = append(nodes, x.node(o)), append(defined, o.name)
	}
	slices.Sort(defined)
	slices.Sort(list.all)
	if !slices.Equal(defined, list.all) {
		return nil, fmt.Errorf("lsdef names %d nodes and nodels %d: not the same list", len(defined), len(list.all))
	}
	return nodes, nil
}

func (x *XCAT) node(o object) cluster.Node {
	n := cluster.Node{
		Name: o.name, Groups: list(o.attrs["groups"]), Arch: o.attrs["arch"], Mgt: o.attrs["mgt"],
		Netboot: o.attrs["netboot"], Assigned: o.attrs["provmethod"], Status: o.attrs["status"],
		ServiceNode: o.attrs["servicenode"], NodeType: o.attrs["nodetype"], HWType: o.attrs["hwtype"], TFTPDir: o.attrs["tftpdir"], TFTPServer: o.attrs["tftpserver"],
	}
	if n.ServiceNode == "" {
		n.ServiceNode = o.attrs["xcatmaster"]
	}
	// Anybody can write another form into this field. The node then has no such time,
	// and nothing about the other nodes is in doubt.
	if t, err := time.ParseInLocation(Stamp, o.attrs["statustime"], x.zone()); err == nil {
		n.StatusAt = t
	}
	return n
}

func (x *XCAT) zone() *time.Location {
	if x.Zone == nil {
		return time.Local
	}
	return x.Zone
}

// list cuts a value of names with commas between them.
func list(value string) []string {
	return strings.FieldsFunc(value, func(r rune) bool { return r == ',' || r == ' ' })
}

var imageAttrs = []string{"addkcmdline", "osarch", "osvers", "profile", "provmethod", "rootfstype", "rootimgdir"}

// Images returns every osimage definition, in the order of xCAT.
func (x *XCAT) Images(ctx context.Context) ([]cluster.Image, error) {
	out, err := x.call(ctx, answer, "lsdef", "-t", "osimage", "-l", "-i", strings.Join(imageAttrs, ","))
	if err != nil {
		return nil, err
	}
	objects, err := stanzas(out, imageAttrs)
	if err != nil {
		return nil, err
	}
	images := make([]cluster.Image, 0, len(objects))
	for _, o := range objects {
		images = append(images, cluster.Image{
			Name: o.name, Provmethod: o.attrs["provmethod"], Profile: o.attrs["profile"], Arch: o.attrs["osarch"],
			OS: o.attrs["osvers"], RootImgDir: o.attrs["rootimgdir"], RootFS: o.attrs["rootfstype"], KernelArgs: o.attrs["addkcmdline"],
		})
	}
	return images, nil
}

// Site returns the site table: the settings of the whole cluster.
func (x *XCAT) Site(ctx context.Context) (map[string]string, error) {
	out, err := x.call(ctx, answer, "tabdump", "site")
	if err != nil {
		return nil, err
	}
	rows, err := csv.NewReader(strings.NewReader(out)).ReadAll()
	if err != nil {
		return nil, fmt.Errorf("tabdump site: %w", err)
	}
	if len(rows) == 0 || !slices.Equal(rows[0], []string{"#key", "value", "comments", "disable"}) {
		return nil, errors.New("tabdump site: not the columns that were expected")
	}
	site := make(map[string]string, len(rows))
	for _, r := range rows[1:] {
		// A row that is switched off is as if it were not there.
		if off := strings.ToLower(r[3]); off != "" && off != "0" && off != "no" {
			continue
		}
		site[r[0]] = r[1]
	}
	return site, nil
}

// Range returns the nodes a noderange stands for.
func (x *XCAT) Range(ctx context.Context, noderange string) ([]string, error) {
	// A word that starts with a dash would be an option of nodels, and without one it lists every
	// node there is.
	if strings.HasPrefix(noderange, "-") || strings.Trim(noderange, ", \t\r\n") == "" {
		return nil, fmt.Errorf("%q is no noderange", noderange)
	}
	out, err := x.call(ctx, answer, "nodels", noderange)
	return strings.Fields(out), err
}

// Version returns xCAT's version, "2.20.1".
func (x *XCAT) Version(ctx context.Context) (string, error) {
	out, err := x.call(ctx, answer, "lsxcatd", "-v")
	if err != nil {
		return "", err
	}
	f := strings.Fields(out)
	if len(f) < 2 || f[0] != "Version" {
		return "", fmt.Errorf("lsxcatd: cannot read %q", strings.TrimSpace(out))
	}
	return f[1], nil
}
