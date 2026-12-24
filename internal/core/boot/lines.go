package boot

import (
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/kanggu12/xcat-tower/internal/core/reason"
	"github.com/kanggu12/xcat-tower/internal/core/visible"
)

// Reader takes the lines of the logs, in any order, and keeps those that are about some
// nodes.
type Reader struct {
	now   time.Time
	names map[string]string // Of a node, by any of its names in a log.
	found map[string][]Event
	seen  map[heard]struct{}
}

// heard is a thing that a log has about a node.
type heard struct {
	node string
	at   int64 // Its time in seconds: the same one can be of two zones.
	step Step
	what string
	bad  string
	ends bool
}

// NewReader is for these nodes. now is when the logs are read: most of them do not say
// of which year a line is.
func NewReader(nodes []Who, now time.Time) *Reader {
	r := &Reader{now: now, names: map[string]string{}, found: map[string][]Event{}, seen: map[heard]struct{}{}}
	for _, n := range nodes {
		for _, name := range slices.Concat([]string{n.Name}, n.MACs, n.IPs) {
			r.names[name] = n.Name
		}
	}
	return r
}

// In has the lines that follow come from a machine of another time zone. Most logs do not
// say of which zone they are.
func (r *Reader) In(zone *time.Location) { r.now = r.now.In(zone) }

// Events is what was found about a node.
func (r *Reader) Events(node string) []Event { return r.found[node] }

func (r *Reader) add(name string, e Event) {
	node, ok := r.names[name]
	if !ok {
		return
	}
	e.What = visible.Text(e.What) // A node can write anything into a log.
	// xCAT's own lines are in two logs.
	h := heard{node, e.At.Unix(), e.Step, e.What, e.Bad, e.ends}
	if _, ok := r.seen[h]; !ok {
		r.seen[h] = struct{}{}
		r.found[node] = append(r.found[node], e)
	}
}

// When reads the time of a line of a log, and returns the rest of the line. It is zero
// for a line that has none.
func (r *Reader) When(line string) (time.Time, string) {
	if len(line) > 16 && line[3] == ' ' && line[6] == ' ' && line[15] == ' ' { // "Dec 24 20:54:51 mn01 ..."
		at, err := time.ParseInLocation(time.Stamp, line[:15], r.now.Location())
		if err != nil {
			return time.Time{}, line
		}
		at = time.Date(r.now.Year(), at.Month(), at.Day(), at.Hour(), at.Minute(), at.Second(), 0, r.now.Location())
		if at.After(r.now.Add(24 * time.Hour)) { // It is from before New Year.
			at = at.AddDate(-1, 0, 0)
		}
		return at, line[16:]
	}
	if first, rest, ok := strings.Cut(line, " "); ok && len(first) >= 19 && first[4] == '-' && first[10] == 'T' {
		if at, err := time.Parse(time.RFC3339Nano, first); err == nil {
			return at.Truncate(time.Second), rest
		}
	}
	if len(line) > 23 && line[4] == '-' && line[10] == ' ' { // Kea's own log.
		if at, err := time.ParseInLocation("2006-01-02 15:04:05.000", line[:23], r.now.Location()); err == nil {
			return at.Truncate(time.Second), "- kea-dhcp4: " + strings.TrimSpace(line[23:])
		}
	}
	if m := access.FindStringSubmatch(line); m != nil {
		if at, err := time.Parse("02/Jan/2006:15:04:05 -0700", m[2]); err == nil {
			return at, line
		}
	}
	return time.Time{}, line
}

