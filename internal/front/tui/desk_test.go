//go:build linux

package tui

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"regexp"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/charmbracelet/x/ansi"

	"github.com/kanggu12/xcat-tower/internal/core/reason"
	"github.com/kanggu12/xcat-tower/internal/core/rollout"
	"github.com/kanggu12/xcat-tower/internal/engine/demo"
	"github.com/kanggu12/xcat-tower/internal/machine/store"
)

// answer is what a command says that somebody asks what it would do.
const answer = `deploy  rocky9.6-x86_64-netboot-compute.20261218-1
  Nodes          25 of 26  c176-c200
  Running        24      rocky9.6-x86_64-netboot-compute.20261120-2
  With jobs      8       will wait up to 24 h for them
  Canary         1       then up to 25 at once. Stops after 5 failures
Skipped
  ! c017  it does not answer, and has never been seen running an image. Use --include-unseen to include it`

// typed is a desk whose commands only write down what they were.
type typed struct {
	mu    sync.Mutex // Pages are drawn side by side.
	lines []string
	exit  int
	says  string
}

func (d *typed) do(_ context.Context, args ...string) (int, string) {
	d.mu.Lock()
	d.lines = append(d.lines, strings.Join(args, " "))
	d.mu.Unlock()
	switch {
	case slices.Contains(args, "--json"):
		return 0, `{"type":"node","jobs":1}` + "\n" + `{"type":"plan","nodes":25,"jobs":8}` + "\n" + `{"type":"result","exit":0}`
	case slices.Contains(args, "--detach"):
		return d.exit, "t47  deploy  rocky9.6-x86_64-netboot-compute.20261218-1  25 nodes\n"
	case d.says != "":
		return d.exit, d.says
	}
	return d.exit, answer
}

// at opens the screen of the demo with its tasks, that long after the demo was made.
func at(t *testing.T, d *typed, late time.Duration, w, h int, keys ...string) model {
	t.Helper()
	made := time.Now()
	now := func() time.Time { return made.Add(late) }
	c := demo.New(made, 200)
	m := newModel(t.Context(), c, Options{Host: "mn01", Desk: &Desk{Records: c.Records(now), Do: d.do}})
	m.w, m.h, m.calm, m.now = w, h, 0, now
	m = settle(m, m.read())
	m = settle(m, m.records())
	return press(m, keys...)
}

// each has every letter of a text be a key.
func each(text string) []string { return strings.Split(text, "") }

// deskScreens are the pages about tasks and images, by the keys that reach them.
var deskScreens = map[string][]string{
	"home":                 nil,
	"a task":               {"down", "down", "down"},
	"tasks":                {"h"},
	"a build":              {"h", "down"},
	"a rollout":            {"h", "enter"},
	"those that failed":    {"h", "enter", "end", "up"},
	"a build that failed":  {"h", "down", "enter"},
	"an assignment":        {"h", "down", "down", "enter"},
	"images":               {"i"},
	"two images":           {"i", "down", "space", "space"},
	"deploy from home":     {"end", "d"},
	"deploy an image":      {"i", "down", "d"},
	"another image":        {"i", "down", "d", "up", "right"},
	"deploy a node":        {"n", "d"},
	"end jobs":             {"n", "d", "down", "left"},
	"a long note":          slices.Concat([]string{"n", "d", "down", "down", "down", "down", "down"}, each(strings.Repeat("why it has to be ", 8))),
	"power":                {"n", "space", "space", "w", "right", "right"},
	"make ready":           {"enter", "f"},
	"diagnose":             {"enter", "y"},
	"build":                {"i", "down", "b"},
	"change":               {"i", "down", "e"},
	"compare":              {"i", "down", "v"},
	"delete":               {"i", "down", "x"},
	"pause":                {"h", "p"},
	"abort":                {"h", "enter", "a"},
	"help":                 {"?"},
	"the end of the help":  {"?", "end"},
	"the bottom of a plan": {"n", "d", "pgdown"},
}

