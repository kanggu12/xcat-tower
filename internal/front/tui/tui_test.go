package tui

import (
	"context"
	"errors"
	"fmt"
	"image/color"
	"maps"
	"math"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/colorprofile"
	"github.com/charmbracelet/x/ansi"

	"github.com/kanggu12/xcat-tower/internal/core/cluster"
	"github.com/kanggu12/xcat-tower/internal/core/fact"
	"github.com/kanggu12/xcat-tower/internal/core/state"
	"github.com/kanggu12/xcat-tower/internal/engine/demo"
	"github.com/kanggu12/xcat-tower/internal/engine/doctor"
	"github.com/kanggu12/xcat-tower/internal/engine/look"
	"github.com/kanggu12/xcat-tower/internal/front/words"
)

// screens are the pages and states, by the keys that reach them.
var screens = map[string][]string{
	"home":           nil,
	"an image":       {"end"},
	"a look":         {"down"},
	"groups":         {"g", "end"},
	"nodes":          {"n"},
	"last node":      {"n", "end"},
	"by jobs":        {"n", "s", "s", "s"},
	"looking for":    {"/", "g", "p", "u"},
	"nothing found":  {"/", "z", "enter"},
	"nodes of image": {"end", "enter"},
	"node":           {"enter"},
	"checks":         {"c"},
	"help":           {"?"},
	"help end":       {"?", "end"},
}

var sizes = [][2]int{{60, 16}, {80, 24}, {100, 30}, {109, 20}, {110, 24}, {120, 40}, {200, 50}}

// broken cannot be read.
type broken struct{ *demo.Cluster }

func (broken) Nodes(context.Context) ([]cluster.Node, error) {
	return nil, errors.New("lsdef did not finish in 30s")
}

// empty has no nodes.
type empty struct{ *demo.Cluster }

func (empty) Nodes(context.Context) ([]cluster.Node, error) { return nil, nil }

// TestEveryScreenFits draws every page at many sizes, with both sets of
// signs. Each has to fill the screen and no more.
func TestEveryScreenFits(t *testing.T) {
	for name, src := range map[string]doctor.Source{
		"one": demo.New(time.Now(), 1), "some": demo.New(time.Now(), 40), "many": demo.New(time.Now(), 2000),
		"broken": broken{demo.New(time.Now(), 40)}, "empty": empty{demo.New(time.Now(), 40)},
	} {
		read := open(t, src, 80, 24)
		for _, s := range sizes {
			t.Run(fmt.Sprint(name, s), func(t *testing.T) {
				t.Parallel()
				for page, keys := range screens {
					fits(t, page, read, s, false, keys)
					fits(t, page+" in ascii", read, s, true, keys)
				}
			})
		}
	}
}

// fits draws one page of a cluster that was read, and checks what every page has to be.
func fits(t *testing.T, name string, m model, s [2]int, ascii bool, keys []string) {
	t.Helper()
	m.w, m.h, m.o.ASCII, m.sel, m.at = s[0], s[1], ascii, map[page]string{}, map[page]int{}
	m.kept = &picks{}
	text := ansi.Strip(press(m, keys...).View().Content)
	lines := strings.Split(text, "\n")
	if len(lines) != s[1] {
		t.Errorf("%s: %d lines", name, len(lines))
	}
	for i, l := range lines {
		if ansi.StringWidth(l) != s[0] {
			t.Errorf("%s: line %d is %d wide: %q", name, i, ansi.StringWidth(l), l)
		}
		if ascii && words.T("key.help") == "help" && strings.ContainsFunc(l, func(r rune) bool { return r > 126 }) {
			t.Errorf("%s: line %d is not plain: %q", name, i, l)
		}
	}
	if !strings.Contains(lines[0], "xcat-tower") {
		t.Errorf("%s: no name in %q", name, lines[0])
	}
	if last := lines[len(lines)-1]; !strings.Contains(last, " esc ") && !strings.Contains(last, " q ") {
		t.Errorf("%s: no way out in %q", name, last)
	}
}

// open is the screen after everything was read.
func open(t *testing.T, src doctor.Source, w, h int, keys ...string) model {
	t.Helper()
	m := newModel(t.Context(), src, Options{Host: "mn01"})
	m.w, m.h = w, h
	m = settle(m, m.read())
	return press(m, keys...)
}

