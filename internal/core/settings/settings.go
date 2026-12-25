// Package settings is everything a site can set, what holds where it sets
// nothing, and what makes a value wrong.
package settings

import (
	"strings"
	"time"
)

// Settings is the configuration of a site. The names in the files are the ones
// in the tags.
type Settings struct {
	State     State              `toml:"state"`
	Screen    Screen             `toml:"screen"`
	XCAT      XCAT               `toml:"xcat"`
	Remote    Remote             `toml:"remote"`
	Protect   []Protect          `toml:"protect"`
	Hook      []Hook             `toml:"hook"`
	Scheduler Scheduler          `toml:"scheduler"`
	Build     Build              `toml:"build"`
	Prune     Prune              `toml:"prune"`
	Rollout   Rollout            `toml:"rollout"`
	Diagnose  Diagnose           `toml:"diagnose"`
	Watch     Watch              `toml:"watch"`
	Profile   map[string]Profile `toml:"profile"`
	Step      map[string]Step    `toml:"step"`
}

// State is where the program keeps its records.
type State struct {
	Dir      string `toml:"dir"` // "" is below xCAT's own configuration folder.
	KeepDays int    `toml:"keep_days"`
}

// Screen is how things are shown.
type Screen struct {
	ASCII bool   `toml:"ascii"`
	Theme string `toml:"theme"` // "dark" or "light". "" asks the terminal, and not every one answers.
}

// XCAT is how xCAT's own commands are called.
type XCAT struct {
	NodesPerCall int `toml:"nodes_per_call"` // For nodeset.
}

// Remote is how commands reach the nodes.
type Remote struct {
	SSHOptions string   `toml:"ssh_options"`
	Timeout    Duration `toml:"timeout"` // For one node to answer a question.
	Fanout     int      `toml:"fanout"`  // Nodes asked at the same time by one xdsh.
}

// Protect keeps nodes from being changed. No option lifts it.
type Protect struct {
	Nodes  string   `toml:"nodes"`
	Block  []string `toml:"block"`
	Reason string   `toml:"reason"`
}

// Hook is a command to run on this machine at a certain time.
type Hook struct {
	On       string   `toml:"on"`
	Tasks    []string `toml:"tasks"` // None: every one but rollback.
	Run      []string `toml:"run"`
	Timeout  Duration `toml:"timeout"`
	MustPass *bool    `toml:"must_pass"`
}

// Scheduler is where the jobs are.
type Scheduler struct {
	Kind        string   `toml:"kind"`  // "" looks for Slurm.
	Hosts       []string `toml:"hosts"` // Where its commands run, tried in turn. None: here.
	SSHOptions  string   `toml:"ssh_options"`
	NodeName    string   `toml:"node_name"` // What it calls the node {node}.
	DrainWait   Duration `toml:"drain_wait"`
	DrainFanout int      `toml:"drain_fanout"` // 0 is twice the rollout's fanout.
	Resume      *bool    `toml:"resume"`       // Give nodes back when they are ready.
}

// Build is what surrounds the making of an image.
type Build struct {
	Name   string            `toml:"name"` // The build's part of the osimage name.
	Env    map[string]string `toml:"env"`
	Before []string          `toml:"before"`
	After  []string          `toml:"after"`
}

// Prune is what stays when images are deleted that nobody uses.
type Prune struct {
	Keep int `toml:"keep"` // How many of the last ones of each osimage that was built.
}

// Rollout is how fast an image goes out, and when that stops.
type Rollout struct {
	Canary            int      `toml:"canary"`
	AfterCanary       string   `toml:"after_canary"`
	Fanout            int      `toml:"fanout"`
	ServerFanout      int      `toml:"server_fanout"`       // How many of those behind one service node. 0: as many as fanout.
	StopAfterFailures int      `toml:"stop_after_failures"` // 0 is 5 nodes or a tenth, whichever is less.
	BootTimeout       Duration `toml:"boot_timeout"`
	PostTimeout       Duration `toml:"post_timeout"`
	AnyPostscripts    bool     `toml:"ignore_postscripts"` // A node goes on although some have failed.
}

// Diagnose is where to look for the cause of a failure.
type Diagnose struct {
	ConsoleDir string `toml:"console_dir"`
	Rules      string `toml:"rules"`
}

