//go:build linux

package deploy

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/kanggu12/xcat-tower/internal/core/fact"
	"github.com/kanggu12/xcat-tower/internal/core/queue"
	"github.com/kanggu12/xcat-tower/internal/core/reason"
	"github.com/kanggu12/xcat-tower/internal/core/rollout"
	"github.com/kanggu12/xcat-tower/internal/core/state"
	"github.com/kanggu12/xcat-tower/internal/core/task"
	"github.com/kanggu12/xcat-tower/internal/machine/store"
	"github.com/kanggu12/xcat-tower/internal/machine/xcat"
)

// In these tests time runs faster: ten minutes pass in a second.
const speed = 600

var began = time.Now()

func now() time.Time { return began.Add(speed * time.Since(began)) }

// pass has some of that time pass.
func pass(d time.Duration) { time.Sleep(d / speed) }

// box is a node of a cluster that does not exist.
type box struct {
	assigned, boots, runs string
	boot                  int
	up                    time.Time // From when on it is up.
	drain, down           bool
	reason                string
	jobs                  int
	stalls                bool // ssh gets through to it, and then its shell hangs.
	silent                bool // Its BMC.
	off, hangs            bool // It does not go down, or come back.
	sick                  bool // It does not get ready.
	restarts, readied     int
}

type fake struct {
	mu     sync.Mutex
	t      *testing.T
	boxes  map[string]*box
	kernel map[string]bool
	mute   bool // The scheduler does not answer.
	down   bool // xCAT does not.
	asked  map[string]int
	hooks  []Call
	traces map[string]error // What the logs have about nodes that do not come back.
	since  time.Time        // From when on they were read.
	refuse map[string]error // What a hook says.
	left   int              // How often something from before still runs.
	// The service nodes, each with the osimages that it has. nil: it does not answer.
	servers map[string]map[string]bool
	carried []string
	slow    bool          // A copy takes until it is stopped.
	sicken  time.Duration // How much longer the steps take on a node that does not get through.
	// before is called before a node is restarted.
	kept *os.File
}

func newFake(t *testing.T, names ...string) *fake {
	c := &fake{t: t, boxes: map[string]*box{}, kernel: map[string]bool{"old": true}, asked: map[string]int{}, refuse: map[string]error{}}
	for _, n := range names {
		c.boxes[n] = &box{assigned: "old", boots: "old", runs: "old", boot: 1}
	}
	return c
}

func (c *fake) lock(what string) func() {
	c.mu.Lock()
	c.asked[what]++
	return c.mu.Unlock
}

func (c *fake) Queue(_ context.Context, nodes []*rollout.Node) (map[string]fact.Of[queue.Node], error) {
	defer c.lock("queue")()
	if c.mute {
		return nil, errors.New("no controller")
	}
	all := map[string]fact.Of[queue.Node]{}
	for _, n := range nodes {
		b := c.boxes[n.Name]
		q := queue.Node{State: "IDLE", Reason: b.reason, Jobs: fact.Some(b.jobs)}
		if b.jobs > 0 {
			q.State = "ALLOCATED"
		}
		if b.down {
			q.State = "DOWN"
		}
		if b.drain {
			q.State += "+DRAIN"
		}
		if now().Before(b.up) {
			q.State += "+NOT_RESPONDING"
		}
		all[n.Name] = fact.Some(q)
	}
	return all, nil
}

func (c *fake) Life(_ context.Context, nodes []*rollout.Node) (map[string]Life, error) {
	defer c.lock("life")()
	if c.down {
		return nil, errors.New("no xcatd")
	}
	all := map[string]Life{}
	for _, n := range nodes {
		b := c.boxes[n.Name]
		l := Life{Live: fact.Unknown[state.Running](reason.New(reason.Silent, "")), Status: "booting", StatusAt: fmt.Sprint(b.boot)}
		if now().After(b.up) {
			l.Live = fact.Some(state.Running{Image: b.runs, ID: "id-" + b.runs, BootID: fmt.Sprint(n.Name, "-", b.boot), Since: b.up, Slurmd: true})
			l.Status = "booted"
		}
		if b.stalls && b.boot > 1 && now().After(b.up) {
			l.Live = fact.Unknown[state.Running](reason.New(reason.AskFailed, "xdsh did not finish in 45s"))
		}
		all[n.Name] = l
	}
	return all, nil
}

