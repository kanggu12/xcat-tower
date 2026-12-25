//go:build linux

package tui

import (
	"bufio"
	"context"
	"encoding/json"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/kanggu12/xcat-tower/internal/core/nodes"
	"github.com/kanggu12/xcat-tower/internal/core/task"
	"github.com/kanggu12/xcat-tower/internal/front/mark"
	"github.com/kanggu12/xcat-tower/internal/front/words"
)

// sheet is a page on which a command is put together. Above are the things that can be
// chosen, below what the command says that it would do, and at the bottom the command as
// somebody would type it. A sheet without a way to begin only shows what a command says.
type sheet struct {
	title  string
	fields []field
	at     int // The field that the keys go to.
	line   func(*sheet) []string
	dry    []string // What makes the command only say what it would do. nil: it cannot.
	begin  []string // What makes it begin without a question. nil: there is nothing to begin.
	note   string   // What it does, for one that cannot say it itself.
	why    bool     // There is no command. It only says why something cannot be done.
	// lacks says what somebody has to fill in before there is anything to ask, or "".
	lacks func(*sheet) string

	says   []string // What it said.
	exit   int
	asking bool // It is being asked.
	doing  bool // It is being begun.
	asked  bool // says is about the fields as they are now.
	round  int
	stop   context.CancelFunc
	cuts   int // How many nodes have jobs that would be ended.
	scroll int
}

// field is something to choose or to write.
type field struct {
	name    string
	label   string
	value   string
	choices []choice          // None: it is written.
	hint    string            // What an empty one stands for.
	only    func(*sheet) bool // Whether it is there. nil: always.
	must    bool              // Nothing begins while it is empty.
	quiet   bool              // It changes nothing about what the command would do.
}

type choice struct{ value, label string }

func (s *sheet) value(name string) string {
	for _, f := range s.fields {
		if f.name == name {
			return strings.TrimSpace(f.value)
		}
	}
	return ""
}

// fields that are there now.
func (s *sheet) there() []int {
	var all []int
	for i, f := range s.fields {
		if f.only == nil || f.only(s) {
			all = append(all, i)
		}
	}
	return all
}

// can reports whether what the sheet says can begin.
func (s *sheet) can() bool {
	if s.begin == nil || s.doing || s.asking || !s.asked || s.dry != nil && s.exit > 1 || s.lacks != nil && s.lacks(s) != "" {
		return false
	}
	for _, i := range s.there() {
		if s.fields[i].must && strings.TrimSpace(s.fields[i].value) == "" {
			return false
		}
	}
	return s.value("sure") == "" || s.value("sure") == "yes"
}

// Messages about a sheet.
type (
	// settledMsg comes when nothing was typed for a moment.
	settledMsg struct {
		s     *sheet
		round int
	}
	// saidMsg is what the command of a sheet has said.
	saidMsg struct {
		s     *sheet
		round int
		begun bool // It was to begin, and not only to say what it would do.
		exit  int
		text  string
		cuts  int
	}
)

// ends reports whether jobs are to be ended.
func (s *sheet) ends() bool { return s.value("how") == "now" && s.value("do") != "on" }

// typed is the command line of the sheet, without what is only for this program.
func (s *sheet) typed() []string {
	args := s.line(s)
	if s.ends() {
		args = append(args, "--now", strconv.Itoa(s.cuts))
	}
	return args
}

// show opens a sheet and asks its command.
func (m *model) show(s *sheet) tea.Cmd {
	m.sheet = s
	m.open(paper)
	return m.ask()
}

