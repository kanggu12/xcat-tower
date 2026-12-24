//go:build unix

package xcat

import (
	"bytes"
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/csv"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"github.com/kanggu12/xcat-tower/internal/core/cluster"
	"github.com/kanggu12/xcat-tower/internal/core/reason"
	"github.com/kanggu12/xcat-tower/internal/core/spare"
	"github.com/kanggu12/xcat-tower/internal/machine/run"
)

// rmimages are the versions of xCAT's rmimage whose code was read, and that everything
// here was made for. It deletes without asking, and takes away mounts of this machine
// where it does not find what it expects.
var rmimages = map[string]string{
	"1a547e346dc14d0d6d003629c64fba2c1b7a91c5f01d7135b50469871e9c9137": "xCAT 2.14 to 2.19",
	"66322845d9cd62ce4c43e75d561b23835d97401c6986890e73335dffd4160bf3": "xCAT 2.20",
}

// Rmimage returns an error when the rmimage of this xCAT is not one that is known, or would
// work on another machine: what is mounted and who works there is not known here.
func (x *XCAT) Rmimage(ctx context.Context) error {
	for _, e := range x.Env {
		if at, ok := strings.CutPrefix(e, "XCATHOST="); ok && at != "" && !x.Here(ctx, host(at)) {
			return reason.New(reason.OtherDaemon, at)
		}
	}
	text, err := os.ReadFile(x.Root + "/lib/perl/xCAT_plugin/rmimage.pm")
	if err != nil {
		return err
	}
	if _, err := os.Stat(x.path("rmimage")); err != nil {
		return err
	}
	sum := sha256.Sum256(text)
	if at := hex.EncodeToString(sum[:]); rmimages[at] == "" {
		return reason.New(reason.OtherRmimage, at)
	}
	return nil
}

// Remove has xCAT delete the files of an osimage. How it ended says little: what is gone
// has to be looked at. refused is true when it said no before it began, as it does while
// something else has its lock.
func (x *XCAT) Remove(ctx context.Context, name string, out io.Writer) (refused bool, err error) {
	r, err := x.Run.Run(ctx, run.Cmd{Args: []string{x.path("rmimage"), name}, Env: x.Env, Timeout: making, Also: out})
	var f *run.Failed
	// It says "Removing ..." before each thing. One that did not end by itself may have
	// been about to, and its daemon goes on without it.
	if !errors.As(err, &f) || strings.Contains(r.Stdout+r.Stderr, "Removing ") {
		return false, err
	}
	if f.Exit > 0 && (strings.Contains(f.Stderr, "Error:") || strings.Contains(r.Stdout, "Unable to open socket connection to xcatd")) {
		return true, err // The second is said before anything is asked for.
	}
	var missing *os.PathError // There is no such program, or it cannot be run.
	return errors.As(f.Cause, &missing), err
}

// host is the name or the address in "mn1:3001", "[fd00::1%eth0]:3001" and "mn1".
func host(at string) string {
	if in, ok := strings.CutPrefix(at, "["); ok {
		at, _, _ = strings.Cut(in, "]")
	} else if strings.Count(at, ":") == 1 {
		at, _, _ = strings.Cut(at, ":")
	}
	at, _, _ = strings.Cut(at, "%")
	return at
}

// Stage is how the names of folders begin that a packimage on a machine leaves in that
// of an image when it is killed.
func Stage(host string) string {
	return ".packimage-" + strings.Map(func(r rune) rune {
		if r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '.' || r == '-' {
			return r
		}
		return '_'
	}, host) + "+"
}

// Undefine deletes the definition of an osimage.
func (x *XCAT) Undefine(ctx context.Context, name string, out io.Writer) error {
	_, err := x.Run.Run(ctx, run.Cmd{Args: []string{x.path("rmdef"), "-t", "osimage", "-o", name}, Env: x.Env, Timeout: answer, Also: out})
	return err
}

