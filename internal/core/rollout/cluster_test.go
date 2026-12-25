package rollout

import (
	"errors"
	"fmt"
	"maps"
	"math/rand/v2"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/kanggu12/xcat-tower/internal/core/fact"
	"github.com/kanggu12/xcat-tower/internal/core/queue"
	"github.com/kanggu12/xcat-tower/internal/core/reason"
	"github.com/kanggu12/xcat-tower/internal/core/state"
	"github.com/kanggu12/xcat-tower/internal/core/task"
)

// machine is a node of the made-up cluster, as it really is. What the program knows of
// it is only what it reads.
type machine struct {
	assigned, boots string
	runs            string // The image that it runs.
	boot            int    // Which boot it is in.
	up              bool
	since           time.Time
	comes           time.Time // When it is up again. Zero: it is not on its way.
	bmc             bool
	power           bool
	status          string
	statusAt        string
	ended           time.Time // When the scripts of its boot end.

	drain  bool
	reason string
	down   bool
	unfit  bool
	idle   bool // Slurm's daemon does not run on it, and Slurm has not noticed.
	reboot bool // Slurm is about to restart it.
	slips  bool // Whoever takes it out is told that it is, and it is not.
	lost   bool // The scheduler does not know it any more.
	blind  bool // Its boot file cannot be read.
	jobs   int
	stuck  bool      // Its jobs never end.
	freed  time.Time // When somebody other than the program last gave it back, or a job came.

	crashed time.Time // When it last restarted by itself.
	changed time.Time // When somebody last assigned it something.
	touched bool      // By a person, so that it need not be as the program left it.
	mounted bool      // Its filesystems are there.
	ours    bool      // They went away because of the program.
	broken  bool      // It never comes back with the new image.
	sick    bool      // It comes back and does not get ready.
	deaf    bool      // It is told to go down, and nobody complains, and it stays up.
	stale   bool      // It comes back with the image that it had.
	stuckTo bool      // What it is assigned cannot be taken back.
	hung    time.Time // Since then it takes connections, and nothing comes of them,
	hangs   time.Time // until then.
}

// server is a service node. It has boot files of its own for the nodes behind it.
type server struct {
	up      bool
	changed time.Time // When it last went or came, or lost something.
	has     map[string]bool
	files   map[string]string // What its boot file gives each node.
	full    bool              // Nothing can be copied to it.
}

// event is something that comes to its end at a time.
type event struct {
	at    time.Time
	begun time.Time // When it was made to take longer.
	owner int       // The process that has begun it. Its result is written down only by that one.
	do    func() (note *task.Event)
	work  *Work
	read  *Read
}

// world is a cluster with a task on it.
type world struct {
	t     *testing.T
	rng   *rand.Rand
	now   time.Time
	plan  *Plan
	run   *Run
	nodes map[string]*machine
	names []string

	servers map[string]*server
	known   map[string]Server
	copies  int  // How many run.
	strands bool // A node that nobody has answered hangs until it is restarted.

	seen    map[string]Seen
	kernel  map[string]bool // The images whose kernel is where nodes load it.
	mute    time.Time       // The scheduler does not answer until then,
	down    time.Time       // and xCAT until then.
	noticed time.Time       // Since when the program knows that,
	unheard time.Time       // and that.
	missed  time.Time       // When xCAT did last not answer.
	hooks   map[string]bool
	wrong   map[string]error
	loading map[string]bool
	wiped   time.Time // When somebody last deleted the kernel.

	alive   bool // A process works at the task.
	owner   int
	pending []*event
	seq     int
	log     []string
	events  []task.Event
	asks    int

	// How rough it is: the chance of each, for a thousand steps.
	chaos map[string]float64
	// What is looked at on the way.
	// slow has what is begun take longer: how long, or 0 for as long as it does.
	slow     func(work *Work, read *Read) time.Duration
	restarts map[string]int
	cuts     map[string]bool // The nodes whose jobs somebody has said may be ended.
	went     map[string]bool // The nodes that were taken, and not let go again.
	most     int
}

func newWorld(t *testing.T, seed uint64, p *Plan) *world {
	w := &world{t: t, rng: rand.New(rand.NewPCG(seed, 7)), now: time.Date(2026, 12, 25, 9, 0, 0, 0, time.UTC), plan: p,
		nodes: map[string]*machine{}, servers: map[string]*server{}, known: map[string]Server{}, seen: map[string]Seen{}, kernel: map[string]bool{"old": true}, hooks: map[string]bool{},
		wrong: map[string]error{}, chaos: map[string]float64{}, restarts: map[string]int{}, cuts: map[string]bool{}, went: map[string]bool{}}
	p.Task = "t47"
	for i := range p.Nodes {
		n := &p.Nodes[i]
		n.To, n.ToID, n.Had, n.Ran = "new", "id-new", "old", "old"
		n.TFTP = "/tftpboot"
		m := &machine{assigned: "old", boots: "old", runs: "old", boot: 1, up: true, power: true, bmc: true, mounted: true,
			since: w.now.Add(-24 * time.Hour), status: "booted", statusAt: "12-24-2026 09:00:00"}
		w.nodes[n.Name] = m
		n.Well, n.Boot, n.StatusAt = true, bootID(n.Name, 1), m.statusAt
		w.names = append(w.names, n.Name)
		for _, s := range n.Servers {
			if w.servers[s] == nil {
				w.servers[s] = &server{up: true, has: map[string]bool{"old": true}, files: map[string]string{}}
			}
			w.servers[s].files[n.Name] = "old"
		}
	}
	w.run = Fold(p, nil)
	return w
}

