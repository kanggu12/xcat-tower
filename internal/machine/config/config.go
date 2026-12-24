// Package config reads the settings files of a site.
package config

import (
	"bytes"
	"cmp"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"syscall"

	"github.com/pelletier/go-toml/v2"

	"github.com/kanggu12/xcat-tower/internal/core/settings"
)

// Dir is where the files are.
const Dir = "/etc/xcat-tower"

// The codes of problems that come from the files themselves.
const (
	Syntax    = "syntax"     // About: what the parser says.
	Exposed   = "exposed"    // Somebody other than root could change the file.
	NoFile    = "no-file"    // About: a file that a setting names and that is not there.
	NotRun    = "not-run"    // About: a file that cannot be executed.
	NoCommand = "no-command" // About: a command that is in no folder of PATH.
)

// Problem is a problem and the place it is at.
type Problem struct {
	settings.Problem
	File string
	Line int // 0: the whole file.
}

// Invalid is settings that cannot be used. None of them are: a deployment that
// ran with half of what was written would do something nobody asked for.
type Invalid struct{ Problems []Problem }

// Error is for logs. People are shown the catalog's texts.
func (e *Invalid) Error() string {
	p := e.Problems[0]
	s := fmt.Sprintf("%s:%d: %s: %s %s", p.File, p.Line, p.Path, p.Code, p.About)
	if n := len(e.Problems) - 1; n > 0 {
		s += fmt.Sprintf(" (and %d more)", n)
	}
	return s
}

// Files is what was read.
type Files struct {
	*settings.Settings
	Names []string         // The files, in the order they were read. None: all defaults.
	lines map[string]place // Where each setting is written.
}

type place struct {
	file string
	line int
}

// Where returns the place a setting is written at, or "" for a default.
func (f *Files) Where(path string) string {
	if p, ok := f.lines[path]; ok {
		return fmt.Sprintf("%s:%d", p.file, p.line)
	}
	return ""
}

// Read reads config.toml and conf.d/*.toml below dir. No file at all is fine. A
// file that is there and cannot be used is an error, *Invalid when it is known
// what is wrong with it.
func Read(dir string) (*Files, error) {
	names, err := list(dir)
	if err != nil {
		return nil, err
	}
	f := &Files{Settings: settings.Default(), Names: names}
	if len(names) == 0 {
		f.Fill()
		return f, nil
	}
	var bad []Problem
	var whole []byte
	var starts []int // The line at which each file begins in whole.
	for _, name := range names {
		if exposed(name) {
			bad = append(bad, Problem{Problem: settings.Problem{Code: Exposed}, File: name})
			continue
		}
		text, err := os.ReadFile(name)
		if err != nil {
			return nil, err
		}
		// Each file by itself first, so that a mistake in one is not taken for part
		// of the next.
		bad = append(bad, decode(text, new(settings.Settings), func(line int) place { return place{name, line} })...)
		starts = append(starts, bytes.Count(whole, []byte("\n")))
		whole = append(append(whole, text...), '\n')
	}
	if len(bad) > 0 {
		return nil, &Invalid{bad}
	}
	// Put together they are one document, in which a table that two files have is a
	// mistake like a table that one file has twice.
	at := func(line int) place {
		i, _ := slices.BinarySearch(starts, line) // The first that starts at line or later.
		return place{names[i-1], line - starts[i-1]}
	}
	if bad = decode(whole, f.Settings, at); len(bad) > 0 {
		return nil, &Invalid{bad}
	}
	f.lines = index(whole, at)
	f.Fill()
	for _, p := range append(f.Check(), f.missing()...) {
		// What is missing has no line of its own: the table that lacks it does.
		w, path := place{}, p.Path
		for ok := false; !ok && path != ""; path = path[:max(strings.LastIndexAny(path, ".["), 0)] {
			w, ok = f.lines[path]
		}
		bad = append(bad, Problem{p, w.file, w.line})
	}
	if len(bad) > 0 {
		// From the top of the files down, as somebody goes through them to fix it.
		slices.SortStableFunc(bad, func(a, b Problem) int {
			return cmp.Or(cmp.Compare(slices.Index(names, a.File), slices.Index(names, b.File)), cmp.Compare(a.Line, b.Line))
		})
		return nil, &Invalid{bad}
	}
	return f, nil
}