func (c *fake) Places(_ context.Context, nodes []*rollout.Node) (*Places, error) {
	defer c.lock("places")()
	if c.down {
		return nil, errors.New("no xcatd")
	}
	p := &Places{Nodes: map[string]rollout.Placed{}, Fine: map[string]bool{"old": true, "new": true}, Loading: map[string]bool{"new": false}}
	for _, n := range nodes {
		b := c.boxes[n.Name]
		p.Nodes[n.Name] = rollout.Placed{Assigned: fact.Some(b.assigned), Boots: fact.Some(b.boots), Loads: fact.Some(c.kernel[b.boots]), Has: fact.Some(c.kernel[n.To])}
	}
	return p, nil
}

func (c *fake) Power(_ context.Context, nodes []*rollout.Node) map[string]fact.Of[bool] {
	defer c.lock("power")()
	all := map[string]fact.Of[bool]{}
	for _, n := range nodes {
		if all[n.Name] = fact.Some(!c.boxes[n.Name].off); c.boxes[n.Name].silent {
			all[n.Name] = fact.Unknown[bool](reason.New(reason.Refused, "timeout"))
		}
	}
	return all
}

func (c *fake) Out(_ context.Context, nodes []*rollout.Node, words string) map[string]error {
	pass(time.Second)
	defer c.lock("out")()
	for _, n := range nodes {
		c.boxes[n.Name].drain, c.boxes[n.Name].reason = true, words+" [root@now]"
	}
	return nil
}

func (c *fake) Back(_ context.Context, nodes []*rollout.Node) map[string]error {
	pass(time.Second)
	defer c.lock("back")()
	for _, n := range nodes {
		b := c.boxes[n.Name]
		if !strings.HasPrefix(b.reason, "xcat-tower t") {
			c.t.Errorf("%s is given back, and is out for %q", n.Name, b.reason)
		}
		b.drain, b.down, b.reason = false, false, ""
	}
	return nil
}

func (c *fake) Restore(_ context.Context, nodes []*rollout.Node, words string) map[string]error {
	defer c.lock("restore")()
	for _, n := range nodes {
		c.boxes[n.Name].drain, c.boxes[n.Name].reason = queue.Ours(words), words
	}
	return nil
}

func (c *fake) Assign(_ context.Context, nodes []*rollout.Node, image string, fresh bool) map[string]error {
	pass(2 * time.Second)
	defer c.lock("assign")()
	if fresh {
		c.kernel[image] = true
	}
	for _, n := range nodes {
		c.boxes[n.Name].assigned, c.boxes[n.Name].boots = image, image
	}
	return nil
}

func (c *fake) Start(_ context.Context, nodes []Start) map[string]error {
	pass(2 * time.Second)
	defer c.lock("start")()
	for _, n := range nodes {
		b := c.boxes[n.Name]
		if b.jobs > 0 && !n.Cut || !b.drain && !n.Outside {
			c.t.Errorf("%s is restarted with %d jobs, out %v", n.Name, b.jobs, b.drain)
		}
		// Slurm has it as down from then on. It keeps the reason of one that is drained.
		b.down = b.drain
		b.restarts++
		b.boot, b.runs, b.up = b.boot+1, b.boots, now().Add(4*time.Minute)
		if b.hangs {
			b.up = now().Add(1000 * time.Hour)
		}
	}
	return nil
}

func (c *fake) Halt(_ context.Context, nodes []Start) map[string]error {
	pass(2 * time.Second)
	defer c.lock("halt")()
	failed := map[string]error{}
	for _, n := range nodes {
		b := c.boxes[n.Name]
		if b.jobs > 0 || !b.drain && !n.Outside {
			c.t.Errorf("%s is switched off with %d jobs, out %v", n.Name, b.jobs, b.drain)
		}
		switch {
		case n.Within && b.hangs: // It says that it does it.
		case !n.Within && b.silent:
			failed[n.Name] = reason.New(reason.Refused, "timeout")
		default:
			b.off, b.up = true, now().Add(1000*time.Hour)
		}
	}
	return failed
}

func (c *fake) Leave(_ context.Context, nodes []*rollout.Node, came func([]string, error)) {
	came(names(nodes), nil)
}

func (c *fake) Prepare(_ context.Context, nodes []*rollout.Node, came func([]string, error)) {
	pass(10 * time.Second)
	unlock := c.lock("prepare")
	var well, sick []string
	for _, n := range nodes {
		if c.boxes[n.Name].readied++; c.boxes[n.Name].sick {
			sick = append(sick, n.Name)
		} else {
			well = append(well, n.Name)
		}
	}
	unlock()
	if len(well) > 0 {
		came(well, nil)
	}
	if len(sick) > 0 {
		pass(c.sicken)
		came(sick, reason.New(reason.NotReady, "gpfs: no license"))
	}
}