func TestEveryPageOfTasksFits(t *testing.T) {
	for _, late := range []time.Duration{0, time.Hour} { // While the deployment goes on, and when it has ended.
		read := at(t, &typed{}, late, 80, 24)
		for _, s := range sizes {
			t.Run(fmt.Sprint(late, s), func(t *testing.T) {
				t.Parallel()
				for page, keys := range deskScreens {
					fits(t, page, read, s, false, keys)
					fits(t, page+" in ascii", read, s, true, keys)
				}
			})
		}
	}
}

func TestARolloutOnTheScreen(t *testing.T) {
	m := at(t, &typed{}, 0, 100, 40, "h", "enter")
	text := ansi.Strip(m.draw())
	for _, want := range []string{"t47 deploy", "running", "Started by  kim", "○ waiting", "◐ starting", "▲ failed          1  ▲", "■ ready"} {
		if !strings.Contains(text, want) {
			t.Errorf("no %q in\n%s", want, text)
		}
	}
	// Those that have failed are selected as it opens and say why, and enter lists them.
	if m.selected() != "at:"+string(rollout.Failed) {
		t.Errorf("it opens on %s", m.selected())
	}
	if text := ansi.Strip(m.draw()); !strings.Contains(text, "filesystems: /scratch is not mounted") {
		t.Errorf("no reason in\n%s", text)
	}
	// With a second pane there is what has changed last, the newest first, as far as there is room.
	wide := ansi.Strip(at(t, &typed{}, 0, 124, 40, "h", "enter").draw())
	_, lately, _ := strings.Cut(wide, "Recent")
	var ages []string
	for _, a := range regexp.MustCompile(`\d+ (?:s|min) ago`).FindAllString(lately, -1) {
		ages = append(ages, strings.ReplaceAll(a, " min ago", "m"))
		ages[len(ages)-1] = strings.ReplaceAll(ages[len(ages)-1], " s ago", "s")
	}
	last := time.Duration(0)
	for _, a := range ages {
		d, err := time.ParseDuration(a)
		if err != nil || d < last {
			t.Errorf("%s after %s in\n%s", a, last, wide)
		}
		last = d
	}
	if len(ages) != 8 || !strings.Contains(lately, "c186") {
		t.Errorf("%d of them in\n%s", len(ages), wide)
	}
	if low := ansi.Strip(at(t, &typed{}, 0, 124, 22, "h", "enter").draw()); strings.Contains(low, "Recent") {
		t.Errorf("no room for it in\n%s", low)
	}
	if m = press(m, "enter"); m.page != list || !slices.Equal(m.ids(), []string{"c185"}) {
		t.Errorf("page %d with %v", m.page, m.ids())
	}
	if m = press(m, "esc", "esc", "esc"); m.page != home {
		t.Errorf("page %d", m.page)
	}
}

