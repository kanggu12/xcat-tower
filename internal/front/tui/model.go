// Package tui is the screen of xcat-tower: what needs a look, which images the
// nodes have, and every node.
package tui

import (
	"context"
	"errors"
	"os"
	"os/signal"
	"regexp"
	"strings"
	"syscall"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/colorprofile"

	"github.com/kanggu12/xcat-tower/internal/core/image"
	"github.com/kanggu12/xcat-tower/internal/engine/doctor"
	"github.com/kanggu12/xcat-tower/internal/engine/look"
	"github.com/kanggu12/xcat-tower/internal/front/words"
)

// page is one of the screens.
type page int

const (
	home   page = iota // What needs a look, and the images.
	list               // Nodes.
	single             // One node.
	checks             // What doctor says.
	help
	tasks    // What is being done and was done.
	progress // One task.
	builds   // The osimages, and what is known about how they were made.
	paper    // A command that is put together, or what one says.
)

// sortBy is the order of the list of nodes.
type sortBy int

const (
	byLook sortBy = iota // What needs a look first.
	byName
	byUp   // What started last first.
	byJobs // The most jobs first.
	orders
)

// Messages.
type (
	// viewMsg is what is known of the cluster so far, or at the end of a reading.
	viewMsg struct {
		round int // The reading it is from.
		view  *look.View
		err   error
		done  bool
		next  <-chan viewMsg
	}
	checksMsg struct{ all []doctor.Check }
	// tickMsg moves the ages on the screen.
	tickMsg struct{}
)

// Options is how the screen is opened.
type Options struct {
	Host  string
	ASCII bool
	Theme string // "dark", "light", or "" to ask the terminal.
	Desk  *Desk  // nil: there is only the cluster to look at.
}

// model is the state of the screen.
type model struct {
	ctx     context.Context
	src     doctor.Source
	o       Options
	th      Theme
	profile colorprofile.Profile
	w, h    int
	now     func() time.Time

	page page
	back []page // The pages below this one, for esc.
	sel  map[page]string
	at   map[page]int // Where the selected row was, for when it is gone.

	view    *look.View // The last whole one, or the first one so far.
	whole   bool       // It is a whole one.
	reading bool
	round   int
	stop    context.CancelFunc
	err     error // Why the last reading gave nothing.
	shown   bool  // The error is on the screen.

	groups  bool // The first page is by group, not by image.
	pick    pick
	order   sortBy
	find    string
	finding bool // The keys go to find.
	node    string
	kept    *picks

	all      []doctor.Check
	checked  time.Time // When they were made.
	checking bool
	scroll   int // Of the help.

	ticks   int
	looking bool  // The records are being read.
	deskErr error // Why they could not be.
	live    []job // The tasks that have not ended, the last one first.
	past    []job // Every task, as it was a few seconds ago. nil: not read yet.
	task    string
	one     *job // The task whose page is open. nil: not read yet.
	made    map[string]*image.Record
	gone    map[string]*image.Deletion
	chosen  []string // The nodes, or the osimages, that were picked with space.
	sheet   *sheet
	calm    time.Duration // How long nothing has to be typed before a command is asked again.
}

func newModel(ctx context.Context, src doctor.Source, o Options) model {
	return model{ctx: ctx, src: src, o: o, th: NewTheme(o.Theme != "light"), w: 120, h: 32, now: time.Now,
		sel: map[page]string{}, at: map[page]int{}, kept: &picks{}}
}

// Run opens the screen and returns when it is closed.
func Run(ctx context.Context, src doctor.Source, o Options) error {
	p := tea.NewProgram(newModel(ctx, src, o), tea.WithContext(ctx))
	// A terminal that is closed ends the screen as q does.
	closed := make(chan os.Signal, 1)
	signal.Notify(closed, syscall.SIGHUP)
	defer signal.Stop(closed)
	go func() {
		if _, ok := <-closed; ok {
			p.Quit()
		}
	}()
	_, err := p.Run()
	if errors.Is(err, tea.ErrInterrupted) || ctx.Err() != nil {
		return nil // Asked to end, by a signal.
	}
	return err
}