func (c *fake) Hook(_ context.Context, call Call) error {
	defer c.lock("hook")()
	c.hooks = append(c.hooks, call)
	return c.refuse[call.On]
}

func (c *fake) Lost(_ context.Context, nodes []*rollout.Node, since time.Time) map[string]error {
	defer c.lock("lost")()
	c.since = since
	all := map[string]error{}
	for _, n := range nodes {
		if why := c.traces[n.Name]; why != nil {
			all[n.Name] = why
		}
	}
	return all
}

func (c *fake) Serving(_ context.Context, servers, images []string) (map[string]Serves, error) {
	defer c.lock("serving")()
	if !slices.Equal(images, []string{"new"}) {
		c.t.Errorf("asked for %v", images)
	}
	all := map[string]Serves{}
	for _, s := range servers {
		if all[s] = (Serves{Why: reason.New(reason.SSH, "No route to host")}); c.servers[s] != nil {
			all[s] = Serves{Has: map[string]error{"new": reason.New(reason.ServerLacks, s)}}
			if c.servers[s]["new"] {
				all[s] = Serves{Has: map[string]error{"new": nil}}
			}
		}
	}
	return all, nil
}

func (c *fake) Carry(ctx context.Context, server, image string) error {
	if c.slow {
		<-ctx.Done()
		return ctx.Err()
	}
	pass(time.Minute)
	defer c.lock("carry")()
	c.carried = append(c.carried, image+" to "+server)
	if c.servers[server]["full"] {
		return reason.New(reason.NotCarried, server+": No space left on device")
	}
	c.servers[server][image] = true
	return nil
}

func (c *fake) Left([]*rollout.Node) bool {
	defer c.lock("left")()
	c.left--
	return c.left >= 0
}

func (c *fake) Keep(f *os.File) { c.kept = f }

// change does something to a node from outside.
func (c *fake) change(name string, do func(b *box)) {
	c.mu.Lock()
	defer c.mu.Unlock()
	do(c.boxes[name])
}

// plan is a rollout to these nodes.
func plan(names ...string) *rollout.Plan {
	p := &rollout.Plan{Drain: true, Assign: true, Boot: true, Back: true, Canary: 1, Fanout: 4, DrainAhead: 8, StopAfter: 2, PerCall: 25,
		DrainWait: 24 * time.Hour, BootTimeout: 30 * time.Minute, PostTimeout: 15 * time.Minute}
	for _, n := range names {
		p.Nodes = append(p.Nodes, rollout.Node{Name: n, To: "new", ToID: "id-new", Had: "old", Ran: "old", RanID: "id-old", Boot: n + "-1", StatusAt: "1", Well: true})
	}
	return p
}

func some(n int) []string {
	var all []string
	for i := range n {
		all = append(all, fmt.Sprintf("n%02d", i+1))
	}
	return all
}

// job is a task on the made-up cluster.
type job struct {
	t *testing.T
	s *store.Store
	c *fake
	p *rollout.Plan
}

func begin(t *testing.T, c *fake, p *rollout.Plan) *job {
	t.Helper()
	s, err := store.Open(filepath.Join(t.TempDir(), "state"), false)
	if err != nil {
		t.Fatal(err)
	}
	j := &job{t: t, s: s, c: c, p: p}
	j.new(p)
	return j
}

// new writes a task down.
func (j *job) new(p *rollout.Plan) {
	j.t.Helper()
	_, lock, err := j.s.Begin(task.Plan{Kind: "deploy", At: now()}, nil, p)
	if err != nil {
		j.t.Fatal(err)
	}
	lock.Release()
}

// clocked is a record whose processes begin in the time of these tests. Take has the real one,
// which is behind.
type clocked struct {
	*store.Record
	at time.Time // When the last one began.
}

func (c clocked) Events() ([]task.Event, error) {
	all, err := c.Record.Events()
	at := c.at
	for i, e := range slices.Backward(all) {
		if e.What == task.Started {
			all[i].At = at
		}
		at = all[i].At
	}
	return all, err
}

// run has a process work at the task.
func (j *job) run(ctx context.Context, change func(e *Engine)) error {
	j.t.Helper()
	r, err := j.s.Take(j.p.Task)
	if err != nil {
		j.t.Fatal(err)
	}
	defer r.Close()
	r.Now = now
	e := &Engine{Plan: j.p, Record: clocked{r, now()}, Cluster: j.c, Others: r.Others, Why: "new image", Now: now, Tick: time.Second / speed, Hooks: map[string]bool{}}
	if change != nil {
		change(e)
	}
	return e.Run(ctx)
}