// Whatever is done from the screen is a command line that somebody could have typed. It is
// first asked what it would do, and enter has it begin.
func TestWhatTheKeysDo(t *testing.T) {
	images := demo.Named(time.Now())
	last := images.Last
	of, _ := recipe(last) // The osimage that it was built from.
	for name, c := range map[string]struct {
		late time.Duration
		keys []string
		want []string
	}{
		"an image for those with the one before": {keys: []string{"i", "down", "d", "enter"}, want: []string{"deploy " + last + " c189,c192,c194-c200 --dry-run", "deploy " + last + " c189,c192,c194-c200 --yes --detach"}},
		"only assigned":                          {keys: []string{"i", "down", "d", "down", "right"}, want: []string{"deploy " + last + " c189,c192,c194-c200 --dry-run", "assign " + last + " c189,c192,c194-c200 --dry-run"}},
		"another image":                          {keys: []string{"n", "d", "up", "right"}, want: []string{"deploy " + last + " c017 --dry-run", "deploy " + images.Before + " c017 --dry-run"}},
		"nodes for the osimage of the builds":    {keys: []string{"i", "d", "c", "enter"}, want: []string{"deploy " + of + " c --dry-run", "deploy " + of + " c --yes --detach"}},
		// It takes the number of nodes that have jobs.
		"jobs that are ended": {keys: []string{"n", "d", "down", "left", "enter", "down", "down", "down", "down", "down", "7", "enter", "backspace", "8", "enter"}, want: []string{"deploy " + last + " c017 --dry-run",
			"deploy " + last + " c017 --dry-run --json", "deploy " + last + " c017 --now 8 --dry-run", "deploy " + last + " c017 --now 8 --yes --detach"}},
		"some that go first": {keys: []string{"n", "d", "down", "down", "5", "down", "2", "down", "right", "right"}, want: []string{"deploy " + last + " c017 --dry-run",
			"deploy " + last + " c017 --fanout 5 --dry-run", "deploy " + last + " c017 --canary 2 --fanout 5 --dry-run", "deploy " + last + " c017 --canary 2 --after-canary go --fanout 5 --dry-run",
			"deploy " + last + " c017 --canary 2 --after-canary stop --fanout 5 --dry-run"}},
		"nobody wrote which": {keys: []string{"n", "d", "backspace", "backspace", "backspace", "backspace", "enter"}, want: []string{"deploy " + last + " c017 --dry-run", "deploy " + last + " c01 --dry-run", "deploy " + last + " c0 --dry-run", "deploy " + last + " c --dry-run"}},
		"several nodes":      {keys: []string{"n", "space", "space", "f", "enter"}, want: []string{"recover c017,c030 --dry-run", "recover c017,c030 --yes --detach"}},
		"restart":            {keys: []string{"enter", "w", "enter"}, want: []string{"power reboot c017 --dry-run", "power reboot c017 --yes --detach"}},
		"off takes a number": {keys: []string{"enter", "w", "left", "enter", "down", "down", "down", "down", "down", "1", "enter"},
			want: []string{"power reboot c017 --dry-run", "power off c017 --dry-run", "power off c017 --expect 1 --detach"}},
		"why it is not there":    {keys: []string{"enter", "y", "enter"}, want: []string{"diagnose c017"}},
		"a new build":            {keys: []string{"i", "down", "b", "h", "i", "enter"}, want: []string{"build " + of + " --dry-run", "build " + of + " --note h --dry-run", "build " + of + " --note hi --dry-run", "build " + of + " --note hi --detach"}},
		"a changed copy":         {keys: []string{"i", "down", "e", "enter", "a", "enter"}, want: []string{"commit " + last + " --install a --dry-run", "commit " + last + " --install a --detach"}},
		"with the one before":    {keys: []string{"i", "down", "down", "v"}, want: []string{"diff " + images.Before}},
		"the last one with that": {keys: []string{"i", "v"}, want: []string{"diff " + last}},
		"two images":             {keys: []string{"i", "down", "space", "down", "space", "v"}, want: []string{"diff " + last + " " + images.Old}},
		"deleted for a yes":      {keys: []string{"i", "down", "x", "enter", "y", "e", "enter", "s", "enter"}, want: []string{"prune " + last + " --dry-run", "prune " + last + " --yes --detach"}},
		"pause":                  {keys: []string{"h", "p", "enter"}, want: []string{"pause t47 --detach"}},
		"abort":                  {keys: []string{"h", "enter", "a", "enter"}, want: []string{"abort t47 --detach"}},
		"do again":               {late: time.Hour, keys: []string{"h", "enter", "t", "enter"}, want: []string{"retry t47 --dry-run", "retry t47 --yes --detach"}},
		"take back":              {late: time.Hour, keys: []string{"h", "enter", "u", "c", "1", "enter"}, want: []string{"rollback t47 --dry-run", "rollback t47 c --dry-run", "rollback t47 c1 --dry-run", "rollback t47 c1 --yes --detach"}},
	} {
		d := &typed{}
		at(t, d, c.late, 80, 24, c.keys...)
		if !slices.Equal(d.lines, c.want) {
			t.Errorf("%s:\ngot  %s\nwant %s", name, strings.Join(d.lines, "\n     "), strings.Join(c.want, "\n     "))
		}
	}
}

// What has begun is on the screen. esc goes back to where somebody was before.
func TestAfterItHasBegun(t *testing.T) {
	m := at(t, &typed{}, 0, 80, 24, "n", "d", "enter")
	if m.page != progress || m.task != "t47" || m.one == nil {
		t.Fatalf("page %d with %s", m.page, m.task)
	}
	if m = press(m, "esc"); m.page != list {
		t.Errorf("page %d", m.page)
	}
	// From the page of a task there is one such page to go back from, and not two.
	if m = press(at(t, &typed{}, time.Hour, 80, 24, "h", "enter", "t", "enter"), "esc"); m.page != tasks {
		t.Errorf("page %d", m.page)
	}
}

