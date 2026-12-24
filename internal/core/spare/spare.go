// Package spare decides which images nobody needs, from what is known about them. It
// neither reads nor deletes anything.
//
// It is built so that a mistake keeps an image: what is not known is never taken for
// "nobody uses it".
package spare

import (
	"path"
	"regexp"
	"slices"
	"strings"

	"github.com/kanggu12/xcat-tower/internal/core/cluster"
	"github.com/kanggu12/xcat-tower/internal/core/fact"
	"github.com/kanggu12/xcat-tower/internal/core/reason"
	"github.com/kanggu12/xcat-tower/internal/core/state"
)

// Image is one that somebody wants to be deleted.
type Image struct {
	cluster.Image
	Folder string // Where its files are.
	ID     string // The number of what is packed, or "" where it is not known.
}

// Uses is everything that can have an image in use.
type Uses struct {
	Given []Given
	Boots []Boot
	Nodes []Node
	Tasks []Task
	Ways  []Way
}

// Ignore is what somebody has said that it keeps nothing.
type Ignore struct {
	Stale bool // Boot files of nodes that are gone.
	Ways  bool // What nodes could go back to.
}

// Given is something that names an image for nodes: a node with all that its groups
// give it, or a line of one of xCAT's tables.
type Given struct {
	To      string // The node or the group.
	Image   string // The osimage. In older setups "netboot" or "statelite", and the next three say which.
	OS      string
	Arch    string
	Profile string
	Words   string // The rest of a line that can have a name or a folder in it.
	Table   bool   // It is a line of a table that nodes are seldom given an image by.
	Pattern bool   // xCAT works the name out from that of a node, and there is no node to ask for.
}

// Boot is a file that tells nodes what to load.
type Boot struct {
	Path  string
	Stale bool // It is named after a node that xCAT does not have.
	Text  string
}

// Node is one that can run an image.
type Node struct {
	Name    string
	Running fact.Of[state.Running]
	Power   fact.Of[bool]
	Away    bool // Its root is on a server that is not this machine, so its folder says nothing here.
}

// Task is work that is going on.
type Task struct {
	ID     string
	Images []string // Those that it makes, changes or copies.
}

// Way is the way back of a node: what it ran before it was last given another image.
type Way struct {
	Node  string
	Task  string // The one that gave it the other image.
	Image string
}

// In reports whether a path is a folder or something in it, whatever links lead there.
// A path that does not begin with / is one below the folder that xCAT has everything in.
type In func(path, folder string) (bool, error)

// Unknown returns why nothing at all can be deleted: for something in it, it is not
// known which image it needs. without are nodes that somebody has vouched for. It only
// counts for those that say nothing.
func (u *Uses) Unknown(without map[string]bool) error {
	for _, g := range u.Given {
		if g.Pattern {
			return reason.New(reason.Pattern, g.To)
		}
	}
	if len(u.Nodes) == 0 { // An empty xCAT looks the same as one that was read badly.
		return reason.New(reason.NoNodes, "")
	}
	var silent []string
	for _, n := range u.Nodes {
		if !n.settled() && !without[n.Name] {
			silent = append(silent, n.Name)
		}
	}
	if len(silent) > 0 {
		return reason.New(reason.NodesUnseen, strings.Join(silent, ","))
	}
	return nil
}

// settled reports whether it is known what the node runs, if anything.
func (n Node) settled() bool {
	r, ok := n.Running.Get()
	if !ok {
		return fact.Is(n.Power, false)
	}
	return r.Disk || !n.Away && (r.Image != "" || r.ID != "" || r.Root.Folder != "")
}