// ask has the command say what it would do with the fields as they are.
func (m *model) ask() tea.Cmd {
	s := m.sheet
	s.round++
	if s.stop != nil {
		s.stop()
	}
	if s.lacks != nil {
		if what := s.lacks(s); what != "" {
			s.says, s.exit = []string{what}, 0
			return nil
		}
	}
	if s.dry == nil && s.begin != nil { // It cannot say so without doing it.
		s.asked = true
		return nil
	}
	ctx, stop := context.WithCancel(m.ctx)
	s.stop, s.asking = stop, true
	round, do := s.round, m.o.Desk.Do
	line, ends := s.line(s), s.ends()
	return func() tea.Msg {
		defer stop()
		cuts := 0
		if ends { // How many that is has to be said, so it is found out first.
			_, text := do(ctx, slices.Concat(line, s.dry, []string{"--json"})...)
			cuts = busyIn(text)
			line = append(line, "--now", strconv.Itoa(cuts))
		}
		exit, text := do(ctx, slices.Concat(line, s.dry)...)
		return saidMsg{s: s, round: round, exit: exit, text: text, cuts: cuts}
	}
}

// busyIn finds in the lines of a plan how many nodes have jobs.
func busyIn(text string) int {
	lines := bufio.NewScanner(strings.NewReader(text))
	lines.Buffer(nil, 1<<24)
	for lines.Scan() {
		var l struct {
			Type string `json:"type"`
			Jobs any    `json:"jobs"`
		}
		if json.Unmarshal(lines.Bytes(), &l) == nil && l.Type == "plan" {
			if n, ok := l.Jobs.(float64); ok {
				return int(n)
			}
		}
	}
	return 0
}

// changed asks again once nothing more is typed.
func (m *model) changed() tea.Cmd {
	s := m.sheet
	s.round++
	s.asked, s.exit, s.scroll = false, 0, 0
	if s.stop != nil {
		s.stop()
	}
	s.asking = false
	round := s.round
	return tea.Tick(m.calm, func(time.Time) tea.Msg { return settledMsg{s, round} })
}

// refuse says why something was not taken into a field. Nothing begins until it is changed.
func (s *sheet) refuse(why string) {
	s.round++ // What it is being asked is of no interest any more.
	if s.stop != nil {
		s.stop()
	}
	s.asking, s.asked, s.scroll = false, false, 0
	s.says, s.exit = []string{why}, 2
}

// start begins what the sheet says. What was not looked at does not begin.
func (m *model) start() tea.Cmd {
	s := m.sheet
	if !s.can() {
		return nil
	}
	s.doing = true
	round, do, ctx := s.round, m.o.Desk.Do, m.ctx
	line := slices.Concat(s.typed(), s.begin)
	if n := s.value("count"); n != "" && s.value("do") != "on" && s.value("do") != "reboot" { // Who switches nodes off writes how many they are.
		line = slices.Concat(s.typed(), []string{"--expect", n, "--detach"})
	}
	return func() tea.Msg {
		exit, text := do(ctx, line...)
		return saidMsg{s: s, round: round, begun: true, exit: exit, text: text}
	}
}

// begun finds the task in what a command says that has begun one.
var begun = regexp.MustCompile(`(?m)^(t\d+)\b`)

// said takes what a command has said.
func (m model) said(msg saidMsg) (tea.Model, tea.Cmd) {
	s := m.sheet
	if msg.s != s || msg.round != s.round || m.page != paper {
		return m, nil
	}
	s.asking, s.doing = false, false
	s.exit, s.says, s.cuts, s.asked = msg.exit, strings.Split(strings.TrimRight(msg.text, "\n"), "\n"), msg.cuts, !msg.begun
	if !msg.begun {
		return m, nil
	}
	id := begun.FindStringSubmatch(msg.text)
	if msg.exit > 1 || id == nil { // It has not begun, and says why.
		s.scroll = 0
		return m, nil
	}
	m.up()
	if m.page != progress || m.task != id[1] {
		m.follow(id[1])
	}
	m.looking = false // What is being read is of no use any more.
	return m, m.records()
}

// follow opens the page of a task.
func (m *model) follow(id string) {
	m.task, m.one = id, nil
	delete(m.sel, progress)
	delete(m.at, progress)
	m.open(progress)
}

