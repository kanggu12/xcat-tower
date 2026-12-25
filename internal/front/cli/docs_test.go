package cli

import (
	"bytes"
	"os"
	"regexp"
	"strings"
	"testing"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"
)

// Every command and every option has a line in the page about them.
func TestEveryCommandIsDescribed(t *testing.T) {
	b, err := os.ReadFile("../../../docs/commands.md")
	if err != nil {
		t.Fatal(err)
	}
	page := string(b)
	a := &app{out: &bytes.Buffer{}}
	commands := 0
	var walk func(c *cobra.Command)
	walk = func(c *cobra.Command) {
		if c.Hidden {
			return
		}
		if c.Runnable() && c.HasParent() {
			commands++
			if line := regexp.MustCompile("(?m)^\\| `" + name(c) + "[ `]"); !line.MatchString(page) {
				t.Errorf("no table has %q", name(c))
			}
		}
		c.LocalFlags().VisitAll(func(f *pflag.Flag) {
			if !f.Hidden && !regexp.MustCompile("`--"+f.Name+"[ `]").MatchString(page) {
				t.Errorf("--%s of %q is not described", f.Name, name(c))
			}
			if f.Shorthand != "" && !f.Hidden && !strings.Contains(page, "`-"+f.Shorthand+"`") {
				t.Errorf("-%s of %q is not described", f.Shorthand, name(c))
			}
		})
		for _, sub := range c.Commands() {
			walk(sub)
		}
	}
	walk(a.root())
	if commands < 30 {
		t.Errorf("only %d commands were found", commands)
	}
}