// ask asks the task for something.
func (j *job) ask(what string) {
	j.t.Helper()
	if _, err := j.s.Ask(j.p.Task, store.Request{What: what, By: "me", At: now()}); err != nil {
		j.t.Error(err)
	}
}

// is is where the task and its nodes are: "done: ready 5, failed 1".
func (j *job) is() string {
	j.t.Helper()
	events, err := j.s.Events(j.p.Task)
	if err != nil {
		j.t.Fatal(err)
	}
	r := rollout.Fold(j.p, events)
	of := map[string]int{}
	for _, at := range r.Nodes {
		of[string(at.State)]++
	}
	text := r.Result
	if text == "" {
		text = string(r.Phase)
		if r.Why.Code != "" {
			text += " " + r.Why.Code
		}
	}
	for _, s := range slices.Sorted(maps.Keys(of)) {
		text += fmt.Sprintf(", %s %d", s, of[s])
	}
	return text
}

func (j *job) want(want string) {
	j.t.Helper()
	if got := j.is(); got != want {
		events, _ := j.s.Events(j.p.Task)
		for _, e := range events {
			j.t.Logf("%s %s %s to=%s nodes=%v code=%s %s %v", e.At.Format("15:04:05"), e.What, e.Verb, e.To, e.Nodes, e.Code, e.About, e.Failed)
		}
		j.t.Errorf("it is %q, want %q", got, want)
	}
}

func TestAWholeRollout(t *testing.T) {
	names := some(12)
	c := newFake(t, names...)
	c.boxes["n03"].jobs = 2
	c.boxes["n05"].drain, c.boxes["n05"].reason = true, "disk [ann@now]" // Somebody else's.
	j := begin(t, c, plan(names...))
	go func() {
		pass(25 * time.Minute)
		c.change("n03", func(b *box) { b.jobs = 0 })
	}()
	if err := j.run(t.Context(), nil); err != nil {
		t.Fatal(err)
	}
	j.want("done, ready 12")
	for n, b := range c.boxes {
		if b.runs != "new" || b.restarts != 1 || b.readied != 1 || b.drain != (n == "n05") {
			t.Errorf("%s: %+v", n, b)
		}
	}
	if c.boxes["n05"].reason != "disk [ann@now]" {
		t.Errorf("n05 is out for %q", c.boxes["n05"].reason)
	}
	// Twelve nodes are not twelve commands: those that come back together go on together.
	if c.asked["assign"] > 10 || c.kept == nil {
		t.Errorf("asked %v", c.asked)
	}
}

// Another process goes on where the one before was stopped, wherever that was.
func TestStoppedAndGoneOnWith(t *testing.T) {
	names := some(5)
	c := newFake(t, names...)
	c.left = 3
	j := begin(t, c, plan(names...))
	for i := 0; ; i++ {
		if i > 200 {
			t.Fatal("it never ends")
		}
		ctx, cancel := context.WithTimeout(t.Context(), time.Duration(20+37*i%90)*time.Millisecond)
		err := j.run(ctx, nil)
		cancel()
		if err == nil {
			break
		}
		if !errors.Is(err, context.DeadlineExceeded) {
			t.Fatal(err)
		}
	}
	j.want("done, ready 5")
	for n, b := range c.boxes {
		if b.runs != "new" || b.restarts != 1 || b.drain {
			t.Errorf("%s: %+v", n, b)
		}
	}
	if c.left > 0 {
		t.Error("it did not wait for what was left")
	}
}