// type takes a key on a sheet.
func (m model) write(msg tea.KeyPressMsg) (tea.Model, tea.Cmd) {
	s := m.sheet
	k := msg.String()
	switch k {
	case "ctrl+c":
		return m, tea.Quit
	case "esc":
		if s.stop != nil {
			s.stop()
		}
		m.up()
		return m, nil
	case "enter":
		return m, m.start()
	case "pgup":
		s.scroll = max(0, s.scroll-m.sheetRoom()+1)
		return m, nil
	case "pgdown":
		s.scroll = max(0, min(s.scroll+m.sheetRoom()-1, len(m.sheetText())-m.sheetRoom()))
		return m, nil
	case "up", "down", "tab", "shift+tab":
		step := 1
		if k == "up" || k == "shift+tab" {
			step = -1
		}
		if len(s.fields) == 0 { // There is only the text to move in.
			s.scroll = max(0, min(s.scroll+step, len(m.sheetText())-m.sheetRoom()))
			return m, nil
		}
		all := s.there()
		s.at = all[max(0, min(slices.Index(all, s.at)+step, len(all)-1))]
		return m, nil
	}
	if len(s.fields) == 0 {
		if k == "q" {
			return m, tea.Quit
		}
		if k == "left" {
			m.up()
		}
		return m, nil
	}
	if s.doing {
		return m, nil
	}
	f := &s.fields[s.at]
	was := f.value
	switch {
	case len(f.choices) > 0:
		i := slices.IndexFunc(f.choices, func(c choice) bool { return c.value == f.value })
		switch k {
		case "left":
			i--
		case "right", "space":
			i++
		}
		f.value = f.choices[(i+len(f.choices))%len(f.choices)].value
	case k == "backspace":
		if r := []rune(f.value); len(r) > 0 {
			f.value = string(r[:len(r)-1])
		}
	case k == "ctrl+u":
		f.value = ""
	default:
		f.value += msg.Text
	}
	if f.value == was || f.quiet {
		return m, nil
	}
	return m, m.changed()
}

// sheetRoom is how many lines there are for what the command says.
func (m model) sheetRoom() int {
	n := len(m.sheet.there())
	if n > 0 {
		n += 2 // An empty line, and the title of what is below it.
	}
	return max(1, m.body()-n)
}

// sheetText is what the command says, in lines that fit.
func (m model) sheetText() []string {
	s := m.sheet
	switch {
	case s.asking:
		return []string{m.signOf(mark.Going) + " " + fg(m.th.Move, words.T("sheet.asking"))}
	case s.doing:
		return []string{m.signOf(mark.Going) + " " + fg(m.th.Move, words.T("sheet.doing"))}
	case s.dry == nil && s.begin != nil && s.exit == 0:
		var out []string
		for _, l := range folded(s.note, min(76, m.w-6)) {
			out = append(out, fg(m.th.Ink, l))
		}
		return out
	}
	var out []string
	for _, l := range s.says {
		out = append(out, m.painted(l, s.exit > 1)...)
	}
	return out
}

// named is a line of a command that has a name, and what there is to say about it after a gap.
var named = regexp.MustCompile(`^( +)(\S+(?: \S+)*)(  +)(\S.*)$`)

// painted gives a line of what a command says the colour of its sign, and folds it where
// it is too long. The names of what it says step back.
func (m model) painted(line string, bad bool) []string {
	c := m.th.Ink
	indent := len(line) - len(strings.TrimLeft(line, " "))
	first, _, _ := strings.Cut(strings.TrimSpace(line), " ")
	switch first {
	case "▲", "!":
		c = m.th.Bad
	case "◐", "+":
		c = m.th.Move
	case "○", "o":
		c = m.th.Wait
	}
	if bad {
		c = m.th.Bad
	}
	if ansi.StringWidth(line) <= m.w-6 {
		if p := named.FindStringSubmatch(line); p != nil && !bad && c == m.th.Ink {
			return []string{p[1] + fg(m.th.Muted, p[2]) + p[3] + fg(c, p[4])}
		}
		return []string{fg(c, line)}
	}
	var out []string
	for i, l := range folded(strings.TrimSpace(line), m.w-6-indent-2) {
		if i > 0 {
			l = "  " + l
		}
		out = append(out, fg(c, strings.Repeat(" ", indent)+l))
	}
	return out
}

