package boot

import (
	"regexp"
	"slices"
	"strings"
)

// Rule finds lines on a console that say why a node does not start.
type Rule struct {
	Match *regexp.Regexp
	Says  string // What such a line means, with $1 for a part of it. "": the line says it itself.
}

// known are the lines of what every node starts with: PXE and iPXE, GRUB, the kernel, dracut
// and systemd. What the firmware of a maker writes is for the rules of the site.
var known = Rule{Match: regexp.MustCompile(strings.Join([]string{
	`PXE-[EM][0-9A-F]{2}`, `No bootable device`, `No boot device`, `https?://ipxe\.org/(?:err/)?[0-9a-f]{6,}`,
	`error: (?:file .* not found|unknown filesystem|no such device|you need to load the kernel first|invalid magic number|out of memory)`,
	`Kernel panic - not syncing`, `Unable to mount root fs`, `Initramfs unpacking failed`, `BUG: (?:unable to handle|soft lockup)`,
	`mce: \[Hardware Error\]`, `Out of memory: Killed process`, `blocked for more than \d+ seconds`,
	`dracut.*(?:FATAL|Refusing to continue)`, `curl: \(\d+\)`, `wget: (?:server returned|can't|unable)`, `initqueue timeout`,
	`No space left on device`, `Failed to execute /sbin/init`, `Failed to execute fallback shell`, // An image that is too large for the memory of a node ends so.
	`You are in (?:emergency|rescue) mode`, `[Ee]ntering emergency mode`, `Give root password for maintenance`,
}, "|"))}

// started is the first line of a kernel. A console goes on from one start to the next.
var started = regexp.MustCompile(`\] Linux version \d|^Linux version \d`)

// most is how many of the lines that rules find are kept. The first ones say why: what
// comes after them follows from them.
const most = 5

// Heard is a line that a rule has found.
type Heard struct {
	Line string `json:"line"`
	Says string `json:"says,omitempty"`
}

// Find has the rules of a site, and the known ones after them, find what the lines of a
// console say about the last start on it. kernel says whether that has come as far as a
// kernel: what one has written is from the start before, otherwise.
func Find(lines []string, rules []Rule, kernel bool) []Heard {
	for i, l := range slices.Backward(lines) {
		if started.MatchString(l) {
			lines = lines[i:]
			break
		}
	}
	var all []Heard
	for _, l := range lines {
		// The kernel says at the end once more what it was.
		if strings.Contains(l, "---[ end ") || !kernel && stamp.MatchString(l) {
			continue
		}
		for _, r := range append(slices.Clone(rules), known) {
			m := r.Match.FindStringSubmatchIndex(l)
			if m == nil {
				continue
			}
			h := Heard{Line: strings.TrimSpace(l), Says: string(r.Match.ExpandString(nil, r.Says, l, m))}
			// The same again but for the time that a kernel has before it.
			if len(all) < most && !slices.ContainsFunc(all, func(o Heard) bool { return bare(o.Line) == bare(h.Line) }) {
				all = append(all, h)
			}
			break
		}
	}
	return all
}

var (
	stamp  = regexp.MustCompile(`^\[\s*\d+\.\d+\]\s*`)
	number = regexp.MustCompile(`\[\d+\]`)
)

// bare is a line without its time and without the numbers of processes.
func bare(l string) string { return number.ReplaceAllString(stamp.ReplaceAllString(l, ""), "") }
