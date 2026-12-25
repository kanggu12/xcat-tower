package tui

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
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
	text := ansi.Strip(press(m, keys...).draw())
	lines := strings.Split(text, "\n")
	if len(lines) != s[1] {
		t.Errorf("%s: %d lines", name, len(lines))
	}
	for i, l := range lines {
		if ansi.StringWidth(l) != s[0] {
			t.Errorf("%s: line %d is %d wide: %q", name, i, ansi.StringWidth(l), l)
		}
		if ascii && words.T("key.help") == "help" && strings.ContainsFunc(strings.ReplaceAll(l, "…", ""), func(r rune) bool { return r > 126 }) {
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
	click(10, 4) // The second row of what needs a look: below the header, its rule and the title.
	if !strings.HasPrefix(m.selected(), "look:different:") || m.page != home {
		t.Fatalf("page %d on %s", m.page, m.selected())
	}
	click(120, 4) // The second pane has nothing to click.
	click(10, 2)  // Nor has a title.
	if m.page != home {
		t.Fatal("it opened something")
	}
	if click(10, 4); m.page != list {
		t.Error("the second click did not open it")
	}
}

func TestBars(t *testing.T) {
	m := newModel(t.Context(), demo.New(time.Now(), 1), Options{})
	for _, c := range []struct {
		counts map[state.State]int
		want   string
	}{
		{map[state.State]int{state.Same: 5}, "■■■■■■■■■■■■"},
		// One among many has a cell all the same.
		{map[state.State]int{state.Same: 1899, state.NoAnswer: 1}, "■■■■■■■■■■■▲"},
		{map[state.State]int{state.Same: 1, state.Reboot: 1}, "■■■■■■○○○○○○"},
		{map[state.State]int{state.Same: 5000, state.Disk: 1, state.Booting: 1, state.Settings: 1, state.Reboot: 1, state.Off: 1, state.Unknown: 1,
			state.Different: 1, state.Misplaced: 1, state.NoAnswer: 1, state.Unassigned: 1, state.Unread: 1}, "■·◐○○□?▲▲▲··"},
	} {
		all := 0
		for _, n := range c.counts {
			all += n
		}
		if got := ansi.Strip(m.bar(c.counts, all)); got != c.want {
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

// All of the help is on a screen of the usual size. A smaller one says that there is
// more.
func TestTheHelpFits(t *testing.T) {
	m := open(t, demo.New(time.Now(), 20), 80, 24, "?")
	for _, l := range m.helpLines() {
		if ansi.StringWidth(l) > 79 {
			t.Errorf("%d wide: %s", ansi.StringWidth(l), ansi.Strip(l))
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
