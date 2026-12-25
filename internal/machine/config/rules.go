package config

import (
	"errors"
	"fmt"
	"io/fs"
	"regexp"
	"slices"

	"github.com/kanggu12/xcat-tower/internal/core/boot"
	"github.com/kanggu12/xcat-tower/internal/core/settings"
)

// Rules reads the file that diagnose.rules names: what lines on a console mean at this site.
//
//	[[rule]]
//	match = "POST Error: (.*)"
//	says = "the firmware stops: $1"
//
// It is read only where consoles are. A mistake in it holds up nothing else.
func (f *Files) Rules() ([]boot.Rule, error) {
	name := f.Diagnose.Rules
	if name == "" {
		return nil, nil
	}
	text, safe, err := load(name)
	if errors.Is(err, fs.ErrNotExist) { // As with the files of hooks.
		at := f.lines["diagnose.rules"]
		return nil, &Invalid{[]Problem{{settings.Problem{Path: "diagnose.rules", Code: NoFile, About: name}, at.file, at.line}}}
	}
	if err != nil {
		return nil, err
	}
	if !safe {
		return nil, &Invalid{[]Problem{{Problem: settings.Problem{Code: Exposed}, File: name}}}
	}
	var said struct {
		Rule []struct {
			Match string `toml:"match"`
			Says  string `toml:"says"`
		} `toml:"rule"`
	}
	at := func(line int) place { return place{name, line} }
	if wrong := decode(text, &said, at); len(wrong) > 0 {
		return nil, &Invalid{wrong}
	}
	var bad []Problem
	rules := make([]boot.Rule, 0, len(said.Rule))
	lines := index(text, at, map[string]int{})
	for i, r := range said.Rule {
		path := fmt.Sprintf("rule[%d].match", i)
		m, err := regexp.Compile(r.Match)
		switch {
		case r.Match == "": // It would find every line.
			bad = append(bad, Problem{settings.Problem{Path: path, Code: settings.Empty}, name, max(lines[path].line, lines[fmt.Sprintf("rule[%d]", i)].line)})
		case err != nil:
			bad = append(bad, Problem{settings.Problem{Path: path, Code: Pattern, About: err.Error()}, name, lines[path].line})
		default:
			rules = append(rules, boot.Rule{Match: m, Says: r.Says})
		}
	}
	if len(bad) > 0 {
		return nil, &Invalid{slices.Clip(bad)}
	}
	return rules, nil
}
