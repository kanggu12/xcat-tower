package words

import (
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/kanggu12/xcat-tower/internal/core/boot"
	"github.com/kanggu12/xcat-tower/internal/core/reason"
	"github.com/kanggu12/xcat-tower/internal/core/rollout"
	"github.com/kanggu12/xcat-tower/internal/core/state"
	"github.com/kanggu12/xcat-tower/internal/front/mark"
)

// Every text the program asks for is there, and nothing else is.
func TestEveryTextIsUsed(t *testing.T) {
	used := map[string]bool{}
	for s := state.Unread; s <= state.Unassigned; s++ {
		used["state."+s.String()] = true
	}
	for w := mark.Going; w <= mark.Held; w++ {
		used["task."+w.String()] = true
	}
	for _, s := range []rollout.State{rollout.Draining, rollout.Assigning, rollout.Leaving, rollout.Booting, rollout.Halting, rollout.Checking, rollout.Returning,
		rollout.Undoing, rollout.Mending, rollout.Held, rollout.Failed, rollout.Skipped, rollout.Waiting} {
		used["roll."+string(s)] = true
	}
	for s := boot.Nowhere; s <= boot.Done; s++ {
		used["step."+s.String()] = true
	}
	for _, fit := range []string{"ready", "rejected", "unchecked", "unfinished", "deleted", "half-gone"} { // As report.Fitness has them.
		used["build."+fit] = true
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
	call := regexp.MustCompile(`words\.[TN]\(\s*"([^"]+)"`)
	table := regexp.MustCompile(`"((?:key|help|sort|roll|at)\.[a-z.-]+)"`) // These are in tables, or are given to something.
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
		if _, ok := texts[k]; !ok {
			t.Errorf("%s has no text", k)
		}
	}
	for k := range texts {
		if code, ok := strings.CutSuffix(k, ".none"); ok && strings.HasPrefix(k, "why.") {
			k = code // What it says when there is nothing to name.
		}
		if !used[strings.TrimSuffix(k, ".one")] {
			t.Errorf("nothing asks for %s", k)
		}
	}
}

func TestWhy(t *testing.T) {
	for err, want := range map[error]string{
		reason.New(reason.BootsOther, "a.1"):            "its boot file points to a.1",
		reason.New(reason.HostKey, ""):                  "its ssh host key has changed",
		os.ErrNotExist:                                  "file does not exist",
		reason.New(reason.LowRoom, "1048576"):           "only 1.0M is free",
		reason.New(reason.NoRoom, "5368709120/1048576"): "it needs 5.0G, and only 1.0M is free",
	} {
		if got := Why(err); got != want {
			t.Errorf("got %q, want %q", got, want)
		}
	}
}

// A reason that names something has a place for the name in its text, and one that has
// none is never given a name.
func TestReasonsNameWhatTheirTextsHave(t *testing.T) {
	made := regexp.MustCompile(`(?:reason\.New|stays)\(reason\.(\w+), ([^)\n]+)\)`)
	codes, err := os.ReadFile("../../core/reason/reason.go")
	if err != nil {
		t.Fatal(err)
	}
	code := map[string]string{}
	for _, m := range regexp.MustCompile(`(?m)^\t([A-Z]\w+) += "([a-z-]+)"`).FindAllSubmatch(codes, -1) {
		code[string(m[1])] = string(m[2])
	}
	err = filepath.WalkDir("../..", func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || !strings.HasSuffix(p, ".go") {
			return err
		}
		b, err := os.ReadFile(p)
		for _, m := range made.FindAllSubmatch(b, -1) {
			text := texts["why."+code[string(m[1])]]
			if named := string(m[2]) != `""`; named && !strings.Contains(text, "%") {
				t.Errorf("%s: %s is given %s, and its text has no place for it: %q", p, m[1], m[2], text)
			}
		}
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
}

func TestCount(t *testing.T) {
	for n, want := range map[int]string{0: "0", 999: "999", 1000: "1,000", 1234567: "1,234,567"} {
		if got := Count(n); got != want {
			t.Errorf("%d: %s", n, got)
		}
	}
}