// Init asks for the background's color and starts reading.
func (m model) Init() tea.Cmd {
	return tea.Batch(tea.RequestBackgroundColor, func() tea.Msg { return tea.KeyPressMsg{Text: "r", Code: 'r'} }, tick())
}

func tick() tea.Cmd { return tea.Tick(time.Second, func(time.Time) tea.Msg { return tickMsg{} }) }

// read reads the cluster in the background. Its messages come one after the other
// through a channel, each asking for the next.
func (m *model) read() tea.Cmd {
	if m.stop != nil {
		m.stop() // What an older reading still says has another number, and is dropped.
	}
	m.round++
	ctx, stop := context.WithCancel(m.ctx)
	m.stop, m.reading = stop, true
	src, round := m.src, m.round
	return func() tea.Msg {
		ch := make(chan viewMsg, 1)
		send := func(v viewMsg) {
			select { // Only the newest is of use to a screen that is slower than the nodes.
			case <-ch:
			default:
			}
			ch <- v
		}
		go func() {
			defer stop()
			v, err := look.Look(ctx, src, look.Options{Packed: true, Heard: func(v *look.View) {
				send(viewMsg{round: round, view: v, next: ch})
			}})
			send(viewMsg{round: round, view: v, err: err, done: true})
		}()
		return <-ch
	}
}

// check runs doctor in the background.
func (m *model) check() tea.Cmd {
	m.checking = true
	ctx, src := m.ctx, m.src
	return func() tea.Msg { return checksMsg{doctor.Run(ctx, src)} }
}

// Update takes a message.
func (m model) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	if m.w > 0 && (m.w < smallestW || m.h < smallestH) { // Nobody sees what a key would do.
		switch msg := msg.(type) {
		case tea.KeyPressMsg:
			if msg.String() != "ctrl+c" {
				return m, nil
			}
		case tea.PasteMsg, tea.MouseMsg:
			return m, nil
		}
	}
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.w, m.h = msg.Width, msg.Height
		if m.w < smallestW || m.h < smallestH {
			return m, nil
		}
		// With more room, what was above the window comes back into it.
		if m.page == help || m.page == checks {
			m.scroll = max(0, min(m.scroll, m.text()-m.body()))
		}
		if m.page == paper {
			m.sheet.scroll = max(0, min(m.sheet.scroll, len(m.sheetText())-m.sheetRoom()))
		}
	case tea.BackgroundColorMsg:
		if m.o.Theme == "" {
			m.th = NewTheme(msg.IsDark()).Over(msg.Color).In(m.profile)
		}
	case tea.ColorProfileMsg:
		m.profile = msg.Profile
		m.th = NewTheme(m.th.Dark).Over(m.th.Ground).In(m.profile)
	case tickMsg:
		m.ticks++
		return m, tea.Batch(tick(), m.records())
	case deskMsg:
		return m.heardDesk(msg)
	case settledMsg:
		if msg.s != m.sheet || msg.round != msg.s.round || m.page != paper {
			return m, nil
		}
		return m, m.ask()
	case saidMsg:
		return m.said(msg)
	case checksMsg:
		m.all, m.checked, m.checking = msg.all, m.now(), false
	case viewMsg:
		return m.heard(msg)
	case tea.KeyPressMsg:
		return m.press(msg)
	case tea.PasteMsg:
		return m.paste(msg.Content)
	case tea.MouseClickMsg:
		return m.click(msg.Mouse())
	case tea.MouseWheelMsg:
		switch msg.Mouse().Button {
		case tea.MouseWheelUp:
			return m.move(-3), nil
		case tea.MouseWheelDown:
			return m.move(3), nil
		}
	}
	return m, nil
}

// heard takes what a reading says.
func (m model) heard(msg viewMsg) (tea.Model, tea.Cmd) {
	if msg.round != m.round {
		return m, nil
	}
	if !msg.done {
		// Reading again leaves what was there until all of it is new: nodes would turn
		// blank and back otherwise.
		if !m.whole {
			m.view = msg.view
		}
		next := msg.next
		return m, func() tea.Msg { return <-next }
	}
	m.reading = false
	m.err, m.shown = msg.err, msg.err != nil
	if msg.err == nil {
		m.view, m.whole = msg.view, true
	}
	return m, nil
}