func bootID(name string, boot int) string { return fmt.Sprintf("%s-%d", name, boot) }

func plan(nodes int) *Plan {
	p := &Plan{Drain: true, Assign: true, Boot: true, Back: true, Canary: 1, Fanout: 25, DrainAhead: 50, StopAfter: 5, PerCall: 25,
		DrainWait: 24 * time.Hour, BootTimeout: 30 * time.Minute, PostTimeout: 15 * time.Minute}
	for i := range nodes {
		p.Nodes = append(p.Nodes, Node{Name: fmt.Sprintf("n%03d", i+1)})
	}
	return p
}

// behind puts the nodes of a plan behind so many service nodes. Some have two.
func behind(p *Plan, servers int) *Plan {
	p.Copies = true
	for i := range p.Nodes {
		p.Nodes[i].Servers = []string{fmt.Sprintf("sn%d", 1+i%servers)}
		if other := fmt.Sprintf("sn%d", 1+(i+1)%servers); i%5 == 4 && servers > 1 {
			p.Nodes[i].Servers = append(p.Nodes[i].Servers, other)
		}
	}
	return p
}

// starts are what a node would get from its service nodes, or what its boot file here has.
// None: there is nobody who would start it.
func (w *world) starts(n *Node) []string {
	if len(n.Servers) == 0 {
		return []string{w.nodes[n.Name].boots}
	}
	var all []string
	for _, s := range n.Servers {
		if w.servers[s].up {
			all = append(all, w.servers[s].files[n.Name])
		}
	}
	return all
}

// hung reports whether a node is on and hangs whoever asks it something.
func (w *world) hung(m *machine) bool { return m.up && w.now.Before(m.hangs) }

// loads reports whether a node can load an osimage: from whichever starts it.
func (w *world) loads(n *Node, image string) bool {
	if len(n.Servers) == 0 {
		return w.kernel[image]
	}
	return !slices.ContainsFunc(n.Servers, func(s string) bool { return w.servers[s].up && !w.servers[s].has[image] })
}

// cut reports whether a node cannot be reached at all.
func (w *world) cutOff(n *Node) bool {
	return len(n.Servers) > 0 && !slices.ContainsFunc(n.Servers, func(s string) bool { return w.servers[s].up })
}

// moved reports whether something has just changed on a service node of a node.
func (w *world) moved(n *Node) bool {
	return slices.ContainsFunc(n.Servers, func(s string) bool { return w.now.Sub(w.servers[s].changed) < seldom+recent+30*time.Second })
}

func (w *world) logf(format string, args ...any) {
	w.log = append(w.log, w.now.Format("02 15:04:05 ")+fmt.Sprintf(format, args...))
}

func (w *world) fail(format string, args ...any) {
	w.t.Helper()
	from := max(0, len(w.log)-120)
	w.t.Fatalf("%s\n%s", fmt.Sprintf(format, args...), strings.Join(w.log[from:], "\n"))
}

// chance reports whether something happens in this step.
func (w *world) chance(what string) bool { return w.rng.Float64()*1000 < w.chaos[what] }

func (w *world) some() (string, *machine) {
	n := w.names[w.rng.IntN(len(w.names))]
	return n, w.nodes[n]
}

// start has a process take the task, after a request.
func (w *world) start(ask string, cuts ...string) {
	if w.owner++; w.owner == 1 { // The plan is whole now.
		w.run = Fold(w.plan, nil)
		for _, n := range w.plan.Nodes {
			if n.Cut {
				w.cuts[n.Name] = true
			}
		}
	}
	w.alive = true
	clear(w.wrong) // It was made right.
	// It knows nothing yet of what the one before has seen.
	w.seen, w.known, w.noticed, w.unheard, w.missed = map[string]Seen{}, map[string]Server{}, time.Time{}, time.Time{}, time.Time{}
	w.add(task.Event{What: task.Started, Owner: w.owner})
	if ask != "" {
		w.ask(ask, cuts...)
	}
}

func (w *world) ask(what string, cuts ...string) {
	w.asks++
	if what != Pause && what != Abort {
		clear(w.cuts)
		for _, n := range cuts {
			w.cuts[n] = true
		}
	}
	w.add(task.Event{What: task.Asked, About: what, By: "me", Request: fmt.Sprint(w.asks), Nodes: cuts})
}

