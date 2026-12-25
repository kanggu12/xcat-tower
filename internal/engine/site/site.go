// Package site is this machine's xCAT and scheduler, called the way the settings
// say.
package site

import (
	"cmp"
	"context"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/kanggu12/xcat-tower/internal/core/cluster"
	"github.com/kanggu12/xcat-tower/internal/core/fact"
	"github.com/kanggu12/xcat-tower/internal/core/reason"
	"github.com/kanggu12/xcat-tower/internal/core/settings"
	"github.com/kanggu12/xcat-tower/internal/engine/look"
	"github.com/kanggu12/xcat-tower/internal/machine/config"
	"github.com/kanggu12/xcat-tower/internal/machine/run"
	"github.com/kanggu12/xcat-tower/internal/machine/slurm"
	"github.com/kanggu12/xcat-tower/internal/machine/store"
	"github.com/kanggu12/xcat-tower/internal/machine/xcat"
)

// Site answers what look asks.
type Site struct {
	*xcat.XCAT
	Files *config.Files
	Slurm *slurm.Slurm // nil: there is none to ask.
}

// Open finds xCAT on this machine. env is this program's environment.
func Open(files *config.Files, env []string) (*Site, error) {
	root := "/opt/xcat"
	for _, e := range env {
		if v, ok := strings.CutPrefix(e, "XCATROOT="); ok && v != "" {
			root = v
		}
	}
	if _, err := os.Stat(root + "/bin/lsdef"); err != nil {
		return nil, reason.New(reason.NoXCAT, root)
	}
	s := &Site{Files: files, XCAT: &xcat.XCAT{
		Root: root, Run: run.Local{}, Env: xcat.Environ(root, env),
		Zone: zone("/etc/localtime"), SSHOptions: files.Remote.SSHOptions, Fanout: files.Remote.Fanout, Wait: files.Remote.Timeout.Duration,
	}}
	d := files.Scheduler
	if d.Kind == "slurm" || d.Kind == "" && (len(d.Hosts) > 0 || slurm.Here()) {
		s.Slurm = &slurm.Slurm{Run: run.Local{}, Env: slurm.Environ(env), Hosts: d.Hosts, SSHOptions: d.SSHOptions}
	}
	return s, nil
}

// zone is the time zone of this machine's services, xCAT's daemon among them. TZ in
// the shell of whoever runs this program says nothing about them.
func zone(file string) *time.Location {
	data, err := os.ReadFile(file)
	if err != nil {
		return time.UTC // As the C library has it without this file.
	}
	loc, err := time.LoadLocationFromTZData("local", data)
	if err != nil {
		return time.UTC
	}
	return loc
}

// Queue asks the scheduler.
func (s *Site) Queue(ctx context.Context) (look.Queue, error) {
	if s.Slurm == nil {
		return look.Queue{Sure: s.Files.Scheduler.Kind == "none"}, nil
	}
	nodes, err := s.Slurm.Nodes(ctx)
	return look.Queue{Kind: "slurm", Nodes: nodes, Name: s.QueueName}, err
}

// QueueName is what the scheduler calls a node.
func (s *Site) QueueName(node string) string {
	short, _, _ := strings.Cut(node, ".") // xCAT may have it with its domain.
	return strings.ReplaceAll(s.Files.Scheduler.NodeName, "{node}", short)
}

// Power asks whether nodes are on, each with the command of its profile.
func (s *Site) Power(ctx context.Context, nodes []cluster.Node) map[string]fact.Of[bool] {
	all := make(map[string]fact.Of[bool], len(nodes))
	if len(nodes) == 0 {
		return all
	}
	var of map[string]string
	if slices.ContainsFunc(slices.Collect(maps.Values(s.Files.Profile)), func(p settings.Profile) bool { return len(p.Power.Status) > 0 }) {
		var err error
		if of, err = s.profiles(ctx); err != nil {
			// Which nodes have another command is not known, so none is asked with what
			// could be the wrong one.
			for _, n := range nodes {
				all[n.Name] = fact.Unknown[bool](err)
			}
			return all
		}
	}
	return s.PowerOf(ctx, nodes, of)
}