// paste takes what somebody pastes for what they type, where something can be typed. A list
// from a file has each node in a line of its own, and a field has only one.
func (m model) paste(text string) (tea.Model, tea.Cmd) {
	lines := strings.FieldsFunc(text, func(r rune) bool { return r < ' ' && r != '\t' || r == 0x7f })
	for i := range lines {
		lines[i] = strings.ReplaceAll(lines[i], "\t", " ")
	}
	if m.page != paper || m.shown {
		if m.finding { // Letters would be keys elsewhere, and do something.
			m.find += strings.Join(lines, " ")
		}
		return m, nil
	}
	s := m.sheet
	if len(s.there()) == 0 || s.doing || len(s.fields[s.at].choices) > 0 {
		return m, nil
	}
	f := &s.fields[s.at]
	switch f.name {
	case "nodes": // As a noderange has them.
		text = strings.Join(lines, ",")
	case "run":
		var whole bool
		if text, whole = script(lines); !whole {
			s.refuse(words.T("sheet.script", s.line(s)[1]))
			return m, nil
		}
	default:
		text = strings.Join(lines, " ")
	}
	if f.value += text; text == "" || f.quiet {
		return m, nil
	}
	return m, m.changed()
}

// goesOn is how a line of a script ends that needs no other end when the next one follows it.
var goesOn = regexp.MustCompile(`(&&?|\|\|?|;|[({]|(^|[;&|({] *)(do|then|else))$`)

// script makes one line of the lines of a script. As lines they end where the first one fails,
// and so do its parts. It is not whole when it says something else as one line.
func script(lines []string) (all string, whole bool) {
	open := false // The line before ends in the middle of a command.
	for _, l := range lines {
		l, on, whole := bare(strings.TrimSpace(l))
		if !whole || open && l == "" {
			return "", false
		}
		if l == "" {
			continue
		}
		switch {
		case all == "":
		case open || goesOn.MatchString(all):
			all += " "
		default:
			all += "; "
		}
		all, open = all+l, on
	}
	return all, true
}

// bare is a line of a script without its comment, which would hide whatever comes after it. on
// tells that the command goes on in the next line. The line is not whole when a quote does the
// same, or when the lines after it are not commands but what one of them reads (<<).
func bare(line string) (code string, on, whole bool) {
	var quote byte
	for i, before := 0, byte(' '); i < len(line); i++ {
		c := line[i]
		switch {
		case quote == '\'':
			if c == quote {
				quote = 0
			}
		case c == '\\':
			if i++; i == len(line) {
				return strings.TrimRight(line[:i-1], " "), true, quote == 0
			}
			c = 0 // Whatever comes after it is a letter like any other.
		case quote != 0:
			if c == quote {
				quote = 0
			}
		case c == '\'' || c == '"':
			quote = c
		case c == '#' && strings.IndexByte(" ;&|()", before) >= 0:
			return strings.TrimRight(line[:i], " "), false, true
		case strings.HasPrefix(line[i:], "<<<"):
			i += 2
		case strings.HasPrefix(line[i:], "<<"):
			return line, false, false
		}
		before = c
	}
	return line, false, quote == 0
}