// kill ends the process. What it has begun goes on, and nobody writes down how it went.
func (w *world) kill() {
	w.logf("KILLED")
	w.alive = false
	w.seen = map[string]Seen{}
}

// add writes an event down, and looks whether it may be there.
func (w *world) add(e task.Event) {
	if w.run.Result != "" {
		w.fail("an event after the end: %+v", e)
	}
	w.seq++
	e.Seq, e.At = w.seq, w.now
	w.logf("%d %s %s to=%s then=%s nodes=%v code=%s %s %s %v", e.Seq, e.What, e.Verb, e.To, e.Then, e.Nodes, e.Code, e.About, e.Result, e.Failed)
	if e.What == task.Goes {
		w.before(e)
	}
	w.run.Add(e)
	w.events = append(w.events, e)
	w.after(e)
}

// before looks at nodes that are about to go on.
func (w *world) before(e task.Event) {
	seen := map[string]bool{}
	for _, name := range e.Nodes {
		at, m := w.run.Nodes[name], w.nodes[name]
		if seen[name] || at.State.Final() {
			w.fail("%s goes to %s from %s", name, e.To, at.State)
		}
		seen[name] = true
		n := w.run.plan[name]
		switch State(e.To) {
		case Draining, Assigning:
			if w.run.Phase != Canary && w.run.Phase != Window && !(State(e.To) == Assigning && !w.plan.Drain) {
				w.fail("%s goes to %s while the task is %s", name, e.To, w.run.Phase)
			}
		case Ready:
			if w.now.Sub(m.crashed) < recent+10*time.Second || w.moved(n) {
				break // Nobody can know that yet.
			}
			if w.plan.Off {
				// Whether it is on is asked for less often than what it says itself. And one that
				// hangs holds up the answers of others.
				if (m.up || m.power && m.bmc) && w.now.Sub(m.crashed) > seldom+recent+time.Minute {
					w.fail("%s is said to be off, and is not", name)
				}
				break
			}
			// One that runs its image already is only assigned it. What it does otherwise is not looked after.
			if m.runs != n.To && w.plan.Boot || !m.up || !m.mounted && (m.ours || !m.crashed.IsZero() && w.plan.Boot && !n.Stay) {
				w.fail("%s is ready and runs %s, up %v, mounted %v", name, m.runs, m.up, m.mounted)
			}
			if w.plan.scheduled(n) && w.plan.Back && m.drain && !w.plan.works(n) && strings.HasPrefix(m.reason, "xcat-tower") {
				w.fail("%s is ready and still out: %s", name, m.reason)
			}
		case Failed:
			// The scripts of every boot end here, whether anybody hears it or not.
			if at.Why.Code == reason.PostsLate || e.Code == reason.PostsLate {
				w.fail("%s is said to be at its scripts still, and has status %s", name, m.status)
			}
		}
		// Whatever has not been given its image has what it had, or what a person gave it.
		switch State(e.To) {
		case Waiting, Skipped, Draining:
			if w.plan.Assign && !m.touched && m.assigned != n.Had {
				w.fail("%s goes to %s and is assigned %s", name, e.To, m.assigned)
			}
		}
	}
}

// after looks at what must be so at any time.
func (w *world) after(e task.Event) {
	in := 0
	for _, name := range e.Nodes {
		switch State(e.To) {
		case Draining, Assigning:
			w.went[name] = true
		case Held, Skipped, Waiting:
			delete(w.went, name)
		}
	}
	for i := range w.plan.Nodes {
		n := &w.plan.Nodes[i]
		at := w.run.Nodes[n.Name]
		if at.In && !w.plan.works(n) {
			in++
		}
	}
	// The first ones may have been more, and are still there when somebody does not wait for them.
	enters := e.What == task.Goes && (State(e.To) == Draining || State(e.To) == Assigning)
	if w.plan.ServerFanout > 0 && (w.plan.Boot || w.plan.Off) && enters {
		at := map[string]int{}
		for i := range w.plan.Nodes {
			if n := &w.plan.Nodes[i]; w.run.Nodes[n.Name].In && !w.plan.works(n) {
				for _, s := range n.Servers {
					new := slices.ContainsFunc(e.Nodes, func(name string) bool {
						n := w.run.plan[name]
						return !w.plan.works(n) && slices.Contains(n.Servers, s)
					})
					if at[s]++; at[s] > w.plan.ServerFanout && w.run.Passed && new {
						w.fail("%d nodes are on their way behind %s", at[s], s)
					}
				}
			}
		}
	}
	w.most = max(w.most, in)
	if (w.plan.Boot || w.plan.Off) && in > w.plan.Fanout {
		w.fail("%d nodes are on their way", in)
	}
	kinds := map[string]bool{}
	for _, n := range w.plan.Nodes {
		kinds[n.Profile] = true
	}
	most := max(w.plan.Canary, len(kinds))
	if w.chaos["unread"] > 0 { // One of a kind may come later, when it can be read.
		most = w.plan.Canary + len(kinds)
	}
	if !w.run.Passed && w.run.Phase == Canary && w.asks == 0 && len(w.went) > most {
		w.fail("%d nodes go first", len(w.went))
	}
}