func press(m model, keys ...string) model {
	for _, k := range keys {
		next, cmd := m.Update(key(k))
		m = settle(next.(model), cmd)
	}
	return m
}

// far has the boot files of its nodes on machines that xCAT does not have as nodes.
type far struct{ *demo.Cluster }

func (f far) Site(ctx context.Context) (map[string]string, error) {
	site, err := f.Cluster.Site(ctx)
	site = maps.Clone(site)
	site["sharedtftp"] = "0"
	return site, err
}

func (f far) Nodes(ctx context.Context) ([]cluster.Node, error) {
	all, err := f.Cluster.Nodes(ctx)
	all = slices.Clone(all)
	for i := range all {
		all[i].ServiceNode = "tftp" + strconv.Itoa(1+i%2)
	}
	return all, err
}

func (far) Here(context.Context, string) bool { return false }

// That the next boots are not known is said on every width, and takes no room from
// the scheduler.
func TestBootFilesThatWereNotRead(t *testing.T) {
	for _, w := range []int{80, 120, 160, 200} {
		text := ansi.Strip(open(t, far{demo.New(time.Now(), 50)}, w, 24).draw())
		if !strings.Contains(text, "oot files not read") {
			t.Errorf("%d wide:\n%s", w, text)
		}
		if w >= 160 && !strings.Contains(text, "Slurm: jobs on") {
			t.Errorf("%d wide, and nothing about the scheduler:\n%s", w, text)
		}
	}
}

func TestTheCursorGoesThroughEverythingAndBack(t *testing.T) {
	for _, s := range [][2]int{{80, 24}, {60, 16}, {150, 40}} {
		m := open(t, demo.New(time.Now(), 200), s[0], s[1])
		ids := m.ids()
		for i, id := range ids {
			if m.selected() != id {
				t.Fatalf("%v: row %d is %s, want %s", s, i, m.selected(), id)
			}
			// It can be seen, wherever it is.
			if !slices.ContainsFunc(m.rows(), func(r row) bool { return r.id == id }) || !strings.Contains(m.draw(), "▌") {
				t.Errorf("%v: %s is not on the screen\n%s", s, id, ansi.Strip(m.draw()))
			}
			m = press(m, "down")
		}
		if m = press(m, "home"); m.selected() != ids[0] {
			t.Errorf("%v: home is %s", s, m.selected())
		}
	}
}

func TestOpeningAndGoingBack(t *testing.T) {
	m := open(t, demo.New(time.Now(), 200), 80, 24, "down", "enter")
	// Four nodes for one reason: the list has just them.
	if ids := m.ids(); m.page != list || !slices.Equal(ids, []string{"c030", "c031", "c032", "c033"}) {
		t.Fatalf("page %d with %v", m.page, ids)
	}
	if m = press(m, "down", "enter"); m.page != single || m.node != "c031" {
		t.Fatalf("page %d, node %s", m.page, m.node)
	}
	if m = press(m, "esc"); m.page != list || m.selected() != "c031" {
		t.Errorf("page %d on %s", m.page, m.selected())
	}
	if m = press(m, "esc"); m.page != home || !strings.HasPrefix(m.selected(), "look:different:") {
		t.Errorf("page %d on %s", m.page, m.selected())
	}
	if m = press(m, "esc"); m.page != home {
		t.Error("esc left the first page")
	}
	if m = press(m, "end", "enter"); len(m.ids()) != 16 || m.pick.kind != "image" {
		t.Errorf("the last image opens %+v with %d nodes", m.pick, len(m.ids()))
	}
}

func TestFinding(t *testing.T) {
	m := open(t, demo.New(time.Now(), 200), 80, 24, "/", "G", "P", "U", "1")
	if ids := m.ids(); len(ids) != 10 || !m.finding { // gpu10 to gpu19.
		t.Errorf("got %v", ids)
	}
	// While words are typed the letters are no keys.
	if m = press(m, "q", "backspace", "backspace", "enter"); m.find != "GPU" || m.finding || len(m.ids()) != 20 {
		t.Errorf("find %q, %d nodes", m.find, len(m.ids()))
	}
	if m = press(m, "esc"); m.page != list || m.find != "" || len(m.ids()) != 222 {
		t.Errorf("page %d, find %q, %d nodes", m.page, m.find, len(m.ids()))
	}
}