var (
	// Apache writes the name of the host before it where it has several.
	access = regexp.MustCompile(`^(?:\S+:\d+ )?(\S+) \S+ \S+ \[([^\]]+)\] "(?:GET|HEAD) (\S+)[^"]*" (\d{3}) (\d+|-)`)

	mac      = `((?:[0-9a-fA-F]{2}:){5}[0-9a-fA-F]{2})`
	discover = regexp.MustCompile(`^(?:DHCPDISCOVER|BOOTREQUEST) from ` + mac + `(?: \([^)]*\))? via [^:\s]+(?::\s*(.*))?$`)
	refuses  = regexp.MustCompile(`^DHCPREQUEST for \S+(?: \([^)]*\))? from ` + mac + `(?: \([^)]*\))? via [^:\s]+:\s*(.+)$`)
	offers   = regexp.MustCompile(`^DHCPOFFER on (\S+) to ` + mac)
	gives    = regexp.MustCompile(`^(?:DHCPACK on|BOOTREPLY (?:for|on)) (\S+) to (?:\S+ \()?` + mac)
	kea      = regexp.MustCompile(`(DHCP4_[A-Z0-9_]+|ALLOC_ENGINE_V4_[A-Z0-9_]+) \[[^\]]*?` + mac + `[^\]]*\][^:]*(?:: (?:lease )?(\S+))?`)

	asked = regexp.MustCompile(`^RRQ from (\S+) filename (\S+)`)

	status   = regexp.MustCompile(`xcat\.updatestatus - (.+): changing status=(\S+)`)
	scripts  = regexp.MustCompile(`(?i)\bpost(?:boot)?script (?:start\.*:|end\.*:)?\s*(\S+)(?:.*?)(?: return with (\d+)| does NOT exist\.?)?\s*$`)
	starting = regexp.MustCompile(`(?i)\bRunning post(?:boot)?script:\s*(\S+)`)
	severity = regexp.MustCompile(`^(EMERG|ALERT|CRIT|ERR|ERROR|WARNING|NOTICE|INFO|DEBUG)\s+`)
)

// Line takes one line of any of the logs.
func (r *Reader) Line(line string) {
	// Most lines are about something else, and there can be millions.
	if strings.Contains(line, " HTTP/") {
		if m := access.FindStringSubmatchIndex(line); m != nil && r.names[line[m[2]:m[3]]] != "" {
			if at, _ := r.When(line); !at.IsZero() {
				r.web(at, access.FindStringSubmatch(line))
			}
		}
		return
	}
	if !strings.Contains(line, "DHCP") && !strings.Contains(line, "BOOTRE") && !strings.Contains(line, "tftpd") && !strings.Contains(line, "xcat.") {
		return
	}
	at, rest := r.When(line)
	if at.IsZero() {
		return
	}
	host, rest, _ := strings.Cut(rest, " ")
	tag, text, _ := strings.Cut(rest, " ")
	tag = strings.TrimSuffix(tag, ":")
	program, _, _ := strings.Cut(tag, "[")
	text = strings.TrimSpace(text)
	bad := false
	if m := severity.FindString(text); m != "" { // xCAT's own logs have it before the text.
		text, bad = text[len(m):], strings.HasPrefix(m, "E") || strings.HasPrefix(m, "CRIT") || strings.HasPrefix(m, "ALERT")
	}
	switch {
	case program == "dhcpd", strings.HasPrefix(program, "kea-dhcp4"):
		r.dhcp(at, text)
	case strings.HasSuffix(program, "tftpd"):
		if m := asked.FindStringSubmatch(text); m != nil {
			if step := stepOf(m[2]); step != Nowhere {
				r.add(m[1], Event{At: at, Step: step, What: m[2]})
			}
		}
	case program == "xcat":
		m := status.FindStringSubmatch(text)
		if m == nil {
			return
		}
		step, code := Nowhere, ""
		switch m[2] {
		case "powering-on", "powering-off":
			step = On
		case "netbooting":
			step = System
		case "postbooting":
			step = Services
		case "booted":
			step = Done
		case "failed":
			step, code = Done, reason.BootFailed
		}
		if step != Nowhere {
			for n := range strings.FieldsFuncSeq(m[1], func(c rune) bool { return c == ' ' || c == ',' }) {
				r.add(n, Event{At: at, Step: step, Bad: code})
			}
		}
	case strings.HasPrefix(program, "xcat."):
		short, _, _ := strings.Cut(host, ".")
		if _, ok := r.names[host]; ok { // An address has points too.
			short = host
		}
		r.node(short, at, text, bad)
	}
}