// press takes a key.
func (m model) press(msg tea.KeyPressMsg) (tea.Model, tea.Cmd) {
	k := msg.String()
	if m.page == paper && !m.shown {
		return m.write(msg)
	}
	if m.finding {
		switch k {
		case "enter", "down":
			m.finding = false
		case "esc":
			m.finding, m.find = false, ""
		case "backspace":
			if r := []rune(m.find); len(r) > 0 {
				m.find = string(r[:len(r)-1])
			}
		case "ctrl+c":
			return m, tea.Quit
		default:
			m.find += msg.Text
		}
		return m, nil
	}
	if m.shown && k != "q" && k != "ctrl+c" && k != "r" && k != "esc" && k != "left" {
		return m, nil // The error is over the page, and nobody would see what another key does.
	}
	switch k {
	case "q", "ctrl+c":
		return m, tea.Quit
	case "r":
		if m.page == checks {
			return m, m.check()
		}
		return m, m.read()
	case "?":
		if m.page != help {
			m.scroll = 0
			m.open(help)
		}
	case "esc", "left":
		m.up()
	case "up", "k":
		return m.move(-1), nil
	case "down", "j":
		return m.move(1), nil
	case "pgup", "ctrl+b":
		return m.move(-max(1, m.body()-2)), nil
	case "pgdown", "ctrl+f":
		return m.move(max(1, m.body()-2)), nil
	case "home":
		return m.move(-1 << 20), nil
	case "end", "G":
		return m.move(1 << 20), nil
	case "enter", "right":
		m.enter()
		return m, m.records()
	case "space":
		m.choose()
		return m.move(1), nil
	case "h", "i", "d", "w", "f", "y", "b", "e", "v", "x", "p", "a", "u", "t":
		return m, m.act(k)
	case "n":
		if m.page == home {
			m.nodes(pick{})
		}
	case "g":
		if m.page == home {
			m.groups = !m.groups
		}
	case "c":
		if m.page == home {
			m.scroll = 0
			m.open(checks)
			return m, m.check()
		}
	case "s":
		if m.page == list {
			m.order = (m.order + 1) % orders
		}
	case "/":
		if m.page == home {
			m.nodes(pick{})
		}
		if m.page == list {
			m.finding = true
		}
	}
	return m, nil
}

// open puts a page on top of this one.
func (m *model) open(p page) { m.back, m.page = append(m.back[:len(m.back):len(m.back)], m.page), p }

// up goes back a page. An error is closed first, and words that were looked for
// are given up.
func (m *model) up() {
	switch {
	case m.shown:
		m.shown = false
	case m.page == list && m.find != "":
		m.find = ""
	case len(m.back) > 0:
		if m.page == list || m.page == builds { // Those were picked for this page.
			m.chosen = nil
		}
		m.page, m.back = m.back[len(m.back)-1], m.back[:len(m.back)-1]
		m.scroll = 0 // That was of the page that is left.
	}
}

// nodes opens the list of some nodes.
func (m *model) nodes(p pick) {
	m.pick, m.find, m.kept, m.chosen = p, "", &picks{}, nil
	delete(m.sel, list)
	delete(m.at, list)
	m.open(list)
}

// click selects the row that was clicked, and opens it when it was selected.
func (m model) click(e tea.Mouse) (tea.Model, tea.Cmd) {
	if e.Button != tea.MouseLeft {
		return m, nil
	}
	if e.Y == m.h-1 { // A key on the last line does what it does on the keyboard.
		for _, k := range m.caps() {
			if e.X >= k.from && e.X < k.to {
				return m.tap(k.key)
			}
		}
		return m, nil
	}
	if m.shown || m.view == nil || e.X >= m.left() {
		return m, nil
	}
	rows := m.rows()
	at := e.Y - m.top()
	if at < 0 || at >= len(rows) || rows[at].id == "" {
		return m, nil
	}
	if rows[at].id == m.selected() {
		m.enter()
		return m, nil
	}
	m.sel[m.page] = rows[at].id
	return m, nil
}

// tap presses a key by the name that it has on the last line.
func (m model) tap(name string) (tea.Model, tea.Cmd) {
	switch name {
	case "pgdn":
		name = "pgdown"
	case "↑↓", "up/down", "←→", "left/right": // Two keys. Which of them is meant, a click does not say.
		return m, nil
	}
	return m.press(key(name))
}

// key is the message of a key by its name, or of a letter.
func key(name string) tea.KeyPressMsg {
	codes := map[string]rune{"enter": tea.KeyEnter, "esc": tea.KeyEscape, "up": tea.KeyUp, "down": tea.KeyDown, "left": tea.KeyLeft,
		"right": tea.KeyRight, "pgup": tea.KeyPgUp, "pgdown": tea.KeyPgDown, "home": tea.KeyHome, "end": tea.KeyEnd, "backspace": tea.KeyBackspace, "space": tea.KeySpace, "tab": tea.KeyTab}
	if c, ok := codes[name]; ok {
		return tea.KeyPressMsg{Code: c}
	}
	return tea.KeyPressMsg{Code: []rune(name)[0], Text: name}
}