// sheetLines draws the sheet.
func (m model) sheetLines() []string {
	s := m.sheet
	wide := 0
	for _, i := range s.there() {
		wide = max(wide, ansi.StringWidth(s.fields[i].label))
	}
	var out []string
	for _, i := range s.there() {
		f, here := s.fields[i], i == s.at
		value, c := f.value, m.th.Ink
		switch {
		case len(f.choices) > 0:
			for _, o := range f.choices {
				if o.value == f.value {
					value = o.label
				}
			}
			if value == words.T("sheet.settings") && !here { // As faint as beside it, where it is a hint.
				c = m.th.Faint
			}
			if here && len(f.choices) > 1 {
				value = m.sign("‹ ", "< ") + value + m.sign(" ›", " >")
			}
		case here:
			value += m.sign("▏", "_")
			if f.value == "" && f.hint != "" {
				value += "  " + f.hint
			}
		case value == "":
			value, c = f.hint, m.th.Faint
		}
		room := m.w - 8 - wide
		if ansi.StringWidth(value) > room { // The end of it is where somebody writes.
			value = "…" + ansi.TruncateLeft(value, ansi.StringWidth(value)-room+1, "")
		}
		text := fg(m.th.Muted, fit(f.label, wide)) + "  " + fg(c, value)
		if here {
			out = append(out, " "+highlight(fg(m.th.Mark, m.sign("▌", ">"))+" "+text, m.th.Selected, m.w-2))
		} else {
			out = append(out, "   "+text)
		}
	}
	text := m.sheetText()
	if len(out) > 0 {
		out = append(out, "", "   "+m.heading(words.T("sheet.would"), "", m.w-4))
	}
	for _, l := range text[min(s.scroll, len(text)):] {
		out = append(out, "   "+l)
	}
	return out
}

// quoted writes a command line as it would be typed.
func quoted(args []string) string {
	parts := []string{"xcat-tower"}
	for _, a := range args {
		if a == "" || strings.ContainsAny(a, " \t'\"$`\\!*?()[]{}<>|&;#~") {
			a = "'" + strings.ReplaceAll(a, "'", `'\''`) + "'"
		}
		parts = append(parts, a)
	}
	return strings.Join(parts, " ")
}

// with adds a flag to a command line where the field has something.
func with(args []string, flag, value string) []string {
	if value == "" {
		return args
	}
	return append(args, flag, value)
}

// which asks for nodes where none are written.
func which(s *sheet) string {
	if s.value("nodes") == "" {
		return words.T("sheet.which")
	}
	return ""
}

// waves are the fields for how many nodes go at a time.
func waves(up bool) []field {
	var all []field
	if up {
		all = append(all, field{name: "how", label: words.T("sheet.how"), value: "wait", choices: []choice{
			{"wait", words.T("sheet.wait")}, {"now", words.T("sheet.now")}}})
	}
	return append(all, field{name: "fanout", label: words.T("sheet.fanout"), hint: words.T("sheet.settings")})
}

// firsts are the fields for those that go first.
func firsts() []field {
	return []field{
		{name: "canary", label: words.T("sheet.canary"), hint: words.T("sheet.settings")},
		{name: "after", label: words.T("sheet.after"), choices: []choice{{"", words.T("sheet.settings")}, {"go", words.T("sheet.go")}, {"stop", words.T("sheet.stop")}}},
	}
}