func TestSorting(t *testing.T) {
	m := open(t, demo.New(time.Now(), 200), 80, 24, "n")
	if ids := m.ids(); ids[0] != "c017" || ids[5] != "c041" || ids[6] != "gpu08" || ids[7] != "gpu05" || ids[10] != "c023" || ids[11] != "c001" {
		t.Errorf("what needs a look first: %v", ids[:12])
	}
	if m = press(m, "s"); m.ids()[0] != "c001" || m.ids()[221] != "sn2" {
		t.Error("by name")
	}
	if m = press(m, "s"); m.ids()[0] != "c030" {
		t.Errorf("last started first: %v", m.ids()[:5])
	}
}

// changing is a cluster that is another one at each reading.
type changing struct {
	*demo.Cluster
	fails []bool // Of each reading.
}

func (c *changing) Nodes(ctx context.Context) ([]cluster.Node, error) {
	fail := c.fails[0]
	if c.fails = c.fails[1:]; fail {
		return nil, errors.New("lsdef did not finish in 30s")
	}
	return c.Cluster.Nodes(ctx)
}

func TestReadingAgain(t *testing.T) {
	src := &changing{demo.New(time.Now(), 200), []bool{false, true, false}}
	m := open(t, src, 80, 24, "n", "end")
	last := m.selected()
	m = press(m, "r")
	// It says what went wrong. What was read before is behind it, and says how old it is.
	if text := ansi.Strip(m.draw()); !strings.Contains(text, "lsdef did not finish in 30s") || !strings.Contains(text, "what was read") {
		t.Errorf("got\n%s", text)
	}
	m = press(m, "esc")
	if text := ansi.Strip(m.draw()); m.page != list || m.selected() != last || !strings.Contains(text, "from ") {
		t.Errorf("on %s\n%s", m.selected(), text)
	}
	if m = press(m, "r"); m.err != nil || m.selected() != last {
		t.Errorf("%v, on %s", m.err, m.selected())
	}
}

func TestWhatAnOlderReadingSaysIsDropped(t *testing.T) {
	m := open(t, demo.New(time.Now(), 40), 80, 24)
	was := m.view
	next, cmd := m.Update(viewMsg{round: m.round - 1, view: &look.View{}, done: true})
	if m = next.(model); m.view != was || cmd != nil {
		t.Error("it was taken")
	}
}

// slow is a cluster whose nodes answer in two parts, and then no more.
type slow struct {
	*demo.Cluster
	part chan map[string]fact.Of[state.Running]
}

func (s slow) Running(ctx context.Context, names []string, heard func(map[string]fact.Of[state.Running])) map[string]fact.Of[state.Running] {
	all := s.Cluster.Running(ctx, names, nil)
	some := map[string]fact.Of[state.Running]{}
	for _, n := range names[:10] {
		some[n] = all[n]
	}
	heard(some)
	<-s.part
	return all
}

func TestTheFirstReadingFillsTheScreen(t *testing.T) {
	src := slow{demo.New(time.Now(), 40), make(chan map[string]fact.Of[state.Running])}
	m := newModel(t.Context(), src, Options{})
	m.w, m.h = 80, 24
	cmd := m.read()
	for {
		next, c := m.Update(cmd())
		if m, cmd = next.(model), c; m.view != nil && m.view.Nodes[0].State != state.Unread {
			break
		}
	}
	text := ansi.Strip(m.draw())
	for _, want := range []string{"10 of 50 nodes read", "Reading what the nodes run", "match 10", "not read yet 40"} {
		if !strings.Contains(text, want) {
			t.Errorf("%q is not in\n%s", want, text)
		}
	}
	close(src.part)
	if m = settle(m, cmd); !m.whole || m.reading {
		t.Error("it did not end")
	}
}

