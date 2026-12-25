package internal

import (
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"strings"
	"testing"
	"unicode"

	"github.com/kanggu12/xcat-tower/internal/core/settings"
)

// guides are the pages that people read. The licenses of others are left as they are.
func guides(t *testing.T) map[string]string {
	t.Helper()
	pages := map[string]string{}
	for _, pattern := range []string{"../*.md", "../docs/*.md", "../.github/*.md"} {
		names, err := filepath.Glob(pattern)
		if err != nil {
			t.Fatal(err)
		}
		for _, name := range names {
			if filepath.Base(name) == "THIRD_PARTY_NOTICES.md" {
				continue
			}
			b, err := os.ReadFile(name)
			if err != nil {
				t.Fatal(err)
			}
			pages[name] = string(b)
		}
	}
	if len(pages) < 12 {
		t.Fatalf("only %d pages were found", len(pages))
	}
	return pages
}

var (
	fenced   = regexp.MustCompile("(?ms)^```.*?^```$")
	heading  = regexp.MustCompile(`(?m)^#{1,6} (.+)$`)
	markdown = regexp.MustCompile(`\]\(([^)\s]+)\)`)
	tagged   = regexp.MustCompile(`(?:href|src|srcset)="([^"]+)"`)
	shown    = regexp.MustCompile(`<img [^>]*>`)
	named    = regexp.MustCompile(`alt="([^"]*)"`)
	linked   = regexp.MustCompile(`\[([^\]]+)\]\([^)]+\)`)
)

// anchors are the names that GitHub gives to the headings of a page: small letters, a hyphen
// for each space, and nothing of what is neither a letter nor a digit.
func anchors(page string) map[string]bool {
	found := map[string]bool{}
	for _, m := range heading.FindAllStringSubmatch(fenced.ReplaceAllString(page, ""), -1) {
		var b strings.Builder
		for _, c := range strings.ToLower(linked.ReplaceAllString(m[1], "$1")) {
			switch {
			case unicode.IsLetter(c), unicode.IsDigit(c), c == '-', c == '_':
				b.WriteRune(c)
			case c == ' ':
				b.WriteByte('-')
			}
		}
		found[b.String()] = true
	}
	return found
}

// TestEveryLinkLeadsSomewhere follows the links between the pages, to their headings and to
// the pictures.
func TestEveryLinkLeadsSomewhere(t *testing.T) {
	pages := guides(t)
	links := 0
	for name, page := range pages {
		text := fenced.ReplaceAllString(page, "")
		for _, m := range append(markdown.FindAllStringSubmatch(text, -1), tagged.FindAllStringSubmatch(text, -1)...) {
			to := m[1]
			if strings.Contains(to, "://") {
				continue
			}
			links++
			file, anchor, _ := strings.Cut(to, "#")
			path := name
			if file != "" {
				path = filepath.Join(filepath.Dir(name), file)
			}
			if _, err := os.Stat(path); err != nil {
				t.Errorf("%s: %s leads nowhere", name, to)
				continue
			}
			if anchor != "" && !anchors(pages[path])[anchor] {
				t.Errorf("%s: %s has no such heading", name, to)
			}
		}
	}
	if links < 50 {
		t.Errorf("only %d links were found", links)
	}
}

// TestEveryPicture looks at the pictures of the pages: each says in words what is on it, and
// none is there that no page shows.
func TestEveryPicture(t *testing.T) {
	used := map[string]bool{}
	for name, page := range guides(t) {
		for _, m := range tagged.FindAllStringSubmatch(page, -1) {
			used[filepath.Base(m[1])] = true
		}
		for _, p := range shown.FindAllString(page, -1) {
			if m := named.FindStringSubmatch(p); m == nil || len(m[1]) < 5 {
				t.Errorf("%s: a picture without words: %.120s", name, p)
			}
		}
	}
	for _, pattern := range []string{"../docs/assets/*.*", "../docs/assets/badges/*.*"} {
		files, err := filepath.Glob(pattern)
		if err != nil {
			t.Fatal(err)
		}
		for _, f := range files {
			// The icon is for other places, and the text is the license of the letters.
			if base := filepath.Base(f); !used[base] && base != "icon.svg" && !strings.HasSuffix(base, ".txt") {
				t.Errorf("no page shows %s", f)
			}
		}
	}
}

// keys are the names of the settings, as somebody writes them: "[rollout] fanout".
func keys(of reflect.Type, table string) []string {
	var all []string
	for i := range of.NumField() {
		f := of.Field(i)
		name := f.Tag.Get("toml")
		in := f.Type
		for in.Kind() == reflect.Slice || in.Kind() == reflect.Pointer || in.Kind() == reflect.Map {
			in = in.Elem()
		}
		if in.Kind() == reflect.Struct && in != reflect.TypeFor[settings.Duration]() {
			all = append(all, keys(in, name)...)
		} else {
			all = append(all, table+" "+name)
		}
	}
	return all
}

// TestEverySettingIsDescribed looks for a line of a table, or an example, of every setting.
func TestEverySettingIsDescribed(t *testing.T) {
	page := guides(t)["../docs/settings.md"] + guides(t)["../docs/watch.md"]
	all := keys(reflect.TypeFor[settings.Settings](), "")
	if len(all) < 40 {
		t.Fatalf("only %d settings were found", len(all))
	}
	for _, k := range all {
		table, name, _ := strings.Cut(k, " ")
		described := regexp.MustCompile("(?m)^\\| (?:`\\[" + table + "\\] )?[^|]*\\b" + name + "\\b[^|]*`")
		if !described.MatchString(page) {
			t.Errorf("no table has [%s] %s", table, name)
		}
	}
}
