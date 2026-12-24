package xcat

import (
	"cmp"
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/kanggu12/xcat-tower/internal/core/cluster"
	"github.com/kanggu12/xcat-tower/internal/core/fact"
	"github.com/kanggu12/xcat-tower/internal/core/reason"
)

// Servers are the other machines that a node is started and reached by. here tells of a name
// whether it is this machine.
func Servers(n cluster.Node, site map[string]string, here func(string) bool) []string {
	mine := func(s string) bool { return s == site["master"] || here(s) }
	if all := slices.DeleteFunc(n.Servers(), mine); len(all) > 0 {
		return all
	}
	if s := n.TFTPServer; s != "" && s != "<xcatmaster>" && !mine(s) { // xCAT writes that word itself.
		return []string{s}
	}
	return nil
}

// Load is an osimage as nodes load it from a service node.
type Load struct {
	cluster.Image
	Packed Packed // As it is on this machine.
	TFTP   string // The folder that has the kernels. "": the one of this machine has them, and they are not looked at.
}

// Errand is what is to be looked at on a service node.
type Errand struct {
	Server string
	TFTP   map[string][]cluster.Node // The nodes that have boot files there, by the folder these are in.
	Images []Load
}

// Served is what a service node has for the nodes that load from it.
type Served struct {
	Why   error              // Why nothing of it is known.
	Boots map[string]Boot    // By node.
	Loads map[LoadedBy]error // As Loads, and also a Reason of ServerLacks.
}

// LoadedBy is an osimage, and the folder that has its kernel.
type LoadedBy struct{ TFTP, Image string }

const (
	// serving is how long a service node may take to say what it has. Kernels can have to be
	// compared, from a disk.
	serving = time.Minute
	// some is how many boot files are asked for in one line. A line has its limits.
	some = 1000
)

// look is a line of shell that has a service node say what it has. Each part has a mark
// before it, and only an answer with the last mark is whole. $1 of boot is a folder, and the
// rest are the names of files. image is given the folder of an osimage, that with the kernels
// that nodes load, the packed file, and the names of the kernel and the initrd.
//
// One of two files that is newer and as large was copied from the other. NFS can tell the
// size of a file as it was a minute ago, unless that is opened.
const look = `boot() { d=$1; shift; for n; do if [ -e "$d/$n" ]; then echo "xt-boot $n $(stat -L -c %Y "$d/$n")"; head -c 65536 "$d/$n" || echo "xt-bad"; echo; else echo "xt-none $n"; fi; done; }
is() { stat -L -c '%s %Y' "$1" 2>/dev/null; }
image() { d=$1 t=$2; [ -z "$3" ] || { (: <"$d/$3"); echo "xt-file $(is "$d/$3")"; } 2>/dev/null; shift 3
for n; do if [ ! -e "$t/$n" ]; then s=gone; elif [ ! -e "$d/$n" ]; then s=alone
elif [ "$(stat -L -c %s "$d/$n")" = "$(stat -L -c %s "$t/$n")" ] && { [ "$t/$n" -nt "$d/$n" ] || cmp -s "$d/$n" "$t/$n"; }; then s=same; else s=other; fi
echo "xt-copy $s $(is "$d/$n")"; done; }
`

// Served looks at what a service node has.
func (x *XCAT) Served(ctx context.Context, e Errand) Served {
	all := Served{Boots: map[string]Boot{}, Loads: map[LoadedBy]error{}}
	type file struct{ dir, name string }
	var files []file
	for tftp, nodes := range e.TFTP {
		for _, n := range nodes {
			dir, err := bootDir(n)
			if err != nil {
				all.Boots[n.Name] = Boot{Image: fact.Unknown[string](err)}
				continue
			}
			files = append(files, file{filepath.Join(tftp, dir), n.Name})
		}
	}
	slices.SortFunc(files, func(a, b file) int { return cmp.Or(cmp.Compare(a.dir, b.dir), cmp.Compare(a.name, b.name)) })
	images := e.Images
	for first := true; first || len(files) > 0; first = false { // Once also when there is no file, to know that it answers.
		var line strings.Builder
		line.WriteString(look)
		part := files[:min(some, len(files))]
		files = files[len(part):]
		for i, f := range part {
			if i == 0 || part[i-1].dir != f.dir {
				line.WriteString("\nboot " + Quote(f.dir))
			}
			line.WriteString(" " + Quote(f.name))
		}
		for n, i := range images {
			packed := ""
			if i.Packed.File != "" {
				packed = filepath.Base(i.Packed.File)
			}
			line.WriteString("\necho xt-image " + strconv.Itoa(n) + "; image " + Quote(i.RootImgDir) + " " + Quote(copies(i.TFTP, i.Name)) + " " + Quote(packed))
			if i.TFTP != "" {
				for _, name := range loaded(i.Image) {
					line.WriteString(" " + Quote(name))
				}
			}
		}
		line.WriteString("\necho xt-end")
		limit := strconv.Itoa(int(serving.Seconds()))
		said, silent := x.dsh(ctx, []string{e.Server}, "timeout "+limit+" sh -c "+Quote(line.String()), serving+10*time.Second)
		lines := said[e.Server]
		switch {
		case len(lines) == 0:
			return Served{Why: silent(e.Server)}
		case lines[len(lines)-1] != "xt-end":
			return Served{Why: reason.New(reason.CutShort, "")}
		}
		all.read(e.Server, lines, images)
		images = nil // They are asked for once.
	}
	return all
}

