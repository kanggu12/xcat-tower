package i18n

import (
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/kanggu12/xcat-tower/internal/core/reason"
	"github.com/kanggu12/xcat-tower/internal/core/state"
)

func TestTheCatalogsMatch(t *testing.T) {
	verb := regexp.MustCompile(`%[a-z]`)
	for k, e := range en {
		base, one := strings.CutSuffix(k, ".one") // Korean has no plural.
		other := ko[base]
		if one {
			other = en[base]
		}
		if a, b := verb.FindAllString(e, -1), verb.FindAllString(other, -1); other == "" || !slices.Equal(a, b) {
			t.Errorf("%s: %q and %q", k, e, other)
		}
	}
	for k := range ko {
		if _, ok := en[k]; !ok {
			t.Errorf("en lacks %s", k)
		}
	}
}

// Every text the program asks for is in the catalog, and nothing else is.
func TestEveryTextIsUsed(t *testing.T) {
	used := map[string]bool{}
	for s := state.Unread; s <= state.Unassigned; s++ {
		used["state."+s.String()] = true
	}
	for file, prefix := range map[string]string{ // The texts for the codes that these have.
		"../../core/reason/reason.go": "why.", "../../core/settings/check.go": "setting.",
		"../../machine/config/config.go": "setting.", "../../engine/doctor/doctor.go": "doctor.",
	} {
		codes, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		for _, m := range regexp.MustCompile(`(?m)^\t[A-Z]\w+ += "([a-z-]+)"`).FindAllSubmatch(codes, -1) {
			used[prefix+string(m[1])] = true
		}
	}
	call := regexp.MustCompile(`i18n\.[TN]\(\s*"([^"]+)"`)
	table := regexp.MustCompile(`"((?:key|help|sort)\.[a-z-]+)"`) // The screen has these in tables.
	err := filepath.WalkDir("..", func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || !strings.HasSuffix(p, ".go") || strings.HasSuffix(p, "_test.go") {
			return err
		}
		b, err := os.ReadFile(p)
		for _, m := range append(call.FindAllSubmatch(b, -1), table.FindAllSubmatch(b, -1)...) {
			if k := string(m[1]); !strings.HasSuffix(k, ".") { // The rest of that one is a code.
				used[k] = true
			}
		}
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	for k := range used {
		if _, ok := en[k]; !ok {
			t.Errorf("%s is in no catalog", k)
		}
	}
	for k := range en {
		if code, ok := strings.CutSuffix(k, ".none"); ok && strings.HasPrefix(k, "why.") {
			k = code // What it says when there is nothing to name.
		}
		if !used[strings.TrimSuffix(k, ".one")] {
			t.Errorf("nothing asks for %s", k)
		}
	}
}

func TestWhy(t *testing.T) {
	defer Set(English)
	for err, want := range map[error]string{
		reason.New(reason.BootsOther, "a.1"): "its boot file starts a.1",
		reason.New(reason.HostKey, ""):       "its ssh host key has changed",
		os.ErrNotExist:                       "file does not exist",
	} {
		if got := Why(err); got != want {
			t.Errorf("got %q, want %q", got, want)
		}
	}
	Set(Korean)
	if got := Why(reason.New(reason.BootsOther, "a.1")); got != "부팅 파일은 a.1" {
		t.Errorf("got %q", got)
	}
}

func TestDetect(t *testing.T) {
	for _, c := range []struct {
		env  map[string]string
		want Lang
	}{
		{nil, English},
		{map[string]string{"LANG": "ko_KR.UTF-8"}, Korean},
		{map[string]string{"LANG": "kok_IN.UTF-8"}, English}, // Konkani.
		{map[string]string{"LANG": "ko_KR.UTF-8", "LC_ALL": "C"}, English},
		{map[string]string{"LANG": "ko_KR.UTF-8", "LC_ALL": ""}, Korean},
		{map[string]string{"LANG": "en_US.UTF-8", "LC_MESSAGES": "ko_KR"}, Korean},
	} {
		if got := Detect(func(k string) (string, bool) { v, ok := c.env[k]; return v, ok }); got != c.want {
			t.Errorf("%v: %s, want %s", c.env, got, c.want)
		}
	}
}

func TestCount(t *testing.T) {
	for n, want := range map[int]string{0: "0", 999: "999", 1000: "1,000", 1234567: "1,234,567"} {
		if got := Count(n); got != want {
			t.Errorf("%d: %s", n, got)
		}
	}
}