// Why a node has not come back is found out when it is given up, and hooks hear of it.
// The image is copied to the service nodes first, and only nodes behind one that has it go.
func TestBehindServiceNodes(t *testing.T) {
	c := newFake(t, some(9)...)
	c.servers = map[string]map[string]bool{"sn1": {}, "sn2": nil, "sn3": {"full": true}}
	p := plan(some(9)...)
	p.Copies = true
	for i := range p.Nodes {
		p.Nodes[i].Servers = []string{[]string{"sn1", "sn2", "sn3"}[i%3]}
	}
	j := begin(t, c, p)
	if err := j.run(t.Context(), nil); err != nil {
		t.Fatal(err)
	}
	events, err := j.s.Events(p.Task)
	if err != nil {
		t.Fatal(err)
	}
	run := rollout.Fold(p, events)
	for i := range p.Nodes {
		n := &p.Nodes[i]
		at, b := run.Nodes[n.Name], c.boxes[n.Name]
		want := map[string]task.Why{"sn1": {}, "sn2": {Code: reason.ServerSilent, About: "sn2"}, "sn3": {Code: reason.NotCarried, About: "sn3: No space left on device"}}[n.Servers[0]]
		if at.Why != want || (b.restarts > 0) != (want.Code == "") || b.drain {
			t.Errorf("%s behind %s: %s %+v, restarted %d times, out %v", n.Name, n.Servers[0], at.State, at.Why, b.restarts, b.drain)
		}
	}
	if n := slices.Index(c.carried, "new to sn1"); n < 0 || slices.Index(c.carried[n+1:], "new to sn1") >= 0 || len(c.carried) != 6 {
		t.Errorf("carried %v", c.carried)
	}
	if len(run.Copying) > 0 {
		t.Errorf("still copying to %v", run.Copying)
	}
}

// Whoever stops the task does not wait for gigabytes.
func TestACopyIsStopped(t *testing.T) {
	c := newFake(t, "n01")
	c.servers, c.slow = map[string]map[string]bool{"sn1": {}}, true
	p := plan("n01")
	p.Copies, p.Nodes[0].Servers = true, []string{"sn1"}
	j := begin(t, c, p)
	go func() {
		time.Sleep(200 * time.Millisecond)
		j.ask(rollout.Pause)
	}()
	ctx, stop := context.WithTimeout(t.Context(), 20*time.Second)
	defer stop()
	if err := j.run(ctx, nil); err != nil {
		t.Fatal(err)
	}
	// Somebody goes on with it, and it is copied then.
	c.slow = false
	j.ask(rollout.Resume)
	if err := j.run(ctx, nil); err != nil || c.boxes["n01"].runs != "new" || len(c.carried) != 1 {
		t.Errorf("%v, runs %s, carried %v", err, c.boxes["n01"].runs, c.carried)
	}
}

func TestWhyANodeIsLost(t *testing.T) {
	names := some(4)
	c := newFake(t, names...)
	for _, n := range names[1:] {
		c.boxes[n].hangs = true
	}
	c.traces = map[string]error{"n02": reason.New(reason.FileRefused, "404 /a"), "n03": reason.New(reason.FileRefused, "404 /a")}
	p := plan(names...)
	p.StopAfter = 10
	j := begin(t, c, p)
	if err := j.run(t.Context(), func(e *Engine) { e.Hooks[rollout.NodeFailed] = true }); err != nil {
		t.Fatal(err)
	}
	j.want("failed, failed 3, ready 1")
	events, err := j.s.Events(p.Task)
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]string{"n02": "file-refused 404 /a", "n03": "file-refused 404 /a", "n04": "not-back booting"}
	r := rollout.Fold(p, events)
	for n, why := range want {
		if at := r.Nodes[n]; at.Why.Code+" "+at.Why.About != why {
			t.Errorf("%s has failed for %+v, not %s", n, at.Why, why)
		}
	}
	for _, call := range c.hooks {
		if n := call.Nodes[0]; call.Why.Code+" "+call.Why.About != want[n] {
			t.Errorf("the hook for %s was told %+v", n, call.Why)
		}
	}
	if len(c.hooks) != 3 {
		t.Errorf("%d hooks were called", len(c.hooks))
	}
	// From before the restart on: what the logs have is not from the start before.
	if up := now().Sub(c.since); up < p.BootTimeout || up > 2*time.Hour {
		t.Errorf("the logs were read from %s ago on", up)
	}
}

func TestPauseAndAbort(t *testing.T) {
	names := some(8)
	c := newFake(t, names...)
	j := begin(t, c, plan(names...))
	go func() {
		pass(8 * time.Minute) // The first one is ready, and others are on their way.
		j.ask(rollout.Pause)
	}()
	if err := j.run(t.Context(), nil); err != nil {
		t.Fatal(err)
	}
	is := j.is()
	if !strings.HasPrefix(is, "paused aborted, ready ") || !strings.Contains(is, "waiting") {
		t.Fatalf("it is %q", is)
	}
	// Nobody has asked for anything: nothing happens.
	asked := maps.Clone(c.asked)
	if err := j.run(t.Context(), nil); err != nil {
		t.Fatal(err)
	}
	if j.want(is); !maps.Equal(asked, c.asked) {
		t.Errorf("asked %v, before that %v", c.asked, asked)
	}
	for n, b := range c.boxes {
		if b.drain || b.runs != b.assigned {
			t.Errorf("%s: %+v", n, b)
		}
	}
	j.ask(rollout.Abort)
	if err := j.run(t.Context(), nil); err != nil {
		t.Fatal(err)
	}
	j.want("stopped" + strings.TrimPrefix(is, "paused aborted"))
}