// table reads one of xCAT's tables. Lines that are switched off are left out.
func (x *XCAT) table(ctx context.Context, name string, columns ...string) ([]map[string]string, error) {
	out, err := x.call(ctx, answer, "tabdump", name)
	if err != nil {
		return nil, err
	}
	rows, err := csv.NewReader(strings.NewReader(out)).ReadAll()
	if err != nil {
		return nil, fmt.Errorf("tabdump %s: %w", name, err)
	}
	if len(rows) == 0 || len(rows[0]) == 0 || !strings.HasPrefix(rows[0][0], "#") {
		return nil, fmt.Errorf("tabdump %s: it does not begin with the names of its columns", name)
	}
	head := rows[0]
	head[0] = head[0][1:]
	for _, c := range append(columns, "disable") {
		if !slices.Contains(head, c) { // Another version, whose lines may say it in another way.
			return nil, fmt.Errorf("tabdump %s: there is no column %s", name, c)
		}
	}
	var all []map[string]string
	for _, row := range rows[1:] {
		line := map[string]string{}
		for i, v := range row { // Every line has as many as the first one, or it is no CSV.
			line[head[i]] = v
		}
		if off := strings.ToLower(line["disable"]); off == "" || off == "0" || off == "no" {
			all = append(all, line)
		}
	}
	return all, nil
}

// Given returns every line of xCAT's that names an osimage for nodes: what each node has
// from all its groups, and what the tables have, also for groups that are empty.
func (x *XCAT) Given(ctx context.Context) ([]spare.Given, error) {
	// The last four are what a node does one after the other when it is new. An osimage can
	// be one of these.
	then := []string{"chain", "currchain", "currstate", "ondiscover"}
	attrs := append([]string{"arch", "groups", "os", "profile", "provmethod"}, then...)
	out, err := x.call(ctx, answer, "lsdef", "-t", "node", "-l", "-i", strings.Join(attrs, ","))
	if err != nil {
		return nil, err
	}
	nodes, err := stanzas(out, attrs)
	if err != nil {
		return nil, err
	}
	var all []spare.Given
	has := map[string]bool{} // Nodes, and groups with a node in them.
	for _, n := range nodes {
		if len(n.attrs) != len(attrs) {
			return nil, fmt.Errorf("lsdef: the answer about %s is not complete", n.name)
		}
		has[n.name] = true
		for _, g := range list(n.attrs["groups"]) {
			has[g] = true
		}
		g := spare.Given{To: n.name, Image: n.attrs["provmethod"], OS: n.attrs["os"], Arch: n.attrs["arch"], Profile: n.attrs["profile"]}
		for _, a := range then {
			g.Words += n.attrs[a] + "\n"
		}
		all = append(all, g)
	}
	// xCAT can make a value from the name of a node: "|(.*)|image-($1)|" or "/a/b/". For
	// those that are there it did, above.
	made := func(to, v string) bool {
		return !has[to] && (strings.HasPrefix(v, "|") || strings.HasPrefix(v, "/"))
	}
	rows, err := x.table(ctx, "nodetype", "node", "os", "arch", "profile", "provmethod")
	if err != nil {
		return nil, err
	}
	for _, r := range rows {
		g := spare.Given{To: r["node"], Image: r["provmethod"], OS: r["os"], Arch: r["arch"], Profile: r["profile"]}
		for _, v := range []string{g.Image, g.OS, g.Arch, g.Profile} {
			g.Pattern = g.Pattern || made(g.To, v)
		}
		all = append(all, g)
	}
	// Some of these are seldom used. They have kernels and command lines by their paths.
	for _, t := range []struct{ name, key string }{{"chain", "node"}, {"bootparams", "node"}, {"iscsi", "node"}, {"boottarget", "bprofile"}} {
		if rows, err = x.table(ctx, t.name, t.key); err != nil {
			return nil, err
		}
		for _, r := range rows {
			g := spare.Given{To: r[t.key] + " (" + t.name + ")", Table: true}
			for name, v := range r {
				if name != t.key && name != "comments" {
					g.Words += v + "\n"
					g.Pattern = g.Pattern || t.name == "chain" && made(r[t.key], v)
				}
			}
			all = append(all, g)
		}
	}
	return all, nil
}

// Others returns every osimage with what it needs of the files on this machine.
func (x *XCAT) Others(ctx context.Context, site map[string]string) ([]spare.Other, error) {
	images, err := x.Images(ctx)
	if err != nil {
		return nil, err
	}
	out, err := x.call(ctx, answer, "lsdef", "-t", "osimage", "-l", "-i", strings.Join(spare.Files, ","))
	if err != nil {
		return nil, err
	}
	objects, err := stanzas(out, spare.Files)
	if err != nil {
		return nil, err
	}
	attrs := map[string]map[string]string{}
	for _, o := range objects {
		if len(o.attrs) != len(spare.Files) {
			return nil, fmt.Errorf("lsdef: the answer about %s is not complete", o.name)
		}
		attrs[o.name] = o.attrs
	}
	var all []spare.Other
	for _, i := range images {
		if attrs[i.Name] == nil || len(attrs) != len(images) {
			return nil, fmt.Errorf("lsdef names %d osimages, and then %d: not the same list", len(images), len(attrs))
		}
		all = append(all, spare.Other{Name: i.Name, Installs: i.Provmethod == "install", Folder: ImageDir(i, site), Attrs: attrs[i.Name]})
	}
	return all, nil
}

