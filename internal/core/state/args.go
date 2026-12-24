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
		// R:: marks what xCAT gives only to an installed system, and #table.column#
		// is a value that it fills in for each node.
		if strings.HasPrefix(a, "R::") || strings.Contains(a, "#") {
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