// list returns the files there are.
func list(dir string) ([]string, error) {
	var names []string
	main := filepath.Join(dir, "config.toml")
	switch _, err := os.Stat(main); {
	case err == nil:
		names = append(names, main)
	case !errors.Is(err, fs.ErrNotExist):
		return nil, err
	}
	more, err := os.ReadDir(filepath.Join(dir, "conf.d"))
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return nil, err
	}
	for _, e := range more { // Sorted by name.
		// An editor's backup, "a.toml~" or ".a.toml.swp", is not one of them.
		if name := e.Name(); strings.HasSuffix(name, ".toml") && !strings.HasPrefix(name, ".") {
			names = append(names, filepath.Join(dir, "conf.d", name))
		}
	}
	return names, nil
}

// exposed reports whether somebody else could write commands into a file, which
// root would then run. The folder counts as well: who can write there can put
// another file in its place.
func exposed(name string) bool {
	for _, p := range []string{name, filepath.Dir(name)} {
		info, err := os.Stat(p)
		if err != nil {
			return true
		}
		owner := info.Sys().(*syscall.Stat_t).Uid
		if info.Mode().Perm()&0o022 != 0 || owner != 0 && int(owner) != os.Geteuid() {
			return true
		}
	}
	return false
}

// decode reads a document into s and returns what is wrong with it.
func decode(text []byte, s *settings.Settings, at func(int) place) []Problem {
	err := toml.NewDecoder(bytes.NewReader(text)).DisallowUnknownFields().Decode(s)
	if err == nil {
		return nil
	}
	problem := func(e *toml.DecodeError, code, about string) Problem {
		line, _ := e.Position()
		w := at(line)
		return Problem{settings.Problem{Path: strings.Join(e.Key(), "."), Code: code, About: about}, w.file, w.line}
	}
	var unknown *toml.StrictMissingError
	if errors.As(err, &unknown) {
		all := make([]Problem, 0, len(unknown.Errors))
		for i := range unknown.Errors {
			all = append(all, problem(&unknown.Errors[i], settings.Unknown, ""))
		}
		return all
	}
	var one *toml.DecodeError
	if errors.As(err, &one) {
		return []Problem{problem(one, Syntax, strings.TrimPrefix(one.Error(), "toml: "))}
	}
	return []Problem{{Problem: settings.Problem{Code: Syntax, About: err.Error()}, File: at(1).file}}
}

// missing looks for the programs and scripts the settings name.
func (f *Files) missing() []settings.Problem {
	var bad []settings.Problem
	command := func(path string, args []string) {
		if len(args) == 0 || args[0] == "" {
			return
		}
		if !strings.Contains(args[0], "/") {
			if _, err := exec.LookPath(args[0]); err != nil {
				bad = append(bad, settings.Problem{Path: path, Code: NoCommand, About: args[0]})
			}
			return
		}
		info, err := os.Stat(args[0])
		switch {
		case err != nil || info.IsDir():
			bad = append(bad, settings.Problem{Path: path, Code: NoFile, About: args[0]})
		case info.Mode().Perm()&0o111 == 0:
			bad = append(bad, settings.Problem{Path: path, Code: NotRun, About: args[0]})
		}
	}
	for i, h := range f.Hook {
		command(fmt.Sprintf("hook[%d].run", i), h.Run)
	}
	command("build.before", f.Build.Before)
	command("build.after", f.Build.After)
	for name, p := range f.Profile {
		at := "profile." + name + ".power."
		command(at+"status", p.Power.Status)
		command(at+"on", p.Power.On)
		command(at+"off", p.Power.Off)
		command(at+"reboot", p.Power.Reboot)
		command(at+"netboot", p.Power.Netboot)
	}
	for name, s := range f.Step {
		command("step."+name+".here", s.Here)
		// This one is sent to the nodes and given to a shell there.
		if s.Script != "" {
			if info, err := os.Stat(s.Script); err != nil || !info.Mode().IsRegular() {
				bad = append(bad, settings.Problem{Path: "step." + name + ".script", Code: NoFile, About: s.Script})
			}
		}
	}
	slices.SortFunc(bad, func(a, b settings.Problem) int { return strings.Compare(a.Path, b.Path) })
	return bad
}
