package settings

import (
	"fmt"
	"maps"
	"slices"
	"strings"
)

// Problem is something wrong in the settings.
type Problem struct {
	Path  string // "step.gpfs.timeout", "hook[1].on"
	Code  string
	About string
}

// The codes of problems.
const (
	Unknown     = "unknown-key"
	Empty       = "empty"        // It has to be set.
	NoTime      = "no-time"      // About: what was written.
	TooSmall    = "too-small"    // About: the least it can be.
	OneOf       = "one-of"       // About: what it can be.
	NotAbsolute = "not-absolute" // About: the path.
	NoStep      = "no-step"      // About: the step that is defined nowhere.
	NoNodes     = "no-nodes"     // A command without {nodes}.
	NoNode      = "no-node"      // A name without {node}.
	OnlyOne     = "only-one"     // About: the settings of which one can be there.
	NotHere     = "not-here"     // About: what this setting belongs to.
	EnvSecret   = "env-secret"   // A value with a password.
	Quotes      = "quotes"       // Options with quotes, which xCAT does not understand.
	NameChars   = "name-chars"   // About: a name with characters it cannot have.
)

// decides are the times at which a hook can stop what is going on, and does
// unless it is told not to.
var decides = map[string]bool{"build.done": true, "task.before": true, "canary.done": true}

var (
	times = []string{"build.done", "task.before", "canary.done", "node.failed", "task.done", "task.stopped", "watch.changed"}
	tasks = []string{"build", "commit", "import", "assign", "deploy", "rollback", "power on", "power off", "power reboot", "recover", "prune", "abort"}
)

// Check returns everything that is wrong, in the order of the settings' names.
func (s *Settings) Check() []Problem {
	c := &checker{}
	if s.State.Dir != "" {
		c.absolute("state.dir", s.State.Dir)
	}
	c.least("state.keep_days", s.State.KeepDays, 1)
	c.least("xcat.nodes_per_call", s.XCAT.NodesPerCall, 1)
	c.time("remote.timeout", s.Remote.Timeout)
	c.words("remote.ssh_options", s.Remote.SSHOptions)
	c.least("remote.fanout", s.Remote.Fanout, 1)
	for i, p := range s.Protect {
		at := fmt.Sprintf("protect[%d]", i)
		c.set(at+".nodes", p.Nodes)
		c.set(at+".reason", p.Reason)
		// To block the power and leave the image open would let a deployment assign
		// what it can never start.
		if !slices.Equal(p.Block, []string{"image"}) && !slices.Equal(p.Block, []string{"image", "power"}) {
			c.add(at+".block", OneOf, `["image"], ["image", "power"]`)
		}
	}
	for i, h := range s.Hook {
		at := fmt.Sprintf("hook[%d]", i)
		c.oneOf(at+".on", h.On, times...)
		c.command(at+".run", h.Run)
		c.time(at+".timeout", h.Timeout)
		for _, t := range h.Tasks {
			c.oneOf(at+".tasks", t, tasks...)
		}
		if len(h.Tasks) > 0 && h.On == "watch.changed" { // No task does that.
			c.add(at+".tasks", NotHere, strings.Join(times[:len(times)-1], ", "))
		}
		if h.MustPass != nil && *h.MustPass && !decides[h.On] {
			c.add(at+".must_pass", NotHere, strings.Join(slices.Sorted(maps.Keys(decides)), ", "))
		}
	}
	s.checkScheduler(c)
	s.checkBuild(c)
	c.least("rollout.canary", s.Rollout.Canary, 1)
	c.oneOf("rollout.after_canary", s.Rollout.AfterCanary, "go", "stop")
	c.oneOf("screen.theme", s.Screen.Theme, "", "dark", "light")
	c.least("rollout.fanout", s.Rollout.Fanout, 1)
	c.least("rollout.server_fanout", s.Rollout.ServerFanout, 0)
	c.least("rollout.stop_after_failures", s.Rollout.StopAfterFailures, 0)
	c.time("rollout.boot_timeout", s.Rollout.BootTimeout)
	c.time("rollout.post_timeout", s.Rollout.PostTimeout)
	c.time("watch.after", s.Watch.After)
	for at, path := range map[string]string{"diagnose.console_dir": s.Diagnose.ConsoleDir, "diagnose.rules": s.Diagnose.Rules, "watch.prometheus": s.Watch.Prometheus} {
		if path != "" {
			c.absolute(at, path)
		}
	}
	for name, p := range s.Profile {
		s.checkProfile(c, name, p)
	}
	for name, step := range s.Step {
		checkStep(c, name, step)
	}
	slices.SortStableFunc(c.found, func(a, b Problem) int { return strings.Compare(a.Path, b.Path) })
	return c.found
}

