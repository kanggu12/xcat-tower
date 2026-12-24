package state

import "strings"

// MissingArgs returns what an osimage adds to the kernel command line and a node
// was started without. The order does not matter, and what the kernel was given
// besides comes from xCAT itself.
func MissingArgs(cmdline, added string) []string {
	var missing []string
	have := map[string]int{}
	for _, a := range words(cmdline) {
		have[a]++
	}
	for _, a := range words(added) {
		// R:: marks what xCAT gives only to an installed system. #table.column# and
		// !myipfn! are values that it fills in for each node.
		if strings.HasPrefix(a, "R::") || strings.Contains(a, "#") || strings.Contains(a, "!myipfn!") {
			continue
		}
		if have[a] == 0 {
			missing = append(missing, a)
			continue
		}
		have[a]--
	}
	return missing
}

// added are the arguments that differ between two boots of the same osimage, or
// that xCAT and the boot loaders put there by themselves.
var added = map[string]bool{"BOOT_IMAGE": true, "BOOTIF": true, "initrd": true, "imgurl": true, "rootimgchecksum": true, "XCAT": true,
	"XCATHTTPPORT": true, "NODE": true, "FC": true, "NFSROOT": true, "root": true, "STATEMNT": true, "MNTOPTS": true,
	"ifname": true, "ip": true, "netdev": true}

// ExtraArgs returns what a node was started with and what its boot file does not
// give it any more. given is the line in that file, "" when it was not read.
func ExtraArgs(cmdline, given string) []string {
	if given == "" {
		return nil
	}
	var extra []string
	have := map[string]int{}
	loader := map[string]bool{} // Arguments whose value the boot loader fills in: NODE=${...}.
	for _, a := range words(given) {
		have[a]++
		if key, value, _ := strings.Cut(a, "="); strings.Contains(value, "$") {
			loader[key] = true
		}
	}
	for _, a := range words(cmdline) {
		key, _, _ := strings.Cut(a, "=")
		if added[key] || loader[key] {
			continue
		}
		if have[a] == 0 {
			extra = append(extra, a)
			continue
		}
		have[a]--
	}
	return extra
}

// words cuts a kernel command line at its blanks, but for those inside quotes.
func words(line string) []string {
	var all []string
	var cur strings.Builder
	quoted := false
	for _, r := range line {
		switch {
		case r == '"':
			quoted = !quoted
			cur.WriteRune(r)
		case (r == ' ' || r == '\t' || r == '\n') && !quoted:
			if cur.Len() > 0 {
				all = append(all, cur.String())
				cur.Reset()
			}
		default:
			cur.WriteRune(r)
		}
	}
	if cur.Len() > 0 {
		all = append(all, cur.String())
	}
	return all
}