// step has some time pass.
func (w *world) step(d time.Duration) {
	w.now = w.now.Add(d)
	w.happen()
	if w.slow != nil {
		for _, e := range w.pending {
			if d := w.slow(e.work, e.read); d > 0 && e.begun.IsZero() {
				e.begun = w.now
				e.at = w.now.Add(d)
			}
		}
	}
	// What ends now, in the order it was begun.
	var later []*event
	due := w.pending
	w.pending = nil
	for _, e := range due {
		if e.at.After(w.now) {
			later = append(later, e)
			continue
		}
		note := e.do()
		if note != nil && w.alive && e.owner == w.owner && w.run.Result == "" {
			w.add(*note)
		}
	}
	w.pending = append(later, w.pending...)
	if !w.alive {
		return
	}
	// Whoever takes over waits until the commands of the one before have ended.
	for _, e := range w.pending {
		if e.owner != w.owner && e.work != nil {
			return
		}
	}
	for round := 0; ; round++ {
		if round > 20 {
			w.fail("it does not come to rest")
		}
		s := Next(w.plan, w.run, w.doing(), w.world(), w.now)
		for _, e := range s.Events {
			w.add(e)
		}
		if s.Over {
			w.alive = false
			w.logf("the process ends")
			return
		}
		if len(s.Events) > 0 {
			continue
		}
		for _, k := range s.Do {
			w.begin(k)
		}
		for _, r := range s.Read {
			w.read(r)
		}
		return
	}
}

// doing is what this process has begun and what has not ended.
func (w *world) doing() []Work {
	var all []Work
	for _, e := range w.pending {
		if e.work != nil && e.owner == w.owner {
			all = append(all, *e.work)
		}
	}
	return all
}

func (w *world) world() World {
	// Nodes outside of the task load nothing here.
	return World{Loading: w.loading, Nodes: w.seen, Servers: w.known, Wrong: w.wrong, Hooks: w.hooks, Mute: w.noticed, Down: w.unheard, Unheard: w.missed}
}

// happen is what others do, and what goes wrong by itself.
func (w *world) happen() {
	for _, name := range w.names {
		m := w.nodes[name]
		if !m.up && !m.comes.IsZero() && !w.now.Before(m.comes) {
			m.up, m.comes, m.since = true, time.Time{}, w.now
			m.boot++
			if m.mounted = !m.sick; !m.stale {
				from := w.starts(w.run.plan[name])
				if len(from) == 0 { // Nobody answers it, and it tries again.
					m.up, m.boot, m.comes = false, m.boot-1, w.now.Add(time.Minute)
					if w.strands || w.chaos["server"] > 0 && w.rng.IntN(4) == 0 {
						w.logf("%s hangs", name)
						m.comes = time.Time{}
					}
					continue
				}
				m.runs = from[w.rng.IntN(len(from))]
			}
			m.status, m.statusAt = "postbooting", w.now.Format("01-02-2006 15:04:05")
			m.ended = w.now.Add(20 * time.Second)
			// Slurm's daemon is there early, and Slurm takes the node back unless it is drained.
			m.down = false
		}
		if m.up && !m.ended.IsZero() && w.now.After(m.ended) {
			switch heard := w.down.IsZero() && !w.cutOff(w.run.plan[name]); {
			case heard:
				m.status, m.statusAt, m.ended = "booted", w.now.Format("01-02-2006 15:04:05"), time.Time{}
			case w.now.Sub(m.ended) > 2*time.Minute: // It does not try for longer.
				w.logf("nobody hears that the scripts of %s have ended", name)
				m.ended = time.Time{}
			}
		}
		if m.jobs > 0 && !m.stuck && (!m.up || w.rng.Float64() < 0.004) {
			m.jobs = 0
		}
		if w.chance("job") && m.up && !m.drain && !m.down && m.jobs == 0 {
			m.jobs, m.freed = 1+w.rng.IntN(3), w.now
		}
	}
	if w.chance("undrain") {
		if name, m := w.some(); m.drain {
			w.logf("SOMEBODY gives %s back", name)
			m.drain, m.freed = false, w.now
		}
	}
	if w.chance("drain") {
		if name, m := w.some(); !m.drain {
			w.logf("SOMEBODY takes %s out", name)
			m.drain, m.reason = true, "broken disk [root@now]"
		}
	}
	if w.chance("nodeset") {
		if name, m := w.some(); m.assigned != "other" {
			w.logf("SOMEBODY assigns %s another image", name)
			m.assigned, m.boots, m.touched, m.changed = "other", "other", true, w.now
		}
	}
	if w.chance("lose") {
		name, m := w.some()
		w.logf("SOMEBODY takes %s out of the scheduler's configuration", name)
		m.lost = true
	}
	if w.chance("bmc") {
		name, m := w.some()
		w.logf("the BMC of %s changes its mind", name)
		m.bmc = !m.bmc
	}
	if w.chance("blind") {
		name, m := w.some()
		w.logf("the boot file of %s cannot be read any more", name)
		m.blind = true
	}
	if w.chance("wipe") && w.kernel["new"] {
		w.logf("SOMEBODY deletes the kernel that nodes load")
		w.kernel["new"], w.wiped = false, w.now
	}
	if w.chance("crash") {
		if name, m := w.some(); m.up {
			w.logf("%s restarts by itself", name)
			w.restart(name, m, time.Minute)
			m.ours, m.crashed = false, w.now
		}
	}
	if w.chaos["hang"] > 0 && w.chance("hang") {
		if name, m := w.some(); m.up {
			m.hung, m.hangs = w.now, w.now.Add(time.Duration(1+w.rng.IntN(60))*time.Minute)
			w.logf("%s hangs until %s", name, m.hangs.Format("15:04:05"))
		}
	}
	for _, name := range slices.Sorted(maps.Keys(w.servers)) {
		s := w.servers[name]
		switch {
		case s.up && w.chance("server"), !s.up && w.chaos["server"] > 0 && w.rng.IntN(800) == 0:
			s.up, s.changed = !s.up, w.now
			w.logf("the service node %s is up: %v", name, s.up)
		case s.has["new"] && w.chance("forget"):
			w.logf("SOMEBODY deletes the image on %s", name)
			s.has["new"], s.changed = false, w.now
		}
	}
	if w.chance("mute") && w.mute.IsZero() {
		w.logf("the scheduler falls silent")
		w.mute = w.now.Add(time.Duration(w.rng.IntN(50)) * time.Minute)
	}
	if !w.mute.IsZero() && w.now.After(w.mute) {
		w.mute = time.Time{}
	}
	if w.chance("down") && w.down.IsZero() {
		w.logf("xCAT goes down")
		w.down = w.now.Add(time.Duration(w.rng.IntN(50)) * time.Minute)
	}
	if !w.down.IsZero() && w.now.After(w.down) {
		w.down = time.Time{}
	}
	if w.alive && w.chance("change") {
		w.logf("SOMEBODY packs the image again")
		w.wrong["new"] = errors.New("packed again")
	}
	if w.alive && w.chance("kill") {
		w.kill()
	}
	if w.alive && w.chance("pause") {
		w.ask(Pause)
	}
	if w.alive && w.chance("abort") {
		w.ask(Abort)
	}
}