// What cannot be done says why, and does not begin.
func TestWhatIsRefused(t *testing.T) {
	d := &typed{exit: 3, says: "xcat-tower: no node needs that"}
	m := at(t, d, 0, 80, 24, "n", "d", "enter", "enter")
	if text := ansi.Strip(m.draw()); len(d.lines) != 1 || !strings.Contains(text, "▲ no node needs that") || strings.Contains(text, "xcat-tower: ") || strings.Contains(text, " enter ") {
		t.Errorf("%q\n%s", d.lines, text)
	}
	// A plan that leaves some nodes out can begin.
	d = &typed{exit: 1}
	if at(t, d, 0, 80, 24, "n", "d", "enter"); len(d.lines) != 2 {
		t.Errorf("%q", d.lines)
	}
}

// Without root there is only the cluster to look at, and each key says so.
func TestWithoutTheRecords(t *testing.T) {
	c := demo.New(time.Now(), 40)
	m := newModel(t.Context(), c, Options{Host: "mn01", Desk: &Desk{Why: reason.New(reason.NotRoot, "")}})
	m.w, m.h = 80, 24
	m = settle(m, m.read())
	for _, k := range []string{"h", "i", "d"} {
		if text := ansi.Strip(press(m, k).draw()); !strings.Contains(text, "this must be run as root") {
			t.Errorf("%s:\n%s", k, text)
		}
	}
	if m = press(m, "h", "esc"); m.page != home {
		t.Errorf("page %d", m.page)
	}
}

// unread are records that cannot be read any more.
type unread struct{ Records }

func (unread) Unended() ([]*store.Task, error) { return nil, errors.New("tasks: permission denied") }

func TestRecordsThatCannotBeRead(t *testing.T) {
	m := at(t, &typed{}, 0, 80, 24, "h")
	m.o.Desk = &Desk{Records: unread{m.o.Desk.Records}, Do: m.o.Desk.Do}
	m = settle(m, m.records())
	if text := ansi.Strip(m.draw()); !strings.Contains(text, "the records could not be read") || !strings.Contains(text, "t47") {
		t.Errorf("got\n%s", text)
	}
}

// What programs write is shown as it is, and cannot move the cursor.
func TestWhatProgramsSaid(t *testing.T) {
	m := at(t, &typed{}, 0, 80, 24, "h", "down", "enter")
	text := ansi.Strip(m.draw())
	for _, want := range []string{"▲ genimage", "No match for argument: lustre-client-2.17", "yum invocation failed"} {
		if !strings.Contains(text, want) {
			t.Errorf("no %q in\n%s", want, text)
		}
	}
	for in, want := range map[string]string{"10%\r50%\r100%\r": "100%", "a\tb\x1b[31mc\x1b[0m\x07": "a bc ", "": ""} {
		if got := clean(in); got != want {
			t.Errorf("%q: got %q, want %q", in, got, want)
		}
	}
	if _, err := m.o.Desk.Records.File("t47", "output.log"); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("got %v", err)
	}
}

func TestQuoted(t *testing.T) {
	if got := quoted([]string{"commit", "a", "-e", "echo 'x' > /etc/y", "--note", ""}); got != `xcat-tower commit a -e 'echo '\''x'\'' > /etc/y' --note ''` {
		t.Errorf("got %s", got)
	}
}