// bootDirs are where xCAT writes what nodes get when they start, for every kind of
// loader that it knows, below the folder that they load from.
var bootDirs = []string{"boot/grub2", "etc", "petitboot", "pxelinux.cfg", "xcat/ipxe/nets", "xcat/ipxe/nodes", "xcat/xnba/nets", "xcat/xnba/nodes"}

// bootTop are the names of those right in it, which nodes of the Power kind load: by their
// address and by that of their network card.
var bootTop = regexp.MustCompile(`^([0-9A-F]{8}|yaboot\.conf-.*)$`)

// BootFiles reads all of them, also those of nodes that are gone. nodes are the names
// of those that are there.
func (x *XCAT) BootFiles(tftp string, nodes map[string]bool) ([]spare.Boot, error) {
	var all []spare.Boot
	for _, dir := range append([]string{"."}, bootDirs...) {
		at := filepath.Join(tftp, dir)
		found, err := os.ReadDir(at)
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			return nil, err
		}
		for _, d := range found {
			if dir == "." && !bootTop.MatchString(d.Name()) {
				continue
			}
			file := filepath.Join(at, d.Name())
			st, err := os.Stat(file)
			if errors.Is(err, fs.ErrNotExist) { // Gone since, or a link to nothing.
				continue
			}
			if err != nil {
				return nil, err
			}
			if !st.Mode().IsRegular() {
				continue
			}
			if st.Size() > maxFile {
				if is, err := program(file); err != nil || !is {
					return nil, cmp.Or(err, fmt.Errorf("%s is larger than any boot file", file))
				}
				continue // The loaders are there, too.
			}
			text, _, err := read(func() (*os.File, error) { return os.Open(file) })
			if errors.Is(err, fs.ErrNotExist) {
				continue
			}
			if err != nil {
				return nil, err
			}
			all = append(all, spare.Boot{Path: file, Text: string(text), Stale: stale(dir, d.Name(), nodes)})
		}
	}
	return all, nil
}

// program reports whether a file is one, and no text.
func program(file string) (bool, error) {
	f, err := os.Open(file)
	if err != nil {
		return false, err
	}
	defer f.Close()
	head := make([]byte, 4096)
	n, err := io.ReadFull(f, head)
	return bytes.IndexByte(head[:n], 0) >= 0, err
}

// stale reports whether a boot file has the name of a node that is not there. A name
// that is made of an address says nothing about whose it is.
func stale(dir, name string, nodes map[string]bool) bool {
	if filepath.Base(dir) == "nets" || dir == "etc" || dir == "." || strings.HasPrefix(name, "grub") {
		return false
	}
	for _, end := range []string{".uefi", ".elilo", ".pxelinux"} {
		name = strings.TrimSuffix(name, end)
	}
	if name == "default" || strings.Trim(name, "0123456789ABCDEF") == "" || strings.HasPrefix(name, "01-") { // As PXELINUX has it: "0A0002", "01-52-54-...".
		return false
	}
	return !nodes[name]
}

// SharedTFTP reports whether service nodes have the boot files of this machine, and none
// of their own.
func SharedTFTP(site map[string]string) bool {
	switch strings.ToLower(site["sharedtftp"]) {
	case "0", "no", "n", "off":
		return false
	}
	return true
}

// Elsewhere returns the other machine that has the boot files of a node, or "". here tells
// of a name whether it is this machine.
func Elsewhere(n cluster.Node, site map[string]string, here func(string) bool) string {
	if SharedTFTP(site) {
		return ""
	}
	for _, server := range []string{n.ServiceNode, n.TFTPServer} {
		if server != "" && server != "<xcatmaster>" && server != site["master"] && !here(server) {
			return server
		}
	}
	return ""
}

// TFTPDir is where nodes load from.
func TFTPDir(site map[string]string) string {
	if dir := site["tftpdir"]; dir != "" {
		return dir
	}
	return "/tftpboot"
}

// Copies is the folder with the kernel and the initrd of an osimage that nodes load.
func Copies(site map[string]string, name string) string {
	return filepath.Join(TFTPDir(site), "xcat", "osimage", name)
}