// restart has a node restart.
func (w *world) restart(name string, m *machine, takes time.Duration) {
	m.up, m.jobs, m.mounted, m.power, m.hangs = false, 0, false, true, time.Time{}
	m.status, m.statusAt = "powering-on", w.now.Format("01-02-2006 15:04:05")
	m.down = true
	if m.comes = w.now.Add(takes); m.broken && m.boots == "new" {
		m.comes = time.Time{}
	}
}

// begin has something done. It takes a while, and can go wrong.
func (w *world) begin(k Work) {
	w.logf("does %s %v fresh=%v %s", k.Verb, k.Nodes, k.Fresh, k.On)
	takes := time.Duration(1+w.rng.IntN(4)) * time.Second
	if k.Verb == Prepare || k.Verb == Leave {
		takes = time.Duration(5+w.rng.IntN(60)) * time.Second
	}
	for _, name := range k.Nodes {
		if k.Verb != RunHooks {
			w.allowed(k, name)
		}
	}
	if k.Verb == Copy {
		w.copy(k)
		return
	}
	if k.Fresh {
		for name, at := range w.run.Nodes {
			if at.State == Booting && !w.nodes[name].up {
				w.fail("the kernel is written while %s loads it", name)
			}
		}
	}
	w.pending = append(w.pending, &event{at: w.now.Add(takes), owner: w.owner, work: &k, do: func() *task.Event {
		if k.Verb == RunHooks {
			e := &task.Event{What: task.Hooked, On: k.On, Nodes: k.Nodes}
			if w.chance("hook") {
				e.Code = reason.Refusal
			}
			return e
		}
		e := &task.Event{What: task.Did, Verb: string(k.Verb), Nodes: k.Nodes, Failed: map[string]task.Why{}}
		broken := w.chance("xcat")
		for _, name := range k.Nodes {
			if why := w.done(k, name, broken); why.Code != "" {
				e.Failed[name] = why
			}
		}
		return e
	}})
}

// copy has an osimage copied to a service node.
func (w *world) copy(k Work) {
	if w.copies++; w.copies > copies || !w.plan.Copies || k.Image != "new" || w.wrong["new"] != nil {
		w.fail("the %dth copy of %s, wrong: %v", w.copies, k.Image, w.wrong)
	}
	s := w.servers[k.On]
	w.pending = append(w.pending, &event{at: w.now.Add(time.Duration(5+w.rng.IntN(120)) * time.Second), owner: w.owner, work: &k, do: func() *task.Event {
		w.copies--
		e := &task.Event{What: task.Did, Verb: string(Copy), On: k.On, To: k.Image}
		if !s.up || s.full || w.chance("xcat") {
			e.Code, e.About = reason.NotCarried, k.On+": made up"
			return e
		}
		s.has[k.Image] = true
		return e
	}})
}