// copies is the folder with the kernel and the initrd of an osimage that nodes load.
func copies(tftp, image string) string { return filepath.Join(tftp, "xcat", "osimage", image) }

// stamp is what tells one state of a file from another on two machines: its size, and when
// it was written, to the second. rsync keeps both.
type stamp struct{ size, at int64 }

func stampOf(words []string) (stamp, bool) {
	if len(words) != 2 {
		return stamp{}, false
	}
	size, err := strconv.ParseInt(words[0], 10, 64)
	at, err2 := strconv.ParseInt(words[1], 10, 64)
	return stamp{size, at}, err == nil && err2 == nil
}

// here is that of a file of this machine.
func here(path string) (stamp, error) {
	st, err := os.Stat(path)
	if err != nil {
		return stamp{}, err
	}
	return stamp{st.Size(), st.ModTime().Unix()}, nil
}

// read puts what a service node has said to what is known already.
func (s *Served) read(server string, lines []string, images []Load) {
	var text []string
	node, at := "", time.Time{}
	flush := func() { // The boot file that has come to its end.
		if node != "" {
			s.Boots[node] = bootOf([]byte(strings.Join(text, "\n")), at)
		}
		node, text = "", nil
	}
	var now *Load
	loads := map[int]int{} // How many kernels and initrds of an image were told of already.
	n := 0
	for _, l := range lines {
		mark, ok := strings.CutPrefix(l, "xt-")
		if !ok {
			text = append(text, l)
			continue
		}
		f := strings.Fields(mark)
		if f[0] == "bad" { // It is there and cannot be read.
			s.Boots[node] = Boot{Image: fact.Unknown[string](reason.New(reason.BootUnread, server+":"+node))}
			node, text = "", nil
			continue
		}
		flush()
		switch f[0] {
		case "none":
			s.Boots[f[1]] = Boot{Image: fact.None[string]()}
		case "boot":
			if node = f[1]; len(f) > 2 {
				seconds, _ := strconv.ParseInt(f[2], 10, 64)
				at = time.Unix(seconds, 0)
			}
		case "image":
			n, _ = strconv.Atoi(f[1])
			now = &images[n]
			s.Loads[LoadedBy{now.TFTP, now.Name}] = nil
		case "file", "copy":
			name, state := "", ""
			if f[0] == "file" {
				name, f = filepath.Base(now.Packed.File), f[1:]
			} else {
				name, state, f = loaded(now.Image)[loads[n]], f[1], f[2:]
				loads[n]++
			}
			if k := (LoadedBy{now.TFTP, now.Name}); s.Loads[k] == nil { // The first thing that is wrong says it.
				there, ok := stampOf(f)
				s.Loads[k] = now.compare(server, name, state, there, ok)
			}
		}
	}
	flush()
}

// compare returns what is wrong with a file of an osimage on a service node. state is empty
// for the packed one, which nodes load from the folder of the image itself, and else what
// their copy of a kernel or an initrd is like there.
func (l *Load) compare(server, name, state string, there stamp, is bool) error {
	made, err := here(filepath.Join(l.RootImgDir, name))
	if err != nil {
		return loadErr(err, l.Image)
	}
	packed := l.Packed.At
	again := state != "" && !packed.IsZero() && made.at > packed.Unix() // Made again, and not packed yet.
	switch {
	case !is || there != made && !again:
		return reason.New(reason.ServerLacks, server)
	case state == "gone":
		return reason.New(reason.NoKernel, l.Name)
	case state == "other":
		return reason.New(reason.OldKernel, l.Name)
	case again && there == made:
		return reason.New(reason.NewKernel, l.Name)
	}
	return nil // The same, or the one from before, which was packed.
}

// Best is what a node gets that can be started by any of some service nodes: those that are
// silent start nobody, and of the others the first that would give it something else than
// what it is assigned. why has it when not one of them has said anything.
func Best(name, assigned string, by LoadedBy, all []Served, servers []string) (b Boot, loads, why error) {
	found := false
	for _, s := range all {
		if s.Why != nil {
			continue
		}
		boot, load := s.Boots[name], s.Loads[by]
		if !found || !fact.Is(boot.Image, assigned) || load != nil {
			b, loads = boot, load
		}
		if found = true; !fact.Is(boot.Image, assigned) || load != nil {
			return b, loads, nil
		}
	}
	if !found {
		return Boot{}, nil, reason.New(reason.ServerSilent, strings.Join(servers, ", "))
	}
	return b, loads, nil
}

// Gone reports whether a machine cannot be reached at all, by what ssh has said about it.
// One that only does not let us in may still do its work.
func Gone(err error) bool {
	var r *reason.Reason
	if !errors.As(err, &r) || r.Code != reason.SSH {
		return false
	}
	return slices.ContainsFunc([]string{"timed out", "No route to host", "unreachable", "Host is down"}, func(s string) bool { return strings.Contains(r.About, s) })
}

// Loaded reads what a comparison of the kernels says: whether nodes get what belongs
// together.
func Loaded(err error) fact.Of[bool] {
	var r *reason.Reason
	switch {
	case err == nil:
		return fact.Some(true)
	case errors.As(err, &r) && slices.Contains([]string{reason.OldKernel, reason.NewKernel, reason.NoKernel, reason.ServerLacks}, r.Code):
		return fact.Some(false)
	}
	return fact.Unknown[bool](err)
}