// count is the field in which somebody writes how many nodes are to be switched off.
func count(only func(*sheet) bool) field {
	return field{name: "count", label: words.T("sheet.count"), hint: words.T("sheet.count.hint"), only: only, must: true, quiet: true}
}

func note() field {
	return field{name: "note", label: words.T("sheet.note"), hint: words.T("sheet.none")}
}

// flagged adds the flags of the fields that several commands have.
func (s *sheet) flagged(args []string) []string {
	args = with(with(with(args, "--canary", s.value("canary")), "--after-canary", s.value("after")), "--fanout", s.value("fanout"))
	return with(args, "--note", s.value("note"))
}

var (
	dryRun = []string{"--dry-run"}
	yes    = []string{"--yes", "--detach"}
)

// deploying is the sheet for giving nodes an osimage.
func (m model) deploying(image, some string) *sheet {
	var all []choice
	for _, name := range m.diskless() {
		all = append(all, choice{name, name})
	}
	if !slices.ContainsFunc(all, func(c choice) bool { return c.value == image }) {
		all = append([]choice{{image, image}}, all...)
	}
	fields := []field{
		{name: "image", label: words.T("sheet.image"), value: image, choices: all},
		{name: "nodes", label: words.T("sheet.nodes"), value: some, hint: words.T("sheet.range")},
	}
	how := waves(true)
	how[0].choices = slices.Insert(how[0].choices, 1, choice{"next", words.T("sheet.next")})
	fields = append(append(append(fields, how...), firsts()...), note())
	return &sheet{title: words.T("key.deploy"), fields: fields, at: 1, dry: dryRun, begin: yes, lacks: which, line: func(s *sheet) []string {
		if s.value("how") == "next" { // Nothing restarts, so nothing goes first.
			return with([]string{task.Assign, s.value("image"), s.value("nodes")}, "--note", s.value("note"))
		}
		return s.flagged([]string{task.Deploy, s.value("image"), s.value("nodes")})
	}}
}

// diskless are the osimages that can be given to nodes here, the newest build of each
// first.
func (m model) diskless() []string {
	var all []string
	for name, i := range m.view.Images {
		if i.Packs() {
			all = append(all, name)
		}
	}
	slices.SortFunc(all, func(a, b string) int {
		ra, ba := recipe(a)
		rb, bb := recipe(b)
		if ra != rb {
			return nodes.Compare(ra, rb)
		}
		return nodes.Compare(bb, ba)
	})
	return all
}

// newest is the last build of what an osimage is a build of, or that itself.
func (m model) newest(image string) string {
	of, _ := recipe(image)
	for _, name := range m.diskless() {
		if r, part := recipe(name); r == of && part != "" {
			return name
		}
	}
	return image
}

// named writes nodes as short as it goes: by the name of the group that has just these.
func (m model) named(some []string) string {
	if len(some) == 0 {
		return ""
	}
	in := map[string]int{}
	for _, n := range m.view.Nodes {
		is := slices.Contains(some, n.Name)
		for _, g := range n.Groups {
			switch {
			case !is:
				in[g] = -1 << 30
			default:
				in[g]++
			}
		}
	}
	best := ""
	for g, n := range in {
		if n == len(some) && len(some) > 1 && (best == "" || len(g) < len(best) || len(g) == len(best) && g < best) {
			best = g
		}
	}
	if best != "" {
		return best
	}
	return strings.Join(nodes.Fold(some), ",")
}

// powering is the sheet for switching nodes.
func (m model) powering(some string) *sheet {
	off := func(s *sheet) bool { return s.value("do") == "off" }
	fields := []field{{name: "do", label: words.T("sheet.do"), value: "reboot", choices: []choice{
		{"reboot", words.T("sheet.reboot")}, {"on", words.T("sheet.on")}, {"off", words.T("sheet.off")}}},
		{name: "nodes", label: words.T("sheet.nodes"), value: some, hint: words.T("sheet.range")}}
	how := waves(true)
	how[0].only = func(s *sheet) bool { return s.value("do") != "on" } // Those have no jobs.
	fields = append(append(fields, how...), note(), count(off))
	return &sheet{title: words.T("key.power"), fields: fields, dry: dryRun, begin: yes, lacks: which, line: func(s *sheet) []string {
		return s.flagged([]string{"power", s.value("do"), s.value("nodes")})
	}}
}

