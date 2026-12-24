// Package internal holds no code of its own, only the rule its packages follow.
package internal

import (
	"go/parser"
	"go/token"
	"io/fs"
	pathpkg "path"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

// layers are the folders under internal/, lowest first. A package may import
// from its own layer and the ones below it.
var layers = map[string]int{
	"core":    0, // Rules and plans, with no I/O.
	"machine": 1, // Files, commands, xCAT, the scheduler, the nodes.
	"engine":  2, // What the commands do: read, build, roll out, clean up.
	"front":   3, // What people use: the commands and the screen.
}

// leaves are small packages every layer may import. They import nothing of ours
// outside their own folder.
var leaves = map[string]bool{"version": true, "testutil": true}

// noIO is what the core layer may not import, with everything under it, so that
// its rules can be tested as plain tables.
var noIO = []string{"os", "net", "syscall", "io/fs", "golang.org/x/sys"}

// isOrUnder reports whether an import is one of the list or below one.
func isOrUnder(imp string, list []string) bool {
	for _, p := range list {
		if imp == p || strings.HasPrefix(imp, p+"/") {
			return true
		}
	}
	return false
}

const module = "github.com/kanggu12/xcat-tower/internal/"

// imports lists the imports of every package's own code, by the folder the
// package sits in relative to internal/. Tests may reach further, so they are
// left out.
func imports(t *testing.T) map[string][]string {
	t.Helper()
	found := map[string][]string{}
	err := filepath.WalkDir(".", func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
			return err
		}
		file, err := parser.ParseFile(token.NewFileSet(), path, nil, parser.ImportsOnly)
		if err != nil {
			return err
		}
		// Windows walks with backslashes; the table names packages with "/".
		pkg := pathpkg.Dir(filepath.ToSlash(path))
		// Listed even with no imports, so that every folder is checked.
		if found[pkg] == nil {
			found[pkg] = []string{}
		}
		for _, spec := range file.Imports {
			imp, err := strconv.Unquote(spec.Path.Value)
			if err != nil {
				return err
			}
			found[pkg] = append(found[pkg], imp)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return found
}

// top is the first folder of a path under internal/.
func top(path string) string {
	first, _, _ := strings.Cut(path, "/")
	return first
}

// The program opens no connection itself: xCAT's commands, ssh and the scheduler's
// commands do, with the rights and the settings they already have.
func TestNothingMakesAConnection(t *testing.T) {
	for pkg, imps := range imports(t) {
		for _, imp := range imps {
			if isOrUnder(imp, []string{"net", "crypto/tls"}) {
				t.Errorf("%s imports %s", pkg, imp)
			}
		}
	}
}

func TestPackagesFollowTheLayers(t *testing.T) {
	found := imports(t)
	// These packages are always there. One missing means the walk did not read
	// the tree.
	for _, pkg := range []string{"core/fact", "front/cli", "version"} {
		if found[pkg] == nil {
			t.Fatalf("%s was not read: the walk is not seeing the tree", pkg)
		}
	}
	for pkg, deps := range found {
		from := top(pkg)
		level, layered := layers[from]
		// A new folder has to be given a layer.
		if !layered && !leaves[from] {
			t.Errorf("%s: internal/%s is in no layer: add it to the table above", pkg, from)
			continue
		}
		for _, imp := range deps {
			if from == "core" && isOrUnder(imp, noIO) {
				t.Errorf("%s imports %s: the core layer does no I/O", pkg, imp)
			}
			rest, ours := strings.CutPrefix(imp, module)
			if !ours {
				continue
			}
			to := top(rest)
			if leaves[from] {
				if to != from {
					t.Errorf("%s imports %s: a leaf package imports nothing of ours", pkg, imp)
				}
				continue
			}
			// testutil makes mistakes on purpose, so none of it may end up in
			// the binary.
			if to == "testutil" {
				t.Errorf("%s imports %s: only tests may", pkg, imp)
			}
			if leaves[to] {
				continue
			}
			toLevel, placed := layers[to]
			if !placed {
				t.Errorf("%s imports %s: internal/%s is in no layer", pkg, imp, to)
				continue
			}
			if toLevel > level {
				t.Errorf("%s (%s) imports %s (%s): an import goes down the layers, not up", pkg, from, imp, to)
			}
		}
	}
}
