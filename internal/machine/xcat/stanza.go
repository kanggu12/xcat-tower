package xcat

import (
	"fmt"
	"strings"
	"unicode"
)

// object is one definition as lsdef prints it.
type object struct {
	name  string
	attrs map[string]string
}

// nothing is what lsdef writes when there are no definitions of a type. It goes
// to the standard output, where the names would be, and lsdef ends with 0.
const nothing = "Could not find any object definitions to display."

// stanzas reads what `lsdef -l -i attributes` prints:
//
//	Object name: n1
//	    arch=x86_64
//	    status=
//
// asked are the attributes asked for. A line of any other form is an error: read
// as something it is not, it would become a node that does not exist or a value
// that nobody set.
func stanzas(out string, asked []string) ([]object, error) {
	known := make(map[string]bool, len(asked))
	for _, a := range asked {
		known[a] = true
	}
	if strings.TrimSpace(out) == nothing {
		return nil, nil
	}
	var all []object
	seen := map[string]bool{}
	for line := range strings.Lines(out) {
		line = strings.TrimRight(line, "\r\n")
		if name, ok := strings.CutPrefix(line, "Object name: "); ok {
			if name == "" || strings.ContainsFunc(name, unicode.IsSpace) || seen[name] {
				return nil, fmt.Errorf("lsdef: cannot read the line %q", line)
			}
			seen[name] = true
			all = append(all, object{name, make(map[string]string, len(asked))})
			continue
		}
		attr, isAttr := strings.CutPrefix(line, "    ")
		key, value, hasValue := strings.Cut(attr, "=")
		if !isAttr || !hasValue || !known[key] || len(all) == 0 {
			return nil, fmt.Errorf("lsdef: cannot read the line %q", line)
		}
		all[len(all)-1].attrs[key] = value
	}
	// Nothing at all is not the answer "there are none", which has words.
	if len(all) == 0 {
		return nil, fmt.Errorf("lsdef answered nothing")
	}
	return all, nil
}
