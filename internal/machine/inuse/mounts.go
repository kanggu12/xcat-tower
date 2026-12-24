//go:build linux

// Package inuse finds out who uses a folder of this machine. It only reads.
//
// The same folder has many names: over a link, over a mount of a part of a disk
// somewhere else, and in a container that has it for its /. So names are not compared,
// but places: which file system it is on, and where in it.
package inuse

import (
	"fmt"
	"path"
	"strconv"
	"strings"
)

// place is where a file is, whatever its name.
type place struct {
	disk string // The number of the file system, "253:4", or the server of one that is on another machine.
	path string // From the top of that.
}

// in reports whether a place is another one, or below it.
func (p place) in(top place) bool {
	return p.disk == top.disk && below(p.path, top.path)
}

// below reports whether a path is another one, or in that folder.
func below(p, top string) bool {
	return p == top || top == "/" || strings.HasPrefix(p, top+"/")
}

// mount is a line of a mountinfo file.
type mount struct {
	id, parent int
	place             // What is mounted.
	at         string // Where, by the name that it has from the top of its space.
	kind       string
	options    string // Those of the file system itself.
}

// space is what a process has mounted: the names that it sees files by.
type space []mount

// parse reads a mountinfo file: "36 35 98:0 /mnt1 /mnt2 rw,noatime master:1 - ext3
// /dev/root rw,errors=continue". Before the dash there are any number of tags.
func parse(text string) (space, error) {
	var all space
	for line := range strings.Lines(text) {
		first, second, ok := strings.Cut(strings.TrimRight(line, "\n"), " - ")
		f, g := strings.Fields(first), strings.Fields(second)
		if !ok || len(f) < 6 || len(g) < 2 {
			return nil, fmt.Errorf("cannot read the mount %q", line)
		}
		id, err := strconv.Atoi(f[0])
		parent, err2 := strconv.Atoi(f[1])
		if err != nil || err2 != nil {
			return nil, fmt.Errorf("cannot read the mount %q", line)
		}
		m := mount{id: id, parent: parent, place: place{f[2], plain(f[3])}, at: plain(f[4]), kind: g[0], options: plain(g[len(g)-1])}
		if m.kind == "nfs" || m.kind == "nfs4" {
			// What is mounted of an NFS always looks like all of it, but in the name of its
			// source: "mn1:/install/netboot".
			if server, dir, ok := strings.Cut(plain(g[1]), ":/"); ok {
				// The same server can have several names, and one address.
				for o := range strings.SplitSeq(m.options, ",") {
					if address, ok := strings.CutPrefix(o, "addr="); ok {
						server = address
					}
				}
				m.place = place{server, path.Clean("/" + dir)}
			}
		}
		all = append(all, m)
	}
	return all, nil
}

// plain undoes how the system writes a space, a tab, a line end and a backslash there.
func plain(s string) string {
	if !strings.Contains(s, `\`) {
		return s
	}
	return strings.NewReplacer(`\040`, " ", `\011`, "\t", `\012`, "\n", `\134`, `\`).Replace(s)
}

// find returns where a path leads to that has no links in it. It is false for one that
// is nowhere in this space.
func (s space) find(name string) (place, bool) {
	var on *mount
	for i := range s {
		// Of several at the same point the last one is on top.
		if m := &s[i]; below(name, m.at) && (on == nil || len(m.at) >= len(on.at)) {
			on = m
		}
	}
	if on == nil {
		return place{}, false
	}
	return on.under(name), true
}

// under is the place of a path that is on this mount.
func (m *mount) under(name string) place {
	return place{m.disk, path.Join(m.path, strings.TrimPrefix(name, m.at))}
}

// point is the place that a mount lies on: that of the folder which it hides.
func (s space) point(m mount) (place, bool) {
	for i := range s {
		if s[i].id == m.parent && s[i].id != m.id && below(m.at, s[i].at) {
			return s[i].under(m.at), true
		}
	}
	return place{}, false
}

// layers are the folders that an overlay is made of, by the names that they had for
// whoever mounted it.
func (m *mount) layers() []string {
	if m.kind != "overlay" {
		return nil
	}
	var all []string
	for o := range strings.SplitSeq(m.options, ",") {
		key, value, _ := strings.Cut(o, "=")
		switch key {
		case "lowerdir", "lowerdir+", "datadir+", "upperdir", "workdir":
			all = append(all, strings.FieldsFunc(value, func(r rune) bool { return r == ':' })...)
		}
	}
	return all
}