func TestFailuresAndHooks(t *testing.T) {
	names := some(6)
	c := newFake(t, names...)
	c.boxes["n01"].sick = true
	c.refuse[rollout.NodeFailed] = errors.New("no mail")
	j := begin(t, c, plan(names...))
	all := map[string]bool{rollout.Before: true, rollout.CanaryDone: true, rollout.NodeFailed: true, rollout.Done: true, rollout.Stopped: true}
	hooks := func(e *Engine) { e.Hooks = all }
	if err := j.run(t.Context(), hooks); err != nil {
		t.Fatal(err)
	}
	j.want("paused canary-failed, failed 1, waiting 5")
	if b := c.boxes["n01"]; !b.drain || !strings.HasPrefix(b.reason, "xcat-tower t1: new image") {
		t.Errorf("n01: %+v", b)
	}
	j.ask(rollout.Resume)
	if err := j.run(t.Context(), hooks); err != nil {
		t.Fatal(err)
	}
	j.want("failed, failed 1, ready 5")
	var said []string
	for _, h := range c.hooks {
		said = append(said, strings.TrimSuffix(fmt.Sprintf("%s %s %s", h.On, h.Result, h.Why.Code), " "))
	}
	want := []string{"task.before", "node.failed  not-ready", "task.stopped paused canary-failed", "task.before", "canary.done", "task.done failed"}
	for i := range said {
		said[i] = strings.TrimSpace(said[i])
	}
	if !slices.Equal(said, want) {
		t.Errorf("hooks: %q", said)
	}
	if a, b := c.hooks[1].ID, c.hooks[5].ID; !strings.HasPrefix(a, "t1:") || !strings.HasSuffix(a, ":node.failed:n01") || !strings.HasSuffix(b, ":task.done") {
		t.Errorf("called %q and %q", a, b)
	}

	// A hook says no: nothing was done, and nobody has to come back to it.
	c.refuse[rollout.Before] = reason.New(reason.Refusal, "not at night")
	for _, b := range c.boxes {
		b.assigned, b.drain = "old", false
	}
	j.p = plan(names...)
	j.new(j.p)
	if err := j.run(t.Context(), hooks); err != nil {
		t.Fatal(err)
	}
	j.want("failed, waiting 6")
}

// Whatever does not answer is not asked again and again.
func TestNobodyAnswers(t *testing.T) {
	names := some(3)
	c := newFake(t, names...)
	c.mute, c.down = true, true
	j := begin(t, c, plan(names...))
	go func() {
		pass(5 * time.Minute)
		c.mu.Lock()
		if c.asked["queue"] < 5 || c.asked["queue"] > 40 {
			t.Errorf("asked %v", c.asked)
		}
		c.mute = false
		c.mu.Unlock()
		pass(5 * time.Minute)
		c.mu.Lock()
		defer c.mu.Unlock()
		if c.asked["life"] > 40 || c.asked["places"] > 40 || c.asked["assign"] > 0 {
			t.Errorf("asked %v", c.asked)
		}
		c.down = false
	}()
	if err := j.run(t.Context(), nil); err != nil {
		t.Fatal(err)
	}
	j.want("done, ready 3")
}

// Nodes are asked to switch themselves off first, and then their BMCs.
func TestSwitchedOff(t *testing.T) {
	names := some(5)
	c := newFake(t, names...)
	c.boxes["n01"].hangs, c.boxes["n02"].silent = true, true
	p := plan(names...)
	p.Assign, p.Boot, p.Back, p.Off, p.Canary = false, false, false, true, 0
	j := begin(t, c, p)
	if err := j.run(t.Context(), nil); err != nil {
		t.Fatal(err)
	}
	j.want("done, ready 5")
	for n, b := range c.boxes {
		if !b.off || !b.drain || b.assigned != "old" || b.restarts > 0 {
			t.Errorf("%s: %+v", n, b)
		}
	}
	if c.asked["halt"] != 3 || c.asked["places"] > 0 { // Four, the fifth, and the BMC of the one that hangs.
		t.Errorf("asked %v", c.asked)
	}
}

