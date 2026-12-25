// Package config reads the settings files of a site.
package config

import (
	"bytes"
	"cmp"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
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
	Misplaced = "misplaced"  // The file is where no settings are read from.
	Exposed   = "exposed"    // Somebody other than root could change the file.
	Twice     = "twice"      // About: where another file has the same setting.
	NoFile    = "no-file"    // About: a file that a setting names and that is not there.
	NotRun    = "not-run"    // About: a file that cannot be executed.
	NoCommand = "no-command" // About: a command that is in no folder of PATH.
	Pattern   = "pattern"    // About: what is wrong with a regular expression.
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
	names, odd, err := list(dir)
	if err != nil {
		return nil, err
	}
	f := &Files{Settings: settings.Default(), Names: names}
	if len(names)+len(odd) == 0 {
		f.Fill()
		return f, nil
	}
	var bad []Problem
	whole := map[string]any{} // What all the files say together.
	f.lines = map[string]place{}
	count := map[string]int{}
	for _, name := range names {
		text, safe, err := load(name)
		if err != nil { // A link that leads nowhere, as a rule.
			return nil, err
		}
		if !safe {
			bad = append(bad, Problem{Problem: settings.Problem{Code: Exposed}, File: name})
			continue
		}
		text = bytes.TrimPrefix(text, []byte("\xef\xbb\xbf")) // Some editors on Windows put it there.
		at := func(line int) place { return place{name, line} }
		// Each file by itself, so that a mistake in one is not taken for part of the
		// next, and a file can begin with any setting.
		wrong := decode(text, new(settings.Settings), at)
		if bad = append(bad, wrong...); len(wrong) > 0 {
			continue
		}
		var said map[string]any
		if err := toml.Unmarshal(text, &said); err != nil {
			return nil, fmt.Errorf("%s: %w", name, err)
		}
		lines := index(text, at, count)
		for _, path := range merge(whole, said, "") {
			first := f.lines[path]
			bad = append(bad, Problem{settings.Problem{Path: path, Code: Twice, About: fmt.Sprintf("%s:%d", first.file, first.line)}, name, lines[path].line})
		}
		for path, at := range lines {
			if _, ok := f.lines[path]; !ok { // The table that a mistake is in begins where it is first.
				f.lines[path] = at
			}
		}
	}
	rules := ""
	if d, ok := whole["diagnose"].(map[string]any); ok {
		rules, _ = d["rules"].(string)
	}
	var beside []Problem
	for _, name := range odd { // It can be the one that says which nodes are not to be touched.
		if rules == "" || filepath.Clean(rules) != filepath.Clean(name) { // That one has other things in it.
			beside = append(beside, Problem{Problem: settings.Problem{Code: Misplaced}, File: name})
		}
	}
	if bad = append(beside, bad...); len(bad) > 0 {
		return nil, &Invalid{bad}
	}
	text, err := toml.Marshal(whole)
	if err != nil {
		return nil, err
	}
	if bad = decode(text, f.Settings, func(int) place { return place{file: names[0]} }); len(bad) > 0 {
		return nil, &Invalid{bad}
	}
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

// merge puts what one file says to what the others said, and returns the settings
// that two of them have. Tables join, and lists of tables become one list.
func merge(all, more map[string]any, at string) []string {
	var twice []string
	for _, key := range slices.Sorted(maps.Keys(more)) {
		have, ok := all[key]
		if !ok {
			all[key] = more[key]
			continue
		}
		path := strings.TrimPrefix(at+"."+key, ".")
		if a, ok := have.(map[string]any); ok {
			if b, ok := more[key].(map[string]any); ok {
				twice = append(twice, merge(a, b, path)...)
				continue
			}
		}
		if a, ok := tables(have); ok {
			if b, ok := tables(more[key]); ok {
				all[key] = append(a, b...)
				continue
			}
		}
		twice = append(twice, path)
	}
	return twice
}

// tables returns a value that is a list of tables.
func tables(value any) ([]any, bool) {
	l, ok := value.([]any)
	return l, ok && len(l) > 0 && !slices.ContainsFunc(l, func(v any) bool { _, is := v.(map[string]any); return !is })
}

// list returns the files there are, and those that look like settings and are not read.
func list(dir string) (names, odd []string, err error) {
	main := filepath.Join(dir, "config.toml")
	// Not where a link leads: one to a disk that is not mounted yet would look like a
	// site without settings.
	switch _, err := os.Lstat(main); {
	case err == nil:
		names = append(names, main)
	case !errors.Is(err, fs.ErrNotExist):
		return nil, nil, err
	}
	// An editor's backup, "a.toml~" or ".a.toml.swp", is not one of them.
	is := func(name string) bool { return strings.HasSuffix(name, ".toml") && !strings.HasPrefix(name, ".") }
	beside, err := folder(dir)
	if err != nil {
		return nil, nil, err
	}
	for _, e := range beside {
		if name := e.Name(); is(name) && name != "config.toml" {
			odd = append(odd, filepath.Join(dir, name))
		}
	}
	more, err := folder(filepath.Join(dir, "conf.d"))
	if err != nil {
		return nil, nil, err
	}
	for _, e := range more { // Sorted by name.
		if is(e.Name()) {
			names = append(names, filepath.Join(dir, "conf.d", e.Name()))
		}
	}
	return names, odd, nil
}

// folder lists what is in a folder, sorted by name. One that is not there has nothing in it, and
// a link that leads nowhere is an error: two management nodes can have the settings on a disk
// that goes with the one at work, and this one must not go on with none of them.
func folder(name string) ([]fs.DirEntry, error) {
	all, err := os.ReadDir(name)
	if errors.Is(err, fs.ErrNotExist) {
		if _, there := os.Lstat(name); errors.Is(there, fs.ErrNotExist) {
			return nil, nil
		}
		if to, bad := os.Readlink(name); bad == nil { // The name is there for whoever looks.
			return nil, fmt.Errorf("%s leads to %s, which is not there", name, to)
		}
	}
	return all, err
}

// guarded finds the file that a name leads to, and reports whether only root or the
// user that runs this could have put it there: somebody else could write commands into
// it, which root would then run. Every folder on the way counts, and every link: who can
// change one of them can put another file in its place.
func guarded(name string) (fs.FileInfo, bool) {
	at, links := "/", 0
	rest := strings.Split(name, "/")
	if !filepath.IsAbs(name) {
		here, err := os.Getwd()
		if err != nil {
			return nil, false
		}
		rest = append(strings.Split(here, "/"), rest...)
	}
	for len(rest) > 0 {
		part := rest[0]
		rest = rest[1:]
		switch part {
		case "", ".":
			continue
		case "..": // No link is left in at, so this is where the system goes too.
			at = filepath.Dir(at)
			continue
		}
		if info, err := os.Lstat(at); err != nil || !ours(info) {
			return nil, false
		}
		next := filepath.Join(at, part)
		info, err := os.Lstat(next)
		if err != nil {
			return nil, false
		}
		if info.Mode()&fs.ModeSymlink == 0 {
			at = next
			continue
		}
		// In a folder like /tmp somebody else can have made the link, and lead it to
		// another file of root's tomorrow.
		to, err := os.Readlink(next)
		if links++; err != nil || links > 40 || !owned(info) { // As many as the kernel follows.
			return nil, false
		}
		if filepath.IsAbs(to) {
			at = "/"
		}
		rest = append(strings.Split(to, "/"), rest...)
	}
	info, err := os.Lstat(at)
	return info, err == nil && ours(info)
}

// load reads a file that nobody else could have written to.
func load(name string) (text []byte, safe bool, err error) {
	f, err := os.Open(name)
	if err != nil {
		return nil, false, err
	}
	defer func() { _ = f.Close() }()
	info, err := f.Stat()
	if err != nil {
		return nil, false, err
	}
	// What was looked at has to be what is read.
	if found, ok := guarded(name); !ok || !os.SameFile(found, info) {
		return nil, false, nil
	}
	text, err = io.ReadAll(f)
	return text, true, err
}

// owned reports whether a file is root's, or that of the user that runs this.
func owned(info fs.FileInfo) bool {
	uid := info.Sys().(*syscall.Stat_t).Uid
	return uid == 0 || int(uid) == os.Geteuid()
}

// ours reports whether only root, or the user that runs this, can change a file or
// what is in a folder.
func ours(info fs.FileInfo) bool {
	st := info.Sys().(*syscall.Stat_t)
	if !owned(info) {
		return false
	}
	writers := info.Mode().Perm() & 0o022
	if info.IsDir() {
		// In a folder like /tmp everybody can add files, and nobody can touch those of
		// others. Some systems let root's group write to root's folders.
		if info.Mode()&fs.ModeSticky != 0 {
			return true
		}
		if st.Gid == 0 {
			writers &^= 0o020
		}
	}
	return writers == 0
}

// decode reads a document into s, a pointer, and returns what is wrong with it.
func decode(text []byte, s any, at func(int) place) []Problem {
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