// PowerOf is Power for nodes whose profiles are known.
func (s *Site) PowerOf(ctx context.Context, nodes []cluster.Node, of map[string]string) map[string]fact.Of[bool] {
	all := make(map[string]fact.Of[bool], len(nodes))
	groups := map[string][]string{} // By the profile whose command it is, or "".
	for _, n := range nodes {
		switch name := of[n.Name]; {
		case len(s.Files.Profile[name].Power.Status) > 0:
			groups[name] = append(groups[name], n.Name)
		case n.Mgt != "": // Without it there is nothing that rpower could ask.
			groups[""] = append(groups[""], n.Name)
		}
	}
	var mu sync.Mutex
	var wg sync.WaitGroup
	for name, some := range groups {
		wg.Add(1)
		go func() {
			defer wg.Done()
			got := s.XCAT.Power(ctx, some, s.Files.Profile[name].Power.Status)
			mu.Lock()
			defer mu.Unlock()
			maps.Copy(all, got)
		}()
	}
	wg.Wait()
	return all
}

// Profile is the name of the profile a node is in, or "". It is an error for a
// node to be in two.
func (s *Site) Profile(ctx context.Context, node string) (string, error) {
	of, err := s.profiles(ctx)
	return of[node], err
}

// Settings returns the settings files that were read.
func (s *Site) Settings() []string { return s.Files.Names }

// Profiles reports a node that is in two profiles, or a noderange in the settings
// that xCAT does not take.
func (s *Site) Profiles(ctx context.Context) error {
	if _, err := s.profiles(ctx); err != nil {
		return err
	}
	for _, p := range s.Files.Protect {
		if _, err := s.Range(ctx, p.Nodes); err != nil {
			return err
		}
	}
	return nil
}

// Members returns the profile of each node that is in one.
func (s *Site) Members(ctx context.Context) (map[string]string, error) { return s.profiles(ctx) }

// profiles returns the profile of each node that is in one.
func (s *Site) profiles(ctx context.Context) (map[string]string, error) {
	of := map[string]string{}
	for _, name := range slices.Sorted(maps.Keys(s.Files.Profile)) {
		members, err := s.Range(ctx, s.Files.Profile[name].Nodes)
		if err != nil {
			return nil, err
		}
		for _, n := range members {
			if other, ok := of[n]; ok {
				return nil, reason.New(reason.TwoProfiles, n+": "+other+", "+name)
			}
			of[n] = name
		}
	}
	return of, nil
}

// Records opens the records of this program: in the folder of the settings, or beside
// the other files of xCAT, which a management node that takes over has too. With read
// nothing is made or changed.
func (s *Site) Records(ctx context.Context, read bool) (*store.Store, error) {
	dir, err := s.kept(ctx)
	if err != nil {
		return nil, err
	}
	return store.Open(dir, read)
}

// kept is the folder of the records.
func (s *Site) kept(ctx context.Context) (string, error) {
	if dir := s.Files.State.Dir; dir != "" {
		return dir, nil
	}
	site, err := s.Site(ctx)
	if err != nil {
		// What was done can be read while xCAT is down, and somebody has to be told that it is.
		// The records are where xCAT has its files, but for a site that has moved those.
		if _, no := os.Stat(filepath.Join(usual, "xcat-tower", "format")); no == nil {
			return filepath.Join(usual, "xcat-tower"), nil
		}
		return "", err
	}
	return filepath.Join(cmp.Or(site["xcatconfdir"], usual), "xcat-tower"), nil
}

// usual is the folder of xCAT's own files.
const usual = "/etc/xcat"

// Clock is the time in the zone of the machine, which its logs are written in. A shell can
// have another one.
func (s *Site) Clock() time.Time { return time.Now().In(cmp.Or(s.Zone, time.Local)) }

// Kept is the folder of the records, and an error when they cannot be used. For a user
// who is not root it is "": the records are root's, and nothing is wrong with that.
func (s *Site) Kept(ctx context.Context) (string, error) {
	if os.Geteuid() != 0 {
		return "", nil
	}
	dir, err := s.kept(ctx)
	if err == nil {
		_, err = store.Open(dir, true)
	}
	return dir, err
}