// A sheet says whom it is for, and what holds where nothing is written.
func TestWhatASheetSays(t *testing.T) {
	images := demo.Named(time.Now())
	for name, c := range map[string]struct {
		keys []string
		want []string
		not  []string
	}{
		"build":  {keys: []string{"i", "down", "b"}, want: []string{"Osimage  " + strings.TrimSuffix(images.Last, images.Last[strings.LastIndexByte(images.Last, '.'):]) + " "}},
		"modify": {keys: []string{"i", "down", "e"}, want: []string{"Osimage  " + images.Last}},
		"delete": {keys: []string{"i", "down", "x"}, want: []string{"Osimage  " + images.Last, "Confirm"}},
		"pause":  {keys: []string{"h", "p"}, want: []string{"Task  t47 deploy  " + images.Last}},
		"deploy": {keys: []string{"n", "d"}, want: []string{"At once           default: 25", "Canary nodes      default: 1", "After the canary  default: continue with the rest"}, not: []string{"Confirm"}},
		// Only for a deployment some go first by themselves.
		"roll back":     {keys: []string{"h", "down", "down", "down", "u"}, want: []string{"Task          t44 deploy", "Canary nodes  default: none"}, not: []string{"After the"}},
		"with a canary": {keys: []string{"h", "down", "down", "down", "u", "down", "down", "down", "2"}, want: []string{"Canary nodes      2", "After the canary  default: continue"}},
		"no canary":     {keys: []string{"n", "d", "down", "down", "down", "0"}, want: []string{"Canary nodes  0"}, not: []string{"After the"}},
		// Nothing restarts then.
		"assign": {keys: []string{"n", "d", "down", "right"}, want: []string{"When     ‹ at their next boot"}, not: []string{"At once", "Canary nodes", "After the"}},
		// Until that is written there is nothing to start.
		"end jobs": {keys: []string{"n", "d", "down", "left"}, want: []string{"Confirm           type the number of nodes whose jobs"}, not: []string{" start "}},
	} {
		m := at(t, &typed{}, 0, 100, 40)
		m.o.Desk.Canary, m.o.Desk.Fanout, m.o.Desk.After = 1, 25, "go"
		text := ansi.Strip(press(m, c.keys...).draw())
		for _, want := range c.want {
			if !strings.Contains(text, want) {
				t.Errorf("%s: no %q in\n%s", name, want, text)
			}
		}
		for _, not := range c.not {
			if strings.Contains(text, not) {
				t.Errorf("%s: %q in\n%s", name, not, text)
			}
		}
	}
}

// In the demo nothing begins, which is no mistake. It is said once, however often somebody tries,
// and goes away with the next change.
func TestTheDemoBeginsNothing(t *testing.T) {
	d := &typed{}
	m := at(t, d, 0, 80, 24)
	m.o.Desk.Demo = true
	m = press(m, "n", "d", "enter", "enter")
	text := ansi.Strip(m.draw())
	if len(d.lines) != 1 || m.page != paper || strings.Count(text, "This is a demo") != 1 || !strings.Contains(text, "Canary ") {
		t.Errorf("%q\n%s", d.lines, text)
	}
	if text = ansi.Strip(press(m, "down", "right").draw()); strings.Contains(text, "This is a demo") {
		t.Errorf("it is still there:\n%s", text)
	}
}

// Of a plan with nothing left to do only what went wrong is red.
func TestTheColorsOfAPlan(t *testing.T) {
	d := &typed{exit: 3, says: "deploy  new\n  Nodes  3  n1-n3\n  With jobs  2  will be canceled\nSkipped\n  # n4  already running it\nxcat-tower: it is too many"}
	m := at(t, d, 0, 80, 24, "n", "d")
	color, _, _ := strings.Cut(fg(m.th.Bad, "x"), "x")
	for _, l := range m.sheetText() {
		red := strings.Contains(l, color)
		if plain := ansi.Strip(l); red != (strings.Contains(plain, "canceled") || strings.Contains(plain, "too many")) {
			t.Errorf("red %v: %s", red, plain)
		}
	}
	if text := ansi.Strip(m.draw()); !strings.Contains(text, "▲ it is too many") {
		t.Errorf("got\n%s", text)
	}
}

// What was selected in one list says nothing in the next.
func TestTheSelectionStaysWhereItWasMade(t *testing.T) {
	m := at(t, &typed{}, 0, 80, 24, "n", "space", "space")
	if text := ansi.Strip(m.draw()); !strings.Contains(text, "2 selected") {
		t.Errorf("not said:\n%s", text)
	}
	if m = press(m, "esc", "i"); len(m.chosen) != 0 || strings.Contains(ansi.Strip(m.draw()), "selected") {
		t.Errorf("still %v", m.chosen)
	}
}