func TestClicking(t *testing.T) {
	m := open(t, demo.New(time.Now(), 200), 150, 40)
	click := func(x, y int) {
		next, _ := m.Update(tea.MouseClickMsg{X: x, Y: y, Button: tea.MouseLeft})
		m = next.(model)
	}
	click(10, 8) // The second row of what needs a look: below the title, the band, its lines and the heading.
	if !strings.HasPrefix(m.selected(), "look:different:") || m.page != home {
		t.Fatalf("page %d on %s", m.page, m.selected())
	}
	click(120, 8) // The second pane has nothing to click.
	click(10, 6)  // Nor has a heading.
	click(10, 3)  // Nor the band.
	if m.page != home {
		t.Fatal("it opened something")
	}
	if click(10, 8); m.page != list {
		t.Error("the second click did not open it")
	}
	// A key on the last line is pressed where it stands, by its cap or by its word.
	at := func(word string) int { return ansi.StringWidth(strings.Split(ansi.Strip(m.keys()), word)[0]) }
	if click(at("back"), 39); m.page != home {
		t.Errorf("back opened page %d", m.page)
	}
	if click(at(" ? "), 39); m.page != help {
		t.Errorf("? opened page %d", m.page)
	}
	if click(at("back"), 39); m.page != home {
		t.Errorf("back opened page %d", m.page)
	}
	if click(at("nodes")-5, 39); m.page != home { // Between two of them.
		t.Errorf("a gap opened page %d", m.page)
	}
}

// The title has the cat, the name, the machine and the page, on one line or on two.
func TestTheTitle(t *testing.T) {
	src := demo.New(time.Now(), 200)
	first := func(m model, n int) string { return strings.Join(strings.Split(ansi.Strip(m.draw()), "\n")[:n], "\n") }
	has := func(got string, want ...string) {
		t.Helper()
		for _, w := range want {
			if !strings.Contains(got, w) {
				t.Errorf("%q is not in\n%s", w, got)
			}
		}
	}
	m := open(t, src, 120, 40)
	has(first(m, 3), " ▀▄▄▄▄▀  xcat-tower", " █▄██▄█  mn01  ·  xCAT ", "222 nodes \n", "just now \n ───")
	has(first(press(m, "n"), 3), "mn01  ·  Nodes  ", "problems first  ·  just now")
	has(first(press(m, "?"), 3), "mn01  ·  Help  ")
	has(first(open(t, src, 60, tall), 2), "mn01  ·  xCAT ") // Two lines are enough on the narrowest screen, too.
	has(first(open(t, src, 80, 24), 2), " ▙▟ xcat-tower", "  ·  mn01  ", "222 nodes  ·  just now \n ───")
	// Without colors the two halves are one, and no pixel is lost with what was behind it.
	m.profile = colorprofile.Ascii
	has(first(m, 3), " █▄▄▄▄█  xcat-tower")
	m.o.ASCII = true
	has(first(m, 3), ` /\__/\  xcat-tower`, " | oo |  mn01")
	// The whole tower stands on the pages with few words, and beside the keys of the help.
	m.o.ASCII, m.view, m.whole, m.reading = false, nil, false, true
	has(ansi.Strip(m.draw()), " ██████████ ", "Reading xCAT")
	has(ansi.Strip(press(open(t, src, 130, 44), "?").draw()), "▄▄▄▄▄▄▄▄▄▄▄▄▄▄")
	if text := ansi.Strip(press(open(t, src, 110, 44), "?").draw()); strings.Contains(text, "▄▄▄▄▄▄▄") {
		t.Errorf("the tower is where it has no room:\n%s", text)
	}
}