func (r *Reader) dhcp(at time.Time, text string) {
	if m := discover.FindStringSubmatch(text); m != nil {
		r.add(strings.ToLower(m[1]), Event{At: at, Step: Asks, What: m[2]})
	} else if m := refuses.FindStringSubmatch(text); m != nil {
		r.add(strings.ToLower(m[1]), Event{At: at, Step: Asks, What: m[2]})
	} else if m := offers.FindStringSubmatch(text); m != nil {
		r.add(strings.ToLower(m[2]), Event{At: at, Step: Asks, What: m[1], offer: true})
	} else if m := gives.FindStringSubmatch(text); m != nil {
		r.add(strings.ToLower(m[2]), Event{At: at, Step: Address, What: m[1]})
	} else if m := kea.FindStringSubmatch(text); m != nil {
		e := Event{At: at, Step: Asks, What: m[3]}
		switch {
		case strings.HasSuffix(m[1], "_OFFER"), strings.HasSuffix(m[1], "_ADVERT"):
			e.offer = true
		case m[1] == "DHCP4_LEASE_ALLOC", m[1] == "DHCP4_LEASE_REUSE":
			e.Step = Address
		case strings.Contains(m[1], "FAIL"), strings.Contains(m[1], "NO_LEASE"), strings.Contains(m[1], "DROP"):
			e.What = m[1]
		default:
			return
		}
		r.add(strings.ToLower(m[2]), e)
	}
}

func (r *Reader) web(at time.Time, m []string) {
	step := stepOf(m[3])
	if step == Nowhere {
		return
	}
	m[3] = "/" + strings.TrimLeft(m[3], "/") // xCAT's own scripts ask with two.
	e := Event{At: at, Step: step, What: m[3]}
	if m[4] >= "400" {
		// It has come as far as asking for it.
		e.Step, e.Bad, e.What = step-1, reason.FileRefused, m[4]+" "+m[3]
	} else if m[4] == "200" {
		e.Sent, _ = strconv.ParseInt(m[5], 10, 64)
	}
	r.add(m[1], e)
}

// stepOf is what a node has when it has a file.
func stepOf(file string) Step {
	name := file[strings.LastIndexByte(file, '/')+1:]
	switch {
	case strings.HasSuffix(name, ".sha256"), strings.Contains(file, "/postscripts/"):
		return Nowhere
	case strings.Contains(name, "rootimg."):
		return Root
	case strings.Contains(name, "initrd"):
		return Initrd
	case strings.Contains(file, "/osimage/") && (strings.Contains(name, "kernel") || strings.Contains(name, "linu")):
		return Kernel
	case strings.Contains(file, "/nodes/"), strings.Contains(file, "petitboot/"), strings.Contains(file, "pxelinux.cfg/"), strings.Contains(file, "grub.cfg"):
		return File
	case strings.HasSuffix(name, "pxe"), strings.HasSuffix(name, ".efi"), strings.HasSuffix(name, "linux.0"), strings.HasPrefix(name, "grub2"), strings.HasPrefix(name, "yaboot"):
		return Loader
	}
	return Nowhere
}

// node takes what xCAT's own scripts have written on a node.
func (r *Reader) node(name string, at time.Time, text string, bad bool) {
	if m := starting.FindStringSubmatch(text); m != nil {
		r.add(name, Event{At: at, Step: Services, What: m[1]})
		return
	}
	if m := scripts.FindStringSubmatch(text); m != nil {
		e := Event{At: at, Step: Services, What: m[1]}
		switch {
		case strings.Contains(text, "NOT exist"):
			e.Bad = reason.NoPostscript
		case m[2] != "":
			if e.ends = true; m[2] != "0" {
				e.Bad, e.What = reason.PostFailed, m[1]+" "+m[2]
			}
		}
		r.add(name, e)
		return
	}
	step := Nowhere
	switch {
	case strings.Contains(text, "deployment starting"):
		step = System
	case strings.Contains(text, "RAM-root"):
		step = Root
	case strings.Contains(text, "Exiting xcatroot"):
		step = Leaves
	case strings.Contains(text, "provision completed"):
		step = Done
		if bad = false; strings.Contains(text, "with error") {
			r.add(name, Event{At: at, Step: Done, Bad: reason.BootFailed})
			return
		}
	}
	switch {
	case step != Nowhere:
		r.add(name, Event{At: at, Step: step})
	case bad:
		r.add(name, Event{At: at, Step: System, What: text, Bad: reason.InitrdSays})
	}
}