// allowed looks whether something may be done to a node.
func (w *world) allowed(k Work, name string) {
	at, m, n := w.run.Nodes[name], w.nodes[name], w.run.plan[name]
	in := map[Verb][]State{Out: {Draining, Checking}, Return: {Returning}, Give: {Assigning}, Undo: {Undoing}, Leave: {Leaving},
		Restart: {Booting}, Halt: {Halting}, Prepare: {Checking, Mending}}[k.Verb]
	if !slices.Contains(in, at.State) {
		w.fail("%s to %s, which is %s", k.Verb, name, at.State)
	}
	// What happened in the last moments nobody can know.
	fresh := w.now.Sub(m.freed) < recent+10*time.Second
	switch k.Verb {
	case Restart, Leave, Halt:
		if w.plan.scheduled(n) && !fresh && (!m.drain || m.jobs > 0 && !w.cuts[name]) {
			w.fail("%s to %s with drain=%v and %d jobs", k.Verb, name, m.drain, m.jobs)
		}
		// It starts what it is meant to, unless somebody has changed that just now.
		if k.Verb == Restart && w.plan.Assign && w.now.Sub(m.changed) > recent+10*time.Second && w.now.Sub(w.wiped) > recent+10*time.Second && !w.moved(n) &&
			(!w.loads(n, "new") || len(w.starts(n)) == 0 || slices.ContainsFunc(w.starts(n), func(i string) bool { return i != "new" })) {
			w.fail("%s is restarted and would start %s", name, w.starts(n))
		}
		// One that hangs has some time to come round when something must be done on it first.
		if k.Verb != Leave && n.Leave && n.LeaveMust && !at.Left && w.hung(m) && at.Since.Sub(m.hung) > time.Minute+recent {
			w.fail("%s to %s without the steps that come before", k.Verb, name)
		}
		// One that hung until a moment ago looks as if it still did.
		if k.Verb == Restart && m.up && m.runs == n.To && w.now.Sub(m.hangs) > time.Minute+recent && w.plan.Assign && w.restarts[name] > 0 && at.Boots != bootID(name, m.boot) {
			w.fail("%s is restarted again", name)
		}
	case Return:
		if w.now.Sub(m.crashed) < recent+10*time.Second {
			break
		}
		if at.Then == Ready && !m.mounted && m.up {
			w.fail("%s is given back without its filesystems", name)
		}
		if at.Then != Ready && at.Then != Held && at.Then != Waiting && at.Then != Skipped && at.Then != Failed {
			w.fail("%s is given back and goes to %q", name, at.Then)
		}
		if m.up && !m.mounted && m.ours {
			w.fail("%s is given back without its filesystems, then %s", name, at.Then)
		}
	}
}

// done is what something comes to for a node.
func (w *world) done(k Work, name string, broken bool) task.Why {
	m := w.nodes[name]
	no := func(code string) task.Why { return task.Why{Code: code, About: "made up"} }
	switch k.Verb {
	case Out, Return:
		if !w.mute.IsZero() || broken || m.lost {
			return no(reason.Other)
		}
		if k.Verb == Return {
			if at := w.run.Nodes[name]; at.Bad() {
				if strings.HasPrefix(m.reason, "xcat-tower t47") {
					m.drain, m.reason = queue.Ours(at.Was), at.Was+" [root@now]"
				}
				return task.Why{}
			}
			// The program looks right before it does this.
			if m.unfit || !strings.HasPrefix(m.reason, "xcat-tower") {
				return no(reason.LowReg)
			}
			m.drain, m.down, m.reason = false, !m.up, ""
			return task.Why{}
		}
		if m.drain && !strings.HasPrefix(m.reason, "xcat-tower") {
			return no(reason.Other)
		}
		if m.slips {
			return task.Why{}
		}
		m.drain, m.reason = true, queue.Mark("t47", "new image")+" [root@now]"
	case Give, Undo:
		if !w.down.IsZero() || k.Verb == Undo && m.stuckTo {
			return no(reason.Other)
		}
		if broken { // The database has it, and the boot file does not.
			if m.assigned = k.Image; w.rng.IntN(2) == 0 {
				return no(reason.TooSlow)
			}
			return no(reason.Other)
		}
		if k.Verb == Give {
			w.kernel[k.Image] = w.kernel[k.Image] || k.Fresh
		}
		m.assigned, m.boots, m.touched = k.Image, k.Image, false
		for _, s := range w.run.plan[name].Servers {
			if w.servers[s].up {
				w.servers[s].files[name] = k.Image
			}
		}
	case Leave:
		if broken || w.hung(m) || w.cutOff(w.run.plan[name]) {
			return no(reason.ScriptFailed)
		}
		m.mounted, m.ours = false, true
	case Restart:
		if w.cutOff(w.run.plan[name]) {
			return no(reason.ServerSilent)
		}
		if !m.bmc || broken || !w.down.IsZero() {
			return no(reason.Refused)
		}
		w.restarts[name]++
		if m.deaf {
			return task.Why{}
		}
		m.ours = true
		w.restart(name, m, time.Duration(2+w.rng.IntN(6))*time.Minute)
	case Halt:
		if (!m.up || w.hung(m)) && (!m.bmc || !w.down.IsZero()) || broken || w.cutOff(w.run.plan[name]) {
			return no(reason.Refused)
		}
		if m.up && m.deaf {
			return task.Why{}
		}
		if m.up && !w.hung(m) && w.rng.IntN(4) == 0 { // It hangs on its way down.
			if w.rng.IntN(2) == 0 { // Its shell is gone already, and sshd is not.
				m.hung, m.hangs = w.now, w.now.Add(24*time.Hour)
			}
			return task.Why{}
		}
		m.up, m.power, m.jobs, m.mounted, m.ours, m.down, m.comes = false, false, 0, false, true, true, time.Time{}
	case Prepare:
		if !m.up || w.hung(m) || m.sick && m.runs == "new" || w.cutOff(w.run.plan[name]) {
			return no(reason.ScriptFailed)
		}
		m.mounted = true
	}
	return task.Why{}
}