// The band has every node of the page, and each of its states at least once.
func TestTheBand(t *testing.T) {
	m := open(t, demo.New(time.Now(), 200), 120, 40)
	lines := strings.Split(ansi.Strip(m.draw()), "\n")
	if got := strings.Count(lines[3], "▌"); got != 118 || !strings.Contains(lines[4], "■ match 209") || !strings.Contains(lines[4], "▲ no answer 1") {
		t.Errorf("%d strokes, then %q", got, lines[4])
	}
	// A list counts the nodes that are on it, and those that are looked for.
	if text := ansi.Strip(press(m, "/", "g", "p", "u").draw()); !strings.Contains(text, "■ match 16   ○ reboot pending 4\n") && !strings.Contains(text, "■ match 16   ○ reboot pending 4 ") {
		t.Errorf("got\n%s", text)
	}
	// Without colors its cells are the signs.
	m.profile = colorprofile.Ascii
	if line := strings.Split(ansi.Strip(m.draw()), "\n")[3]; strings.Contains(line, "▌") || !strings.HasSuffix(strings.TrimSpace(line), "▲") || !strings.Contains(line, "○") {
		t.Errorf("got %q", line)
	}
	for _, c := range []struct {
		counts []int
		w      int
		want   []int
	}{{[]int{1, 1}, 10, []int{5, 5}}, {[]int{1000, 0, 1}, 10, []int{9, 0, 1}}, {[]int{0, 0}, 10, []int{0, 0}}, {[]int{2, 1}, 10, []int{7, 3}}} {
		if got := share(c.counts, c.w); !slices.Equal(got, c.want) {
			t.Errorf("%v in %d: got %v", c.counts, c.w, got)
		}
	}
}

// The line beside a list says which part of it is on the screen.
func TestWhereAListIs(t *testing.T) {
	heavy := func(m model) (from, n int) {
		from = -1
		for i, l := range m.between(m.rows()) {
			if strings.Contains(l, "┃") {
				if n++; from < 0 {
					from = i
				}
			}
		}
		return from, n
	}
	for _, w := range []int{80, 150} {
		m := open(t, demo.New(time.Now(), 2000), w, 40, "n")
		if from, n := heavy(m); from != 0 || n != 1 {
			t.Errorf("%d wide, at the top: %d from %d", w, n, from)
		}
		if from, n := heavy(press(m, "end")); from != m.body()-1 || n != 1 {
			t.Errorf("%d wide, at the end: %d from %d of %d", w, n, from, m.body())
		}
		if from, _ := heavy(press(m, "/", "c", "0", "1", "7")); from != -1 {
			t.Errorf("%d wide: a list that is all there has one at %d", w, from)
		}
	}
}

// Text can be read on whatever background a terminal has, and on the selected row and the
// keys that are laid over it.
func TestContrast(t *testing.T) {
	light := func(c color.Color) float64 {
		r, g, b, _ := c.RGBA()
		of := func(v uint32) float64 {
			x := float64(v) / 65535
			if x <= 0.04045 {
				return x / 12.92
			}
			return math.Pow((x+0.055)/1.055, 2.4)
		}
		return 0.2126*of(r) + 0.7152*of(g) + 0.0722*of(b)
	}
	ratio := func(a, b color.Color) float64 {
		x, y := light(a), light(b)
		return (max(x, y) + 0.05) / (min(x, y) + 0.05)
	}
	for ground, dark := range map[string]bool{"#000000": true, "#101216": true, "#1E1E1E": true, "#002B36": true, "#FFFFFF": false, "#FDF6E3": false} {
		th := NewTheme(dark).Over(lipgloss.Color(ground))
		for name, c := range map[string]color.Color{"ink": th.Ink, "muted": th.Muted, "mark": th.Mark, "move": th.Move, "wait": th.Wait, "bad": th.Bad} {
			for on, bg := range map[string]color.Color{"the ground": th.Ground, "the selected row": th.Selected} {
				if r := ratio(c, bg); r < 4.5 {
					t.Errorf("%s: %s on %s has %.1f", ground, name, on, r)
				}
			}
		}
		if r := ratio(th.Faint, th.Ground); r < 4 {
			t.Errorf("%s: faint has %.1f", ground, r)
		}
		if r := min(ratio(th.Ink, th.Key), ratio(th.Ground, th.Mark)); r < 4.5 {
			t.Errorf("%s: a key has %.1f", ground, r)
		}
		if r := ratio(th.Fine, th.Ground); r < 3 { // It is no text.
			t.Errorf("%s: a node has %.1f", ground, r)
		}
	}
}

