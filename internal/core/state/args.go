package state

import "strings"

// hasArgs reports whether a kernel command line has everything that an osimage
// adds to it. The order does not matter, and what the kernel was given besides
// comes from xCAT itself.
func hasArgs(cmdline, added string) bool {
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
			return false
		}
		have[a]--
	}
	return true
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