// Where there is no field, the keys that move between fields move the text, and nothing breaks.
func TestKeysWithoutAField(t *testing.T) {
	for _, k := range []string{"up", "down", "tab", "shift+tab", "left", "right", "y", "backspace", "pgdown", "pgup"} {
		m := at(t, &typed{exit: 3, says: "Nothing to delete.\nNot deleted\n  - x  assigned to c001-c176"}, 0, 80, 24, "i", "down", "x")
		if m = press(m, k); m.sheet != nil && m.page == paper && m.sheet.value("sure") != "" {
			t.Errorf("%s was written where nobody sees it", k)
		}
	}
}

// Nothing is deleted while a node does not say what it runs. Somebody can vouch for it here too.
func TestVouchingForANode(t *testing.T) {
	d := &typed{exit: 4, says: "xcat-tower: it is not known what these nodes run: c017"}
	m := at(t, d, 0, 80, 24, "i", "down", "x")
	if text := ansi.Strip(m.draw()); !strings.Contains(text, "Ignore nodes  ") || strings.Contains(text, "Confirm") {
		t.Fatalf("got\n%s", text)
	}
	d.exit, d.says = 0, "To delete\n  x"
	press(m, "c", "0", "1", "7", "down", "y", "e", "s", "enter")
	if last := d.lines[len(d.lines)-1]; !strings.HasSuffix(last, " --without c017 --yes --detach") {
		t.Errorf("got %q", d.lines)
	}
}

// What was confirmed for some nodes is not confirmed for others.
func TestAConfirmationIsForWhatWasShown(t *testing.T) {
	for name, c := range map[string]struct{ keys, then []string }{
		"jobs": {[]string{"n", "d", "down", "left", "down", "down", "down", "down", "down", "8"}, []string{"up", "up", "up", "up", "up", "up", "backspace", "8"}},
		"off":  {[]string{"enter", "w", "left", "down", "down", "down", "down", "down", "1"}, []string{"up", "up", "up", "up", "backspace", "8"}},
	} {
		m := at(t, &typed{}, 0, 80, 30, c.keys...)
		if !m.sheet.can() {
			t.Fatalf("%s: it was confirmed, and cannot start\n%s", name, ansi.Strip(m.draw()))
		}
		if m = press(m, c.then...); m.sheet.can() {
			t.Errorf("%s: it can start with %q", name, m.sheet.typed())
		}
	}
}

// Whatever the window is like, nobody starts what they cannot read, and its end can be reached.
func TestThePlanIsAlwaysThere(t *testing.T) {
	for name, keys := range map[string][]string{
		"one":       {"n", "d"},
		"nine":      {"i", "down", "d"},
		"nine, now": {"i", "down", "d", "down", "left", "down", "down", "down", "down", "down", "8"},
		"off, now":  {"enter", "w", "left", "down", "down", "right", "down", "down", "down", "8", "down", "1"},
		"roll back": {"h", "down", "down", "down", "u"},
	} {
		for _, w := range []int{60, 80, 128} {
			for h := 16; h <= 30; h += 2 {
				m := at(t, &typed{}, 0, w, h, keys...)
				text := ansi.Strip(m.draw())
				if lines := strings.Split(text, "\n"); len(lines) != h || !m.sheet.can() {
					t.Fatalf("%s, %dx%d: %d lines, can start: %v", name, w, h, len(lines), m.sheet.can())
				}
				_, plan, _ := strings.Cut(text, " Plan ")
				seen := 0
				for _, l := range m.sheetText() {
					if l = strings.TrimSpace(ansi.Strip(l)); l != "" && strings.Contains(plan, l) {
						seen++
					}
				}
				if seen < 3 {
					t.Errorf("%s, %dx%d: %d lines of the plan are there\n%s", name, w, h, seen, text)
				}
				at := m.sheet.fields[m.sheet.at].label
				if !strings.Contains(text, at+" ") {
					t.Errorf("%s, %dx%d: the field %q is not there\n%s", name, w, h, at, text)
				}
				for range 40 {
					m = press(m, "pgdown")
				}
				all := m.sheetText()
				last := strings.TrimSpace(ansi.Strip(all[len(all)-1]))
				if text = ansi.Strip(m.draw()); !strings.Contains(text, last) || strings.Contains(text, "more below") {
					t.Errorf("%s, %dx%d: the end %q is not there\n%s", name, w, h, last, text)
				}
			}
		}
	}
}