// A person gives a node back in the moment in which it is about to be restarted.
func TestTheLastLook(t *testing.T) {
	n := &rollout.Node{Name: "n01"}
	c := newFake(t, "n01", "n02", "n03", "n04")
	c.boxes["n01"].jobs = 1
	c.boxes["n02"].drain, c.boxes["n02"].jobs = true, 1
	c.boxes["n03"].drain = true
	c.boxes["n04"].drain, c.boxes["n04"].jobs = true, 1
	nodes := []Start{{Node: n}, {Node: &rollout.Node{Name: "n02"}}, {Node: &rollout.Node{Name: "n03"}}, {Node: &rollout.Node{Name: "n04", Cut: true}}}
	e := &Engine{Plan: &rollout.Plan{Drain: true}, run: &rollout.Run{Cuts: map[string]bool{}}}
	got := last(t.Context(), c, nodes, e.sure(nodes), 0, c.Start)
	if len(got) != 3 || got["n01"].Error() != "given-back" || got["n02"].Error() != "given-back" || c.boxes["n03"].restarts != 1 {
		t.Errorf("got %v", got)
	}
	e.run.Cuts["n04"] = true
	if got := last(t.Context(), c, nodes, e.sure(nodes), 0, c.Start); len(got) != 2 || c.boxes["n04"].restarts != 1 {
		t.Errorf("got %v", got)
	}
	c.boxes["n03"].restarts = 1
	c.mute = true
	if got := last(t.Context(), c, nodes, e.sure(nodes), 0, c.Start); len(got) != 4 || c.boxes["n03"].restarts != 1 {
		t.Errorf("got %v", got)
	}
}

// Between the last look and a command a person can have taken a node out. Theirs is the reason
// that stays, and what was out before is so again.
func TestOutAndBack(t *testing.T) {
	c := newFake(t, "n01", "n02", "n03", "n04")
	c.boxes["n02"].drain, c.boxes["n02"].reason = true, "bad fan [ann@now]"
	p := plan("n01", "n02", "n03", "n04")
	p.Task = "t7"
	e := &Engine{Plan: p, Cluster: c, Why: "deploy", run: rollout.Fold(p, nil)}
	nodes := []*rollout.Node{&p.Nodes[0], &p.Nodes[1], &p.Nodes[2], &p.Nodes[3]}
	if got := e.out(t.Context(), nodes); len(got) != 0 {
		t.Errorf("got %v", got)
	}
	e.run.Nodes["n03"].Was, e.run.Nodes["n04"].Was = "xcat-tower t3: deploy", "Not responding"
	if got := e.back(t.Context(), nodes, e.was(nodes)); len(got) != 0 {
		t.Errorf("got %v", got)
	}
	for n, want := range map[string]string{"n01": "", "n02": "bad fan [ann@now]", "n03": "xcat-tower t3: deploy", "n04": "Not responding"} {
		if b := c.boxes[n]; b.reason != want || b.drain != (n == "n02" || n == "n03") {
			t.Errorf("%s is out: %v, for %q", n, b.drain, b.reason)
		}
	}
}

// What an earlier task has left out is taken, also when Slurm has it down since it restarted.
func TestLeftOutAndDown(t *testing.T) {
	c := newFake(t, "n01", "n02")
	for _, b := range c.boxes {
		b.drain, b.reason = true, "xcat-tower t40: deploy [root@now]"
	}
	c.boxes["n01"].down = true
	p := plan("n01", "n02")
	p.Nodes[0].Again = true
	j := begin(t, c, p)
	if err := j.run(t.Context(), nil); err != nil {
		t.Fatal(err)
	}
	j.want("done, ready 2")
	for n, b := range c.boxes {
		if b.drain || b.down || b.restarts != 1 {
			t.Errorf("%s: %+v", n, *b)
		}
	}
}

// Nothing can be read of a node that hangs when it is asked. It fails like one that stays away,
// also when it is the last one and there is no other that would answer.
func TestTheLastOneHangs(t *testing.T) {
	c := newFake(t, "n01", "n02")
	c.boxes["n02"].stalls = true
	j := begin(t, c, plan("n01", "n02"))
	if err := j.run(t.Context(), nil); err != nil {
		t.Fatal(err)
	}
	j.want("failed, failed 1, ready 1")
}