func (s *Settings) checkScheduler(c *checker) {
	d := s.Scheduler
	c.oneOf("scheduler.kind", d.Kind, "", "slurm", "none")
	if !strings.Contains(d.NodeName, "{node}") {
		c.add("scheduler.node_name", NoNode, "")
	}
	for _, h := range d.Hosts {
		if h == "" || strings.HasPrefix(h, "-") || strings.ContainsAny(h, " \t") {
			c.add("scheduler.hosts", NameChars, h) // It would be an option of ssh.
		}
	}
	c.words("scheduler.ssh_options", d.SSHOptions)
	c.time("scheduler.drain_wait", d.DrainWait)
	c.least("scheduler.drain_fanout", d.DrainFanout, 0)
}

func (s *Settings) checkBuild(c *checker) {
	if name := s.Build.Name; !strings.Contains(name, "{n}") || strings.ContainsAny(name, "/ \t,") {
		c.add("build.name", NameChars, name)
	}
	for name, value := range s.Build.Env {
		at := "build.env." + name
		if !isVariable(name) {
			c.add(at, NameChars, name)
		}
		// Every task keeps the settings that it went by, so it would be in many files.
		if hasPassword(value) {
			c.add(at, EnvSecret, "")
		}
	}
	if len(s.Build.After) > 0 && len(s.Build.Before) == 0 {
		c.add("build.after", NotHere, "build.before")
	}
}

// isVariable reports whether a shell takes a name for that of a variable.
func isVariable(name string) bool {
	for i, r := range name {
		letter := r == '_' || r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z'
		if !letter && (i == 0 || r < '0' || r > '9') {
			return false
		}
	}
	return name != ""
}

// hasPassword reports whether an address has somebody's name in it, which is where a
// password goes: "http://me:secret@proxy", or without the "http://".
func hasPassword(value string) bool {
	_, rest, ok := strings.Cut(value, "://")
	if ok {
		return strings.Contains(rest, "@")
	}
	who, _, ok := strings.Cut(value, "@")
	return ok && strings.Contains(who, ":")
}

func (s *Settings) checkProfile(c *checker, name string, p Profile) {
	at := "profile." + name
	c.set(at+".nodes", p.Nodes)
	c.oneOf(at+".boot", p.Boot, "", "by-hand")
	for key, steps := range map[string][]string{"leave": p.Leave, "steps": p.Steps} {
		for _, step := range steps {
			if _, ok := s.Step[step]; !ok {
				c.add(at+"."+key, NoStep, step)
			}
		}
	}
	for key, command := range map[string][]string{
		"status": p.Power.Status, "on": p.Power.On, "off": p.Power.Off, "reboot": p.Power.Reboot, "netboot": p.Power.Netboot,
	} {
		if len(command) > 0 && !slices.ContainsFunc(command, func(a string) bool { return strings.Contains(a, "{nodes}") }) {
			c.add(at+".power."+key, NoNodes, "")
		}
	}
}

func checkStep(c *checker, name string, s Step) {
	at := "step." + name
	// The name is part of file names, records and lines that are read by programs.
	if strings.Trim(name, "abcdefghijklmnopqrstuvwxyz0123456789-") != "" {
		c.add(at, NameChars, name)
	}
	// Without a check a step could only believe what its command says.
	c.set(at+".check", s.Check)
	ways := 0
	for _, way := range []bool{s.Run != "", s.Script != "", len(s.Here) > 0} {
		if way {
			ways++
		}
	}
	if ways > 1 {
		c.add(at, OnlyOne, "run, script, here")
	}
	if s.Script != "" {
		c.absolute(at+".script", s.Script)
	}
	c.time(at+".timeout", s.Timeout)
	c.least(at+".fanout", s.Fanout, 0)
	if s.Retry != nil {
		c.least(at+".retry", *s.Retry, 0)
	}
}

// checker gathers problems.
type checker struct{ found []Problem }

func (c *checker) add(path, code, about string) {
	c.found = append(c.found, Problem{path, code, about})
}

func (c *checker) set(path, value string) {
	if strings.TrimSpace(value) == "" {
		c.add(path, Empty, "")
	}
}

func (c *checker) command(path string, args []string) {
	if len(args) == 0 || args[0] == "" {
		c.add(path, Empty, "")
	}
}

func (c *checker) absolute(path, value string) {
	if !strings.HasPrefix(value, "/") {
		c.add(path, NotAbsolute, value)
	}
}

// words takes options that are cut at their blanks, by xCAT as well. A quote would
// become part of a word.
func (c *checker) words(path, value string) {
	if strings.ContainsAny(value, "'\"\\") {
		c.add(path, Quotes, "")
	}
}

func (c *checker) least(path string, value, least int) {
	if value < least {
		c.add(path, TooSmall, fmt.Sprint(least))
	}
}

func (c *checker) time(path string, d Duration) {
	if d.bad != "" {
		c.add(path, NoTime, d.bad)
	}
}

func (c *checker) oneOf(path, value string, allowed ...string) {
	if slices.Contains(allowed, value) {
		return
	}
	shown := make([]string, 0, len(allowed))
	for _, a := range allowed {
		if a != "" { // Not setting it at all is the way to that one.
			shown = append(shown, a)
		}
	}
	c.add(path, OneOf, strings.Join(shown, ", "))
}