func TestBars(t *testing.T) {
	m := newModel(t.Context(), demo.New(time.Now(), 1), Options{})
	for _, c := range []struct {
		counts map[state.State]int
		want   string
	}{
		// A few have a cell each.
		{map[state.State]int{state.Same: 5}, "▮▮▮▮▮       "},
		// One among many has a cell all the same.
		{map[state.State]int{state.Same: 1899, state.NoAnswer: 1}, "▮▮▮▮▮▮▮▮▮▮▮▲"},
		{map[state.State]int{state.Same: 1, state.Reboot: 1}, "▮○          "},
		{map[state.State]int{state.Same: 50, state.Reboot: 50}, "▮▮▮▮▮▮○○○○○○"},
		{map[state.State]int{state.Same: 5000, state.Disk: 1, state.Booting: 1, state.Settings: 1, state.Reboot: 1, state.Off: 1, state.Unknown: 1,
			state.Different: 1, state.Misplaced: 1, state.NoAnswer: 1, state.Unassigned: 1, state.Unread: 1}, "▮·◐○○□?▲▲▲··"},
	} {
		all := 0
		for _, n := range c.counts {
			all += n
		}
		if got := ansi.Strip(m.bar(c.counts, all, 12)); got != c.want {
			t.Errorf("%v: got %s", c.counts, got)
		}
	}
}

func TestShortNames(t *testing.T) {
	v := &look.View{Images: map[string]look.Image{}}
	for name, profile := range map[string]string{"a-compute.20261201-1": "compute", "b-gpu": "gpu", "c-login": "login", "d-login": "login", "e": ""} {
		v.Images[name] = look.Image{Image: cluster.Image{Name: name, Profile: profile}}
		v.Nodes = append(v.Nodes, look.Node{Node: cluster.Node{Name: name, Assigned: name}})
	}
	short := shortNames(v)
	// Two with the same profile are told apart by their whole names.
	for name, want := range map[string]string{"a-compute.20261201-1": "compute 20261201-1", "b-gpu": "gpu", "c-login": "c-login", "d-login": "d-login", "e": "e"} {
		if short[name] != want {
			t.Errorf("%s: got %q", name, short[name])
		}
	}
}

func TestFolded(t *testing.T) {
	for _, c := range []struct {
		text string
		w    int
		want string
	}{
		{"short", 20, "short"},
		{"0 jobs  Not responding [slurm@2026-12-24T20:39:15]", 30, "0 jobs  Not responding|[slurm@2026-12-24T20:39:15]"},
		{"rocky9.6-x86_64-netboot-compute.20261218-1", 41, "rocky9.6-x86_64-netboot-compute.|20261218-1"},
		{"/install/netboot/rocky9.9/x86_64/compute", 30, "/install/netboot/rocky9.9/|x86_64/compute"},
		{"rocky9.6-x86_64-netboot-compute.20261218-1", 26, "rocky9.6-x86_64-netboot-|compute.20261218-1"},
		{"/install/netboot/rocky9.6-x86_64", 27, "/install/netboot/|rocky9.6-x86_64"},
		{"one-very-long-word", 10, "one-very-|long-word"},
		{"abcdefghijkl", 5, "abcde|fghij|kl"},
		{"배정된 이미지로 떠 있음", 14, "배정된|이미지로 떠|있음"},
		{"가나다라마", 5, "가나|다라|마"},
		{"", 5, ""},
	} {
		if got := strings.Join(folded(c.text, c.w), "|"); got != c.want {
			t.Errorf("%q in %d: got %q", c.text, c.w, got)
		}
	}
}

// What somebody pastes is typed, where something can be typed.
func TestPasting(t *testing.T) {
	src := demo.New(time.Now(), 40)
	paste := func(m model, text string) model {
		next, cmd := m.Update(tea.PasteMsg{Content: text})
		return settle(next.(model), cmd)
	}
	if m := paste(open(t, src, 80, 24, "/"), "c00\n"); m.find != "c00" {
		t.Errorf("it looks for %q", m.find)
	}
	if m := paste(open(t, src, 80, 24, "n"), "q"); m.page != list || m.find != "" {
		t.Error("it was taken for a key")
	}
	d := &typed{}
	m := paste(at(t, d, 0, 80, 24, "i", "b"), "the new\r\ndriver\n")
	if got := m.sheet.value("note"); got != "the new driver" {
		t.Errorf("the note is %q", got)
	}
	m = paste(at(t, d, 0, 80, 24, "enter", "w", "down", "backspace", "backspace", "backspace", "backspace"), "c001\nc002\n")
	if got := m.sheet.value("nodes"); got != "c001,c002" {
		t.Errorf("the nodes are %q", got)
	}
}

