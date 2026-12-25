//go:build linux

package deploy

import (
	"cmp"
	"maps"
	"slices"
	"strings"

	"github.com/kanggu12/xcat-tower/internal/core/nodes"
	"github.com/kanggu12/xcat-tower/internal/core/queue"
	"github.com/kanggu12/xcat-tower/internal/core/rollout"
	"github.com/kanggu12/xcat-tower/internal/core/settings"
)

// Command is something that a plan would run, and for whom.
type Command struct {
	Nodes  []string // In the order of xCAT.
	Line   string
	Within bool   // It is run on the nodes, and not here.
	Step   string // The step that it is for. It is run only where the check of that does not pass.
}

// Commands are those that a plan would run, in the order in which a node gets them. All
// nodes are in one that gets the same. In truth they come in parts, as places get free.
func (p *Plan) Commands(set *settings.Settings, name func(node string) string, note string) []Command {
	var all []Command
	add := func(within bool, line func(some []string) string, which func(n *rollout.Node) bool) {
		var some []string
		for i := range p.Nodes {
			if n := &p.Nodes[i]; which(n) {
				some = append(some, n.Name)
			}
		}
		if len(some) > 0 {
			all = append(all, Command{Nodes: some, Line: line(some), Within: within})
		}
	}
	noderange := func(some []string) string { return strings.Join(nodes.Fold(some), ",") }
	slurm := func(what string) func(some []string) string {
		return func(some []string) string {
			own := make([]string, len(some))
			for i, n := range some {
				own[i] = name(n)
			}
			return "scontrol update NodeName=" + nodes.Hosts(own) + " " + what
		}
	}
	custom := func(command []string) func(some []string) string {
		return func(some []string) string {
			return strings.ReplaceAll(strings.Join(command, " "), "{nodes}", noderange(some))
		}
	}
	xcat := func(before, after string) func(some []string) string {
		return func(some []string) string { return before + " " + noderange(some) + " " + after }
	}
	goes := func(n *rollout.Node) bool { return !n.Stay && (!n.ByHand || p.Off) } // It is restarted, or switched off.
	// What somebody else has out of the scheduler is theirs to give back.
	ours := func(n *rollout.Node) bool { return !n.Outside && n.Apart == "" && goes(n) }
	profiles := map[string]bool{}
	images := map[string]bool{}
	for i := range p.Nodes {
		profiles[p.Nodes[i].Profile], images[p.Nodes[i].To] = true, true
	}
	steps := func(of func(settings.Profile) []string, which func(n *rollout.Node) bool) {
		for _, profile := range slices.Sorted(maps.Keys(profiles)) {
			for _, step := range of(set.Profile[profile]) {
				s := set.Step[step]
				line := s.Run
				switch {
				case s.Script != "":
					line = s.Script
				case len(s.Here) > 0:
					line = strings.Join(s.Here, " ")
				}
				before := len(all)
				if line == "" { // It is only waited for.
					line, step = s.Check, ""
				}
				add(len(s.Here) == 0, func(some []string) string { return strings.ReplaceAll(line, "{nodes}", noderange(some)) },
					func(n *rollout.Node) bool { return n.Profile == profile && which(n) })
				if len(all) > before {
					all[before].Step = step
				}
			}
		}
	}

	for _, c := range p.Cargo {
		all = append(all, Command{Nodes: c.Nodes, Line: "rsync " + p.View.Images[c.Image].RootImgDir + " " + c.Server + ":"})
	}
	if p.Drain {
		add(false, slurm(`State=DRAIN Reason="`+queue.Mark("tN", cmp.Or(note, p.Kind))+`"`), ours)
	}
	if p.Assign {
		for _, image := range slices.Sorted(maps.Keys(images)) {
			add(false, xcat("nodeset", "osimage="+image), func(n *rollout.Node) bool { return n.To == image })
		}
	}
	if p.Boot || p.Off {
		steps(func(x settings.Profile) []string { return x.Leave }, func(n *rollout.Node) bool { return n.Well && goes(n) })
	}
	switch {
	case p.Off:
		add(true, func([]string) string { return "systemctl poweroff" }, func(n *rollout.Node) bool { return n.Well })
		for _, profile := range slices.Sorted(maps.Keys(profiles)) {
			line := xcat("rpower", "off")
			if off := set.Profile[profile].Power.Off; len(off) > 0 {
				line = custom(off)
			}
			add(false, line, func(n *rollout.Node) bool { return n.Profile == profile && !n.Well })
		}
	case p.Boot:
		own := func(n *rollout.Node) bool { // The site has a command for it.
			ways := set.Profile[n.Profile].Power
			return len(ways.Reboot)+len(ways.On)+len(ways.Netboot) > 0
		}
		plain := func(mgt ...string) func(n *rollout.Node) bool {
			return func(n *rollout.Node) bool { return goes(n) && !own(n) && slices.Contains(mgt, n.Mgt) }
		}
		for _, uefi := range []bool{false, true} {
			line := xcat("rsetboot", "net")
			if uefi {
				line = xcat("rsetboot", "net -u")
			}
			add(false, line, func(n *rollout.Node) bool {
				told := goes(n) && slices.Contains([]string{"ipmi", "openbmc"}, n.Mgt) && len(set.Profile[n.Profile].Power.Netboot) == 0
				return told && !n.Disk && (n.UEFI && n.Mgt == "ipmi") == uefi
			})
		}
		add(false, xcat("rpower", "boot"), func(n *rollout.Node) bool {
			return plain("ipmi", "openbmc", "blade", "kvm", "esx", "rhevm")(n) || plain("hmc", "ivm", "fsp")(n) && n.Disk
		})
		add(false, func(some []string) string { return "rnetboot " + noderange(some) }, func(n *rollout.Node) bool { return plain("hmc", "ivm", "fsp")(n) && !n.Disk })
		for _, profile := range slices.Sorted(maps.Keys(profiles)) {
			ways := set.Profile[profile].Power
			mine := func(up bool) func(n *rollout.Node) bool {
				return func(n *rollout.Node) bool { return n.Profile == profile && own(n) && goes(n) && n.Well == up }
			}
			if len(ways.Netboot) > 0 {
				add(false, custom(ways.Netboot), func(n *rollout.Node) bool { return (mine(true)(n) || mine(false)(n)) && !n.Disk })
			}
			for _, way := range []struct {
				command []string
				up      bool
			}{{ways.Reboot, true}, {ways.On, false}} {
				if len(way.command) == 0 {
					way.command = []string{"rpower", "{nodes}", "boot"}
				}
				add(false, custom(way.command), mine(way.up))
			}
		}
	}
	if !p.Off && (p.Boot || !p.Assign) {
		steps(func(x settings.Profile) []string { return x.Steps }, func(n *rollout.Node) bool { return !n.Stay })
	}
	if p.Drain && p.Back {
		add(false, slurm("State=RESUME"), ours)
	}
	return all
}