// read has something read. What it finds is how it was at the beginning.
func (w *world) read(r Read) {
	for _, e := range w.pending { // Those that are being read already are not asked again.
		if e.read != nil && e.owner == w.owner && e.read.What == r.What {
			r.Nodes = slices.DeleteFunc(slices.Clone(r.Nodes), func(n string) bool { return slices.Contains(e.read.Nodes, n) })
		}
	}
	if len(r.Nodes) == 0 {
		return
	}
	if r.What == Serving {
		w.serving(r)
		return
	}
	began := w.now
	got := map[string]Seen{}
	takes := time.Second
	for _, name := range r.Nodes {
		m := w.nodes[name]
		s := Seen{}
		switch r.What {
		case Queue:
			s.Queue = fact.Some(queue.Node{State: m.queued(), Reason: m.reason, Jobs: fact.Some(m.jobs)})
			if !w.mute.IsZero() || m.lost {
				s.Queue = fact.Unknown[queue.Node](reason.New(reason.Other, "no controller"))
			}
		case Live:
			s.Status, s.StatusAt = m.status, m.statusAt
			switch {
			case w.hung(m) && !w.cutOff(w.run.plan[name]):
				s.Live = fact.Unknown[state.Running](reason.New(reason.AskFailed, "xdsh did not finish in 45s"))
				takes = 45 * time.Second
			case m.up && !w.cutOff(w.run.plan[name]):
				s.Live = fact.Some(state.Running{Image: m.runs, ID: "id-" + m.runs, BootID: bootID(name, m.boot), Since: m.since, Slurmd: !m.idle})
			case w.cutOff(w.run.plan[name]):
				s.Live = fact.Unknown[state.Running](reason.New(reason.ServerSilent, w.run.plan[name].Servers[0]))
				takes = max(takes, 6*time.Second)
			default:
				s.Live = fact.Unknown[state.Running](reason.New(reason.Silent, ""))
				takes = max(takes, 6*time.Second)
			}
		case Placing:
			n := w.run.plan[name]
			boots := m.boots
			for i, b := range w.starts(n) { // One that gives something else tells more.
				if i == 0 || b != m.assigned {
					boots = b
				}
			}
			s.Placed = Placed{Assigned: fact.Some(m.assigned), Boots: fact.Some(boots), Loads: fact.Some(w.loads(n, boots)), Has: fact.Some(w.loads(n, "new"))}
			if w.chance("unread") || m.blind || !w.down.IsZero() || w.cutOff(n) {
				why := reason.New(reason.Other, "it cannot be read")
				s.Placed = Placed{Assigned: fact.Unknown[string](why), Boots: fact.Unknown[string](why)}
			}
		case Power:
			if s.Power = fact.Some(m.power); !m.bmc || w.cutOff(w.run.plan[name]) {
				s.Power = fact.Unknown[bool](reason.New(reason.Refused, "no answer"))
			}
		}
		got[name] = s
	}
	silent, down := !w.mute.IsZero(), !w.down.IsZero()
	// off is since when a reading has told nothing.
	off := func(before time.Time, known bool) time.Time {
		switch {
		case known:
			return time.Time{}
		case before.IsZero():
			return began
		}
		return before
	}
	w.pending = append(w.pending, &event{at: w.now.Add(takes), owner: w.owner, read: &r, do: func() *task.Event {
		for name, g := range got {
			s := w.seen[name]
			switch r.What {
			case Queue:
				s.Queue, s.QueueAt, s.QueueCame, s.QueueOff = g.Queue, began, w.now, off(s.QueueOff, g.Queue.Known())
			case Live:
				s.Live, s.LiveAt, s.LiveCame, s.Status, s.StatusAt = g.Live, began, w.now, g.Status, g.StatusAt
			case Placing:
				s.Placed, s.PlacedAt, s.PlacedCame, s.PlacedOff = g.Placed, began, w.now, off(s.PlacedOff, g.Placed.Assigned.Known())
			case Power:
				s.Power, s.PowerAt, s.PowerCame = g.Power, began, w.now
			}
			w.seen[name] = s
		}
		switch r.What {
		case Queue:
			w.noticed = off(w.noticed, !silent)
		case Placing:
			w.unheard = off(w.unheard, !down)
		}
		if down {
			w.missed = w.now
		}
		return nil
	}})
}