// A pasted word is no key, whatever it says, and the lines of a script do one after the other.
func TestPastingWords(t *testing.T) {
	for _, word := range []string{"enter", "esc", "down", "tab", "q", "ctrl+c", "backspace"} {
		m := open(t, demo.New(time.Now(), 40), 80, 24, "/")
		next, _ := m.Update(tea.PasteMsg{Content: word})
		if m = next.(model); !m.finding || m.find != word {
			t.Errorf("%s: it looks for %q", word, m.find)
		}
		m = at(t, &typed{}, 0, 80, 24, "i", "b")
		next, _ = m.Update(tea.PasteMsg{Content: word})
		if m = next.(model); m.page != paper || m.sheet.value("note") != word {
			t.Errorf("%s: the note is %q", word, m.sheet.value("note"))
		}
	}
	for text, want := range map[string]string{
		"# the new driver\ndnf -y install kmod-x\r\n\nsystemctl enable x\n": "dnf -y install kmod-x; systemctl enable x",
		"make && \\\n  make install":                                        "make && make install",
		"make &&\nmake install":                                             "make && make install",
		"cat /a |\nsort > /b":                                               "cat /a | sort > /b",
		"for i in a b; do\n\ttouch /$i\ndone":                               "for i in a b; do touch /$i; done",
		"echo sudo\nid":                                                     "echo sudo; id",
		"# nothing\n":                                                       "",
		"dnf -y install kmod-x  # the new driver\nsystemctl enable x":       "dnf -y install kmod-x; systemctl enable x",
		"echo 'a # b' \"c # d\" e#f \\# $#  # g\nid":                        `echo 'a # b' "c # d" e#f \# $#; id`,
		"sleep 5 &\nid":                                                     "sleep 5 & id",
		"echo do\nid":                                                       "echo do; id",
		"if true\nthen\n\tid\nelse\n\tls\nfi":                               "if true; then id; else ls; fi",
		"cat <<<\"$x\" > /a\nid":                                            "cat <<<\"$x\" > /a; id",
		"make \\\n  install # all of it\nid":                                "make install; id",
	} {
		m := at(t, &typed{}, 0, 80, 24, "i", "e", "down")
		next, _ := m.Update(tea.PasteMsg{Content: text})
		if got := next.(model).sheet.value("run"); got != want {
			t.Errorf("%q: it runs %q", text, got)
		}
	}
}

// One line cannot say what some scripts do. The field stays as it was, and nothing begins.
func TestPastingWhatDoesNotFit(t *testing.T) {
	for _, text := range []string{
		"cat > /a <<EOF\nb\nEOF",
		"printf 'a\nb\n'",
		"echo \"a\nb\"\nid",
		"echo a \\\n# b\n  c",
	} {
		d := &typed{}
		m := at(t, d, 0, 100, 24, "i", "e", "down", "i", "d")
		next, cmd := m.Update(tea.PasteMsg{Content: text})
		if m = settle(next.(model), cmd); m.sheet.value("run") != "id" || !strings.Contains(ansi.Strip(m.draw()), "--script FILE") {
			t.Errorf("%q: it runs %q\n%s", text, m.sheet.value("run"), ansi.Strip(m.draw()))
		}
		if m = press(m, "enter"); m.sheet.doing || m.sheet.can() {
			t.Errorf("%q: it begins", text)
		}
		// Whoever writes on is asked again.
		if m = press(m, "x"); m.sheet.value("run") != "idx" || strings.Contains(ansi.Strip(m.draw()), "--script FILE") {
			t.Errorf("%q: then it says\n%s", text, ansi.Strip(m.draw()))
		}
	}
}

