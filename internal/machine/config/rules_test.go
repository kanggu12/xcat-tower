package config

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestRules(t *testing.T) {
	for _, c := range []struct{ rules, want string }{
		{"[[rule]]\nmatch = \"POST Error: (.*)\"\nsays = \"it stops: $1\"\n[[rule]]\nmatch = \"b\"\n", "[POST Error: (.*)=it stops: $1 b=]"},
		{"", "[]"},
		// Every mistake at once.
		{"[[rule]]\nsays = \"x\"\n[[rule]]\nmatch = \"a(b\"\n", "rules.toml:1 rule[0].match empty \nrules.toml:4 rule[1].match pattern error parsing regexp: missing closing ): `a(b`\n"},
		{"[[rule]]\nmatches = \"x\"\n", "rules.toml:2 rule.matches unknown-key \n"},
		{"[[rule]\n", "rules.toml:1 "},
	} {
		dir := write(t, map[string]string{"rules.toml": c.rules})
		f, err := Read(write(t, map[string]string{"config.toml": fmt.Sprintf("[diagnose]\nrules = %q\n", filepath.Join(dir, "rules.toml"))}))
		if err != nil {
			t.Fatal(err)
		}
		rules, err := f.Rules()
		var bad *Invalid
		var got strings.Builder
		if errors.As(err, &bad) {
			for _, p := range bad.Problems {
				fmt.Fprintf(&got, "%s:%d %s %s %s\n", filepath.Base(p.File), p.Line, p.Path, p.Code, p.About)
			}
		} else if err != nil {
			t.Fatal(err)
		} else {
			var all []string
			for _, r := range rules {
				all = append(all, r.Match.String()+"="+r.Says)
			}
			fmt.Fprint(&got, all)
		}
		if !strings.HasPrefix(got.String(), c.want) {
			t.Errorf("%q: got\n%s", c.rules, got.String())
		}
	}
	f, err := Read(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if rules, err := f.Rules(); rules != nil || err != nil {
		t.Errorf("without a file: %v, %v", rules, err)
	}
}

// Beside the settings is where people put it. It is one of them only once it is named.
func TestRulesBesideTheSettings(t *testing.T) {
	dir := write(t, map[string]string{"rules.toml": "[[rule]]\nmatch = \"a\"\n"})
	if _, err := Read(dir); err == nil {
		t.Error("a file that nobody named was taken for one of rules")
	}
	text := fmt.Sprintf("diagnose.rules = %q\n", filepath.Join(dir, "rules.toml"))
	if err := os.WriteFile(filepath.Join(dir, "config.toml"), []byte(text), 0o644); err != nil {
		t.Fatal(err)
	}
	f, err := Read(dir)
	if err != nil {
		t.Fatal(err)
	}
	if rules, err := f.Rules(); err != nil || len(rules) != 1 {
		t.Errorf("got %v, %v", rules, err)
	}
}

// A file that is not there is told like that of a hook: with the line that names it.
func TestRulesThatAreNotThere(t *testing.T) {
	f, err := Read(write(t, map[string]string{"config.toml": "[diagnose]\nrules = \"/no/such.toml\"\n"}))
	if err != nil {
		t.Fatal(err)
	}
	_, err = f.Rules()
	var bad *Invalid
	if !errors.As(err, &bad) || len(bad.Problems) != 1 {
		t.Fatalf("got %v", err)
	}
	if p := bad.Problems[0]; p.Path != "diagnose.rules" || p.Code != NoFile || p.About != "/no/such.toml" || filepath.Base(p.File) != "config.toml" || p.Line != 2 {
		t.Errorf("got %+v", p)
	}
}