// Of returns what has an image in use, the first that is found, or nil. An error means
// that it cannot be told.
func (u *Uses) Of(i Image, not Ignore, in In) (use, err error) {
	to, err := u.given(i, in)
	if err != nil || len(to) > 0 {
		return used(reason.GivenTo, to), err
	}
	for _, b := range u.Boots {
		if b.Stale && not.Stale {
			continue
		}
		if yes, err := b.starts(i, in); err != nil || yes {
			return used(reason.InBootFile, []string{b.Path}), err
		}
	}
	var on []string
	for _, n := range u.Nodes {
		yes, err := n.runs(i, in)
		if err != nil {
			return nil, err
		}
		if yes {
			on = append(on, n.Name)
		}
	}
	if len(on) > 0 {
		return used(reason.RunsOn, on), nil
	}
	for _, t := range u.Tasks {
		if slices.Contains(t.Images, i.Name) {
			return used(reason.InTask, []string{t.ID}), nil
		}
	}
	if not.Ways {
		return nil, nil
	}
	var tasks []string
	for _, w := range u.Ways {
		if w.Image == i.Name && !slices.Contains(tasks, w.Task) {
			tasks = append(tasks, w.Task)
		}
	}
	return used(reason.WayBack, tasks), nil
}

func used(code string, by []string) error {
	if len(by) == 0 {
		return nil
	}
	return reason.New(code, strings.Join(by, ","))
}

// given are the nodes and groups that an image is assigned to.
func (u *Uses) given(i Image, in In) ([]string, error) {
	var to, tables []string
	for _, g := range u.Given {
		yes, err := Boot{Text: g.Words}.starts(i, in)
		if err != nil {
			return nil, err
		}
		yes = yes || strings.EqualFold(g.Image, i.Name) // Some databases do not tell them apart.
		if g.Image == "netboot" || g.Image == "statelite" {
			same := func(a, b string) bool { return a == "" || a == b } // What is not set comes from elsewhere.
			yes = yes || same(g.OS, i.OS) && same(g.Arch, i.Arch) && same(g.Profile, i.Profile)
			if !yes && g.OS != "" && g.Arch != "" && g.Profile != "" {
				if yes, err = in(path.Join("netboot", g.OS, g.Arch, g.Profile), i.Folder); err != nil {
					return nil, err
				}
			}
		}
		switch {
		case !yes || slices.Contains(to, g.To):
		case g.Table:
			tables = append(tables, g.To)
		default:
			to = append(to, g.To)
		}
	}
	if len(to) == 0 { // They mostly say again what a node has.
		return tables, nil
	}
	return to, nil
}

// older finds the folder of an image in the form from before osimages had names. nodeset
// copied its kernel to there.
var older = regexp.MustCompile(`xcat/(netboot/[^/\s]+/[^/\s]+/[^/\s]+)/`)

// starts reports whether a boot file has anything to do with an image. It does not
// have to be understood for that: the name anywhere in it is enough.
func (b Boot) starts(i Image, in In) (bool, error) {
	if word(b.Text, i.Name) {
		return true, nil
	}
	var folders []string
	for line := range strings.Lines(b.Text) {
		if f := state.RootOf(strings.ReplaceAll(line, `"`, " ")).Folder; f != "" {
			folders = append(folders, f)
		}
	}
	for _, m := range older.FindAllStringSubmatch(b.Text, -1) {
		folders = append(folders, m[1])
	}
	for _, f := range folders {
		if yes, err := in(f, i.Folder); err != nil || yes {
			return yes, err
		}
	}
	return false, nil
}

// runs reports whether a node runs an image.
func (n Node) runs(i Image, in In) (bool, error) {
	r, ok := n.Running.Get()
	if !ok || r.Disk {
		return false, nil
	}
	if r.Image == i.Name || r.ID != "" && r.ID == i.ID {
		return true, nil
	}
	if r.Root.Folder == "" || n.Away {
		return false, nil
	}
	return in(r.Root.Folder, i.Folder)
}

// word reports whether a text has a name in it that is not a part of a longer one. Capital
// letters are taken for small ones.
func word(text, name string) bool {
	text, name = strings.ToLower(text), strings.ToLower(name)
	part := func(c byte) bool {
		return c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || c == '.' || c == '_' || c == '-'
	}
	for from := 0; ; {
		at := strings.Index(text[from:], name)
		if at < 0 || name == "" {
			return false
		}
		at += from
		end := at + len(name)
		if (at == 0 || !part(text[at-1])) && (end == len(text) || !part(text[end])) {
			return true
		}
		from = at + 1
	}
}