// A window can become too small for anything while a page is open. Then nothing is drawn, and
// what somebody types does nothing that they cannot see.
func TestSmallWindows(t *testing.T) {
	for _, page := range []string{"?", "c"} {
		for _, w := range []int{59, 53, 40, 20, 5, 1} {
			m := open(t, demo.New(time.Now(), 40), 80, 24, page)
			next, _ := m.Update(tea.WindowSizeMsg{Width: w, Height: 24})
			m = press(next.(model), "down", "end")
			for _, msg := range []tea.Msg{tea.MouseWheelMsg{Button: tea.MouseWheelDown}, tea.MouseClickMsg{X: 1, Y: 23, Button: tea.MouseLeft}} {
				next, _ = m.Update(msg)
				m = next.(model)
			}
			m.draw()
			_ = append(m.helpLines(), m.checkLines()...) // Also of no use, and to its end.
			if m.scroll != 0 {
				t.Errorf("%s in %d: it has gone to %d", page, w, m.scroll)
			}
		}
	}
	m := at(t, &typed{}, 0, 80, 24, "i", "b")
	next, _ := m.Update(tea.WindowSizeMsg{Width: 40, Height: 24})
	if m = press(next.(model), "enter", "esc", "q"); m.page != paper || m.sheet.doing {
		t.Error("something was done that nobody has seen")
	}
}

// Each page begins at its beginning.
func TestTheHelpScrollsNothingElse(t *testing.T) {
	m := press(open(t, demo.New(time.Now(), 40), 80, 16, "c"), "?", "end", "esc")
	if m.page != checks || m.scroll != 0 {
		t.Errorf("page %v begins at %d", m.page, m.scroll)
	}
}

// The checks end with the names of nodes, and nobody can do anything without those.
func TestTheChecksAreWhole(t *testing.T) {
	m := open(t, demo.New(time.Now(), 200), 60, 24, "c")
	text := strings.Join(m.checkLines(), "\n")
	if strings.Contains(text, "…") || len(m.checkLines()) <= len(m.all) {
		t.Errorf("it is cut off:\n%s", ansi.Strip(text))
	}
	for _, l := range m.checkLines() {
		if ansi.StringWidth(l) > 60 {
			t.Errorf("%d wide: %s", ansi.StringWidth(l), ansi.Strip(l))
		}
	}
	m = open(t, demo.New(time.Now(), 200), 60, 16, "c")
	m = press(m, "down", "down")
	if m.text() > m.body() && m.scroll == 0 {
		t.Error("the rest of it cannot be read")
	}
}

// All of the help is on a screen of the usual size. A smaller one says that there is
// more.
func TestTheHelpFits(t *testing.T) {
	m := open(t, demo.New(time.Now(), 20), 80, 24, "?")
	for _, l := range m.helpLines() {
		if ansi.StringWidth(l) > 79 {
			t.Errorf("%d wide: %s", ansi.StringWidth(l), ansi.Strip(l))
		}
		if strings.Contains(l, "…") {
			t.Errorf("cut off: %s", ansi.Strip(l))
		}
	}
	if all := len(m.helpLines()); all > m.body() || strings.Contains(m.keys(), words.T("key.more")) {
		t.Errorf("%d lines in %d", all, m.body())
	}
	m = open(t, demo.New(time.Now(), 20), 80, 20, "?")
	if !strings.Contains(m.keys(), words.T("key.more")) {
		t.Errorf("%q does not say that there is more", ansi.Strip(m.keys()))
	}
}

// A field that is not there now adds nothing to the command line, whatever was put in it before.
func TestAFieldThatIsHiddenHasNothing(t *testing.T) {
	d := &typed{}
	m := at(t, d, 0, 100, 40, "n", "d", "down", "down", "down", "2", "down", "right", "right")
	if got := strings.Join(m.sheet.typed(), " "); !strings.HasSuffix(got, " --canary 2 --after-canary stop") {
		t.Errorf("%q", got)
	}
	m = press(m, "up", "backspace", "0")
	if got := strings.Join(m.sheet.typed(), " "); !strings.HasSuffix(got, " --canary 0") {
		t.Errorf("%q", got)
	}
}

// Where there is no room for a sentence or a whole name on the first page, which image it is stays.
func TestTheImageStaysInSight(t *testing.T) {
	cut := regexp.MustCompile(`\d…|com\w*…|compute 2\w*…`)
	for w := 80; w <= 160; w += 4 {
		if text := ansi.Strip(at(t, &typed{}, 0, w, 36).draw()); cut.MatchString(text) {
			t.Errorf("%d columns: %q\n%s", w, cut.FindString(text), text)
		}
	}
}