// readying is the sheet for the steps of nodes.
func (m model) readying(some string) *sheet {
	return &sheet{title: words.T("key.recover"), dry: dryRun, begin: yes, lacks: which, fields: []field{
		{name: "do", label: words.T("sheet.do"), value: task.Recover, choices: []choice{{task.Recover, words.T("sheet.recover")}, {task.Ready, words.T("sheet.ready")}}},
		{name: "nodes", label: words.T("sheet.nodes"), value: some, hint: words.T("sheet.range")}, note(),
	}, line: func(s *sheet) []string {
		return with([]string{s.value("do"), s.value("nodes")}, "--note", s.value("note"))
	}}
}

// following is the sheet for doing a task again, or taking it back.
func (m model) following(verb string, j job) *sheet {
	title := words.T("key.retry")
	if verb == task.Rollback {
		title = words.T("key.rollback")
	}
	fields := []field{{name: "nodes", label: words.T("sheet.nodes"), hint: words.T("sheet.every")}}
	fields = append(append(append(fields, waves(true)...), firsts()...), note())
	if verb == "retry" && j.Kind == task.PowerOff {
		fields = append(fields, count(nil))
	}
	return &sheet{title: title, fields: fields, dry: dryRun, begin: yes, line: func(s *sheet) []string {
		args := []string{verb, j.ID}
		if some := s.value("nodes"); some != "" {
			args = append(args, some)
		}
		return s.flagged(args)
	}}
}

// telling is the sheet for asking a task for something.
func telling(verb, title, does string, j job) *sheet {
	return &sheet{title: title, begin: []string{"--detach"}, note: does, line: func(*sheet) []string { return []string{verb, j.ID} }}
}

// building is the sheet for a new build of an osimage, and copying for a copy of one with
// changes.
func building(of string) *sheet {
	return &sheet{title: words.T("key.build"), dry: dryRun, begin: []string{"--detach"}, fields: []field{note()}, line: func(s *sheet) []string {
		return with([]string{task.Build, of}, "--note", s.value("note"))
	}}
}

func copying(of string) *sheet {
	return &sheet{title: words.T("key.commit"), dry: dryRun, begin: []string{"--detach"}, fields: []field{
		{name: "install", label: words.T("sheet.install"), hint: words.T("sheet.packages")},
		{name: "run", label: words.T("sheet.run"), hint: words.T("sheet.line")},
		note(),
	}, lacks: func(s *sheet) string {
		if s.value("install")+s.value("run") == "" {
			return words.T("sheet.what")
		}
		return ""
	}, line: func(s *sheet) []string {
		args := []string{task.Commit, of}
		for _, p := range strings.FieldsFunc(s.value("install"), func(r rune) bool { return r == ' ' || r == ',' }) {
			args = append(args, "--install", p)
		}
		return with(with(args, "-e", s.value("run")), "--note", s.value("note"))
	}}
}

// deleting is the sheet for deleting an osimage, or all that nobody uses.
func deleting(name string) *sheet {
	return &sheet{title: words.T("key.prune"), dry: dryRun, begin: yes, fields: []field{
		{name: "sure", label: words.T("sheet.sure"), hint: words.T("sheet.sure.hint"), must: true, quiet: true}}, line: func(*sheet) []string {
		if name == "" {
			return []string{task.Prune}
		}
		return []string{task.Prune, name}
	}}
}

// reading is the sheet that only shows what a command says.
func reading(title string, args ...string) *sheet {
	return &sheet{title: title, line: func(*sheet) []string { return args }}
}