// serving has service nodes looked at.
func (w *world) serving(r Read) {
	began, takes := w.now, 2*time.Second
	got := map[string]Server{}
	for _, name := range r.Nodes {
		s := w.servers[name]
		is := Server{At: began, Has: map[string]error{"new": nil}}
		if !s.has["new"] {
			is.Has["new"] = reason.New(reason.ServerLacks, name)
		}
		if !s.up {
			is, takes = Server{At: began, Why: reason.New(reason.SSH, "No route to host")}, 20*time.Second
		}
		got[name] = is
	}
	w.pending = append(w.pending, &event{at: w.now.Add(takes), owner: w.owner, read: &r, do: func() *task.Event {
		for name, is := range got {
			is.Came = w.now
			was := w.known[name]
			switch is.Back = was.Back; {
			case is.Why == nil && !was.Off.IsZero():
				is.Back = began
			case is.Why != nil && was.Off.IsZero():
				is.Off = began
			case is.Why != nil:
				is.Off = was.Off
			}
			w.known[name] = is
		}
		return nil
	}})
}

// queued is the state of a node in Slurm's words.
func (m *machine) queued() string {
	s := "IDLE"
	switch {
	case m.down:
		s = "DOWN"
	case m.jobs > 0:
		s = "MIXED"
	}
	if m.drain {
		s += "+DRAIN"
	}
	if m.reboot {
		s += "+REBOOT_REQUESTED"
	}
	if m.unfit {
		s += "+INVALID_REG"
	}
	return s
}

// till has time pass until the process has ended.
func (w *world) till(most time.Duration) {
	w.t.Helper()
	for end := w.now.Add(most); w.alive; {
		if w.now.After(end) {
			w.fail("it has not ended after %s: %s %v", most, w.run.Phase, w.count())
		}
		w.step(time.Duration(1+w.rng.IntN(3)) * time.Second)
	}
}

func (w *world) count() map[State]int {
	c := map[State]int{}
	for _, at := range w.run.Nodes {
		c[at.State]++
	}
	return c
}

// rest looks at a cluster that nobody works at any more.
func (w *world) rest() {
	w.t.Helper()
	// What was begun comes to its end.
	for len(w.pending) > 0 {
		w.step(time.Second)
	}
	// Nothing goes round and round. Each time that somebody goes on with it adds some.
	steps := map[string]int{}
	for _, e := range w.events {
		for _, n := range e.Nodes {
			if steps[n]++; steps[n] > 100+8*w.owner {
				w.fail("%s has %d events", n, steps[n])
			}
		}
	}
	again := Fold(w.plan, w.events)
	for _, name := range slices.Sorted(maps.Keys(w.run.Nodes)) {
		at, m := w.run.Nodes[name], w.nodes[name]
		if g := again.Nodes[name]; g.State != at.State || g.Boots != at.Boots || g.Had != at.Had || g.In != at.In {
			w.fail("%s is %+v by the record and %+v by the one that wrote it", name, g, at)
		}
		if !at.State.Final() && at.State != Held && at.State != Waiting {
			w.fail("%s is left as %s", name, at.State)
		}
		// One of two service nodes can have been gone while a node was given back what it had.
		if n := w.run.plan[name]; w.plan.Assign && !m.touched && n.Had != "" && (at.State == Waiting || at.State == Skipped) && !w.moved(n) && len(n.Servers) < 2 &&
			slices.ContainsFunc(w.starts(n), func(i string) bool { return i != n.Had }) {
			w.fail("%s is %s, and would start %v", name, at.State, w.starts(n))
		}
		ours := m.drain && strings.HasPrefix(m.reason, "xcat-tower t47")
		if ours && at.State != Failed && (at.State != Ready || w.plan.Back) {
			w.fail("%s is %s and still out of the scheduler: %s", name, at.State, m.reason)
		}
		// One that came back and did not get ready stays out. Nobody can give back a node
		// that Slurm finds unfit, nor one while Slurm is silent.
		if ours && !w.plan.Off && !at.Booted && at.Checks == 0 && !m.unfit && !m.lost && at.Why.Code != reason.QueueSilent && at.Why.Code != reason.ServerSilent && at.Why.Code != reason.NotTaken && at.Why.Code != reason.NoDaemon && at.Why.Code != reason.ScriptFailed {
			w.fail("%s was never restarted, has failed (%s %s) and is out", name, at.Why.Code, at.Why.About)
		}
	}
}