// It is xdsh that does not work when it has asked nobody. One that waits for a node has.
func TestUnasked(t *testing.T) {
	no := reason.New(reason.AskFailed, "xdsh: no answer")
	silent, hung := reason.New(reason.Silent, ""), &xcat.Hung{Why: reason.New(reason.AskFailed, "xdsh did not finish in 45s")}
	for _, c := range []struct {
		why  []error
		want error
	}{{[]error{no, no}, no}, {[]error{no, silent}, nil}, {[]error{hung}, nil}, {[]error{hung, hung}, nil}, {[]error{nil, no}, nil}, {nil, nil}} {
		live := map[string]fact.Of[state.Running]{}
		for i, why := range c.why {
			if live[fmt.Sprint(i)] = fact.Some(state.Running{}); why != nil {
				live[fmt.Sprint(i)] = fact.Unknown[state.Running](why)
			}
		}
		if got := unasked(live); got != c.want {
			t.Errorf("%v: got %v, want %v", c.why, got, c.want)
		}
	}
}

// One node on which a step takes long does not keep the others from work.
func TestAStepThatHangs(t *testing.T) {
	names := some(4)
	c := newFake(t, names...)
	c.boxes["n03"].sick, c.sicken = true, 20*time.Minute
	p := plan(names...)
	p.Canary = 0
	j := begin(t, c, p)
	if err := j.run(t.Context(), nil); err != nil {
		t.Fatal(err)
	}
	j.want("failed, failed 1, ready 3")
	events, _ := j.s.Events(j.p.Task)
	var last, bad time.Time
	for _, e := range events {
		switch {
		case e.What == task.Goes && e.To == string(rollout.Ready):
			last = e.At
		case e.What == task.Goes && e.To == string(rollout.Failed):
			bad = e.At
		}
	}
	if bad.Sub(last) < 10*time.Minute {
		t.Errorf("the others were ready %s before", bad.Sub(last))
	}
}

// full is a record on a disk that gets full.
type full struct {
	Record
	after int
}

func (f *full) Put(e task.Event) (task.Event, error) {
	if f.after--; f.after < 0 {
		return e, errors.New("no space left on device")
	}
	return f.Record.Put(e)
}

// Without a record nothing is done. Nodes that were only taken out go back all the same.
func TestTheDiskIsFull(t *testing.T) {
	names := some(4)
	for after := range 12 {
		c := newFake(t, names...)
		c.boxes["n02"].jobs, c.boxes["n03"].jobs = 1, 1
		j := begin(t, c, plan(names...))
		err := j.run(t.Context(), func(e *Engine) { e.Record = &full{e.Record, after} })
		if err == nil || !strings.Contains(err.Error(), "no space") {
			t.Fatalf("after %d: %v", after, err)
		}
		events, _ := j.s.Events(j.p.Task)
		r := rollout.Fold(j.p, events)
		for n, b := range c.boxes {
			at := r.Nodes[n].State
			if b.drain && (at == rollout.Waiting || at == rollout.Draining) {
				t.Errorf("after %d: %s is %s and out", after, n, at)
			}
			if b.assigned != "old" && at == rollout.Waiting || b.restarts > 0 && at == rollout.Draining {
				t.Errorf("after %d: %s is %s: %+v", after, n, at, b)
			}
		}
	}
}

// Another task has taken some of the nodes while this one was stopped.
func TestOthersHaveNodes(t *testing.T) {
	names := some(4)
	c := newFake(t, names...)
	j := begin(t, c, plan(names...))
	other := map[string]store.Hold{"n02": {Task: &store.Task{Plan: task.Plan{ID: "t9"}}, State: rollout.Assigning}}
	if err := j.run(t.Context(), func(e *Engine) { e.Others = other }); err != nil {
		t.Fatal(err)
	}
	j.want("failed, ready 3, skipped 1")
	if c.boxes["n02"].assigned != "old" {
		t.Errorf("n02: %+v", c.boxes["n02"])
	}

	// It is in the middle of this one, and the other one works there now.
	p := plan(names...)
	p.Canary = 0
	for i := range p.Nodes {
		p.Nodes[i].ByHand = true
	}
	c = newFake(t, names...)
	j = begin(t, c, p)
	if err := j.run(t.Context(), nil); err != nil {
		t.Fatal(err)
	}
	j.want("held, held 4")
	other["n02"] = store.Hold{Task: &store.Task{Plan: task.Plan{ID: "t9"}, Running: true}, State: rollout.Booting}
	j.ask(rollout.Resume)
	if err := j.run(t.Context(), func(e *Engine) { e.Others = other }); err != nil {
		t.Fatal(err)
	}
	j.want("paused in-task, held 4")
}
