package xcat

import (
	"context"
	"errors"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/kanggu12/xcat-tower/internal/core/image"
	"github.com/kanggu12/xcat-tower/internal/core/reason"
	"github.com/kanggu12/xcat-tower/internal/core/spare"
)

// every is a line of shell that has a service node say all of its boot files. all is given a
// folder and some below it. What is larger than any boot file is left out when it is a
// program, and else nobody knows what it says. Right in the folder there are other things, too.
const every = `all() { t=$1; shift; for d; do for f in "$t/$d"/*; do [ -f "$f" ] || continue
case $d/${f##*/} in ./yaboot.conf-*|./[0-9A-F][0-9A-F][0-9A-F][0-9A-F][0-9A-F][0-9A-F][0-9A-F][0-9A-F]) ;; ./*) continue ;; esac
if [ "$(stat -L -c %s "$f")" -gt 65536 ]; then [ "$(head -c 4096 "$f" | tr -d '\000' | wc -c)" -lt 4096 ] || echo "xt-large $f"; continue; fi
echo "xt-boot $d/${f##*/}"; cat "$f" || echo xt-bad; echo; done; done; }
`

// BootsOf reads the boot files of a service node, as BootFiles does those of this machine.
func (x *XCAT) BootsOf(ctx context.Context, server string, tftp []string, nodes map[string]bool) ([]spare.Boot, error) {
	line := every
	for i, t := range tftp {
		line += "echo xt-in " + strconv.Itoa(i) + "; all " + Quote(t) + " . " + strings.Join(bootDirs, " ") + "\n"
	}
	lines, err := x.tell(ctx, server, line+"echo xt-end", serving)
	if err != nil {
		return nil, err
	}
	var all []spare.Boot
	var text []string
	at, name := "", ""
	flush := func() {
		if dir, file := filepath.Split(name); name != "" {
			all = append(all, spare.Boot{Path: server + ":" + filepath.Join(at, name), Text: strings.Join(text, "\n"), Stale: stale(filepath.Clean(dir), file, nodes)})
		}
		name, text = "", nil
	}
	for _, l := range lines {
		mark, ok := strings.CutPrefix(l, "xt-")
		if !ok {
			text = append(text, l)
			continue
		}
		word, rest, _ := strings.Cut(mark, " ")
		switch word {
		case "bad":
			return nil, reason.New(reason.BootUnread, server+":"+filepath.Join(at, name))
		case "large":
			return nil, reason.New(reason.BootUnread, server+":"+rest)
		}
		if flush(); word == "boot" {
			name = rest
		} else if word == "in" {
			n, err := strconv.Atoi(rest)
			if err != nil || n >= len(tftp) {
				return nil, reason.New(reason.CutShort, "")
			}
			at = tftp[n]
		}
	}
	return all, nil
}

// tell runs a script on a service node, and returns what it has said. It has to end with
// "xt-end": without that it was cut short.
func (x *XCAT) tell(ctx context.Context, server, script string, limit time.Duration) ([]string, error) {
	said, silent := x.dsh(ctx, []string{server}, "timeout "+strconv.Itoa(int(limit.Seconds()))+" sh -c "+Quote(script), limit+10*time.Second)
	lines := said[server]
	switch {
	case len(lines) == 0:
		return nil, silent(server)
	case lines[len(lines)-1] != "xt-end":
		return nil, reason.New(reason.CutShort, "")
	}
	return lines, nil
}

// drop is a line of shell that deletes some files right in a folder, and the folder when
// nothing else is in it. A folder that is a link to another one was made by somebody.
const drop = `drop() { d=$1; shift; if [ -L "$d" ]; then echo "xt-left $d"; return; fi; [ -d "$d" ] || return 0
for n; do if [ -f "$d/$n" ] || [ -L "$d/$n" ]; then rm -f -- "$d/$n"; fi; done
rmdir -- "$d" 2>/dev/null || for f in "$d"/* "$d"/.[!.]*; do if [ -e "$f" ] || [ -L "$f" ]; then echo "xt-left $f"; fi; done; }
`

// Unload deletes the copies of an osimage from a service node: files that nodes load, by
// their names, and folders that are empty then. It returns what else is there. folder is that
// of the osimage, or "" when the service nodes have the one of this machine.
func (x *XCAT) Unload(ctx context.Context, server, name, folder string, tftp []string) ([]string, error) {
	// Paths come from what is on record. Whatever is wrong with that must not get to rm.
	for i, dir := range append(slices.Clone(tftp), folder) {
		if dir == "" && i == len(tftp) { // Only the folder of the osimage may be left out.
			continue
		}
		if !filepath.IsAbs(dir) || filepath.Clean(dir) != dir || dir == "/" {
			return nil, errors.New("not a folder of an image: " + dir)
		}
	}
	// A plain one can still have a "/", or lead up with "..".
	if !image.Plain(name) || strings.Contains(name, "/") || name[0] == '.' {
		return nil, errors.New("not a name of an image: " + name)
	}
	kernels := []string{"kernel", "initrd-stateless.gz", "initrd-statelite.gz"}
	var line strings.Builder
	line.WriteString(drop)
	call := func(dir string, names []string) {
		line.WriteString("drop " + Quote(dir))
		for _, n := range names {
			for _, end := range beside {
				line.WriteString(" " + n + end)
			}
		}
		line.WriteString("\n")
	}
	if folder != "" {
		call(folder, slices.Concat(kernels, image.PackedAs, []string{image.Statelite}))
	}
	for _, t := range tftp {
		call(copies(t, name), kernels)
	}
	lines, err := x.tell(ctx, server, line.String()+"echo xt-end", serving)
	if err != nil {
		return nil, err
	}
	var left []string
	for _, l := range lines {
		if path, ok := strings.CutPrefix(l, "xt-left "); ok {
			left = append(left, path)
		}
	}
	return left, nil
}