// Watch is what is told of what somebody should look at, and how.
type Watch struct {
	After      Duration `toml:"after"`      // For how long something has to be so before a hook is told.
	Prometheus string   `toml:"prometheus"` // The file for node_exporter's textfile collector.
}

// Profile is a kind of node.
type Profile struct {
	Nodes         string   `toml:"nodes"`
	Boot          string   `toml:"boot"` // "by-hand": somebody switches it on.
	Leave         []string `toml:"leave"`
	Steps         []string `toml:"steps"`
	LeaveMustPass bool     `toml:"leave_must_pass"`
	WhenBMCSilent string   `toml:"when_bmc_silent"`
	Power         Power    `toml:"power"`
}

// Power is another tool's commands in place of rpower and rsetboot.
type Power struct {
	Status  []string `toml:"status"`
	On      []string `toml:"on"`
	Off     []string `toml:"off"`
	Reboot  []string `toml:"reboot"`
	Netboot []string `toml:"netboot"`
}

// Step is one thing that has to hold before a node can work.
type Step struct {
	Check   string   `toml:"check"`
	Run     string   `toml:"run"`
	Script  string   `toml:"script"`
	Here    []string `toml:"here"`
	Timeout Duration `toml:"timeout"`
	Retry   *int     `toml:"retry"`
	Fanout  int      `toml:"fanout"` // 0 is the rollout's.
}

// Default is what holds without a file.
func Default() *Settings {
	return &Settings{
		State:     State{KeepDays: 400},
		XCAT:      XCAT{NodesPerCall: 25},
		Remote:    Remote{Timeout: seconds(15), Fanout: 64},
		Scheduler: Scheduler{NodeName: "{node}", DrainWait: seconds(24 * 3600)},
		Build:     Build{Name: "{date}-{n}"},
		Prune:     Prune{Keep: 2},
		Rollout:   Rollout{Canary: 1, AfterCanary: "go", Fanout: 25, BootTimeout: seconds(1800), PostTimeout: seconds(900)},
		Watch:     Watch{After: seconds(120)},
	}
}

// Fill gives the parts of lists and tables what holds where they set nothing.
// It comes after the files are read: a default for something that is written any
// number of times has no place before.
func (s *Settings) Fill() {
	for i := range s.Hook {
		if s.Hook[i].Timeout == (Duration{}) {
			s.Hook[i].Timeout = seconds(300)
		}
		if s.Hook[i].MustPass == nil {
			must := decides[s.Hook[i].On]
			s.Hook[i].MustPass = &must
		}
	}
	for name, step := range s.Step {
		if step.Timeout == (Duration{}) {
			step.Timeout = seconds(300)
		}
		if step.Retry == nil {
			twice := 2
			step.Retry = &twice
		}
		if step.Fanout == 0 {
			step.Fanout = s.Rollout.Fanout
		}
		s.Step[name] = step
	}
	if s.Scheduler.DrainFanout == 0 {
		s.Scheduler.DrainFanout = 2 * s.Rollout.Fanout
	}
	if s.Scheduler.Resume == nil {
		yes := true
		s.Scheduler.Resume = &yes
	}
}

// Duration is a length of time as people write it: "90s", "22m", "24h".
type Duration struct {
	time.Duration
	bad string // What was written, when it is none.
}

func seconds(n int) Duration { return Duration{Duration: time.Duration(n) * time.Second} }

// UnmarshalText never fails: Check names a wrong value with all the others.
func (d *Duration) UnmarshalText(text []byte) error {
	v, err := time.ParseDuration(string(text))
	if err != nil || v <= 0 {
		*d = Duration{bad: string(text)}
		if d.bad == "" {
			d.bad = `""`
		}
		return nil
	}
	*d = Duration{Duration: v}
	return nil
}

// MarshalText writes it the way UnmarshalText reads it: a task keeps the settings that
// it goes by.
func (d Duration) MarshalText() ([]byte, error) { return []byte(d.String()), nil }

// String is the length without parts that are zero: "22m", not "22m0s".
func (d Duration) String() string {
	s := d.Duration.String()
	if strings.HasSuffix(s, "m0s") {
		s = strings.TrimSuffix(s, "0s")
	}
	if strings.HasSuffix(s, "h0m") {
		s = strings.TrimSuffix(s, "0m")
	}
	return s
}
