// Package slurm is the only one that calls Slurm's commands.
package slurm

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/kanggu12/xcat-tower/internal/core/fact"
	"github.com/kanggu12/xcat-tower/internal/core/queue"
	"github.com/kanggu12/xcat-tower/internal/core/reason"
	"github.com/kanggu12/xcat-tower/internal/machine/run"
)

// answer is how long one of its commands may take. With no controller at all they
// give up by themselves after about nine seconds.
const answer = 30 * time.Second

// folders are where Slurm is when it is not in PATH: its own packages have it in
// the first, and many sites build it into the second.
const folders = "/usr/bin:/opt/slurm/bin"

// Slurm is a Slurm that can be asked.
type Slurm struct {
	Run        run.Runner
	Env        []string
	Hosts      []string // The hosts its commands run on, the first that answers. None: this machine.
	SSHOptions string
	Again      time.Duration // How long to wait before asking again. 0 is a second.
	// Keep stays open in the commands that change something, as run.Cmd has it.
	Keep *os.File
}

// Here reports whether this machine has Slurm's commands.
func Here() bool { return find("scontrol") != "scontrol" }

// find returns the path of a command, or its bare name when it is nowhere: the
// attempt to run that says what is missing.
func find(name string) string {
	if p, err := exec.LookPath(name); err == nil {
		return p
	}
	for _, dir := range strings.Split(folders, ":") {
		if p, err := exec.LookPath(dir + "/" + name); err == nil {
			return p
		}
	}
	return name
}

// Environ is the environment of its commands, made from this program's own.
func Environ(own []string) []string {
	env := []string{"LC_ALL=C"}
	path := ""
	for _, e := range own {
		name, value, _ := strings.Cut(e, "=")
		switch name {
		case "PATH":
			path = value + ":"
		case "HOME", "USER", "LOGNAME", "SLURM_CONF", "SSH_AUTH_SOCK":
			env = append(env, e)
		}
	}
	return append(env, "PATH="+path+folders)
}

// call runs a command of Slurm's and returns what it answered.
func (s *Slurm) call(ctx context.Context, args ...string) (string, error) {
	var keep *os.File
	if slices.Contains(args, "update") {
		keep = s.Keep
	}
	if len(s.Hosts) == 0 {
		r, err := s.Run.Run(ctx, run.Cmd{Args: append([]string{find(args[0])}, args[1:]...), Env: s.Env, Timeout: answer, Keep: keep})
		return r.Stdout, err
	}
	line := "PATH=$PATH:" + folders
	for _, a := range args {
		line += " " + quote(a)
	}
	var errs []error
	for _, host := range s.Hosts {
		ssh := append([]string{"ssh"}, strings.Fields(s.SSHOptions)...)
		// Never a question for a password: nobody is there to answer it.
		ssh = append(ssh, "-o", "BatchMode=yes", "-o", "ConnectTimeout=5", "--", host, line)
		r, err := s.Run.Run(ctx, run.Cmd{Args: ssh, Env: s.Env, Timeout: answer, Keep: keep})
		if err == nil || refused(err) { // Another host would ask the same daemon.
			return r.Stdout, err
		}
		errs = append(errs, fmt.Errorf("%s: %w", host, err))
	}
	return "", errors.Join(errs...)
}

// quote makes one word of the shell on the other side of ssh.
func quote(s string) string { return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'" }

var (
	// The first State= is the node's. A later one would be in the words of whoever
	// wrote the reason, which come last.
	stateOf = regexp.MustCompile(` State=(\S+)`)
	// A comment can follow the reason, after who gave it and when.
	reasonOf = regexp.MustCompile(` Reason=(.*?\[[^\[\]]*@[^\[\]]*\]|.*)`)
)

// again is how long to wait before asking a second time, when what the two commands
// say does not go together. A job that started in between is on both by then.
const again = time.Second

// Nodes returns every node the scheduler has, with the jobs on it, by the name it
// has there.
func (s *Slurm) Nodes(ctx context.Context) (map[string]queue.Node, error) {
	var hides bool // Slurm does not show this user the jobs of others.
	asked := make(chan error, 1)
	go func() { // Side by side with the rest: a controller that is gone is waited for once.
		var err error
		hides, err = s.private(ctx)
		asked <- err
	}()
	for try := 1; ; try++ {
		nodes, jobs, err := s.both(ctx)
		if try == 1 {
			err = cmp.Or(err, <-asked)
		}
		if err != nil {
			return nil, err
		}
		odd := ""
		for name := range jobs {
			if _, ok := nodes[name]; !ok {
				odd = name
			}
		}
		hidden := false
		for name, n := range nodes {
			// In use, and no job is shown: the job began or ended just now, or this user
			// may not see the jobs of others. It must not look free.
			n.Jobs = fact.Some(jobs[name])
			if n.Busy() && (jobs[name] == 0 || hides) { // One of its own beside those of others is not all.
				n.Jobs = fact.Unknown[int](reason.New(reason.JobsHidden, ""))
				hidden = hidden || !hides // Asking again shows no more to a user that may not see them.
			}
			nodes[name] = n
		}
		switch {
		case odd == "" && !hidden:
			return nodes, nil
		case try == 1:
			select {
			case <-time.After(cmp.Or(s.Again, again)):
				continue
			case <-ctx.Done():
				return nil, ctx.Err()
			}
		case odd != "":
			// Without its state nothing could be said about the node, and nobody would
			// know that a job is there.
			return nil, fmt.Errorf("squeue shows a job on %s, which scontrol does not list", odd)
		}
		return nodes, nil
	}
}

var (
	privateOf = regexp.MustCompile(`(?m)^PrivateData\s*=\s*(.*)$`)
	ownerOf   = regexp.MustCompile(`(?m)^SlurmUser\s*=\s*\S*\((\d+)\)`)
)

// private reports whether Slurm hides the jobs of others from the user that asks.
func (s *Slurm) private(ctx context.Context) (bool, error) {
	out, err := s.call(ctx, "scontrol", "show", "config")
	if err != nil {
		return false, err
	}
	m := privateOf.FindStringSubmatch(out)
	if m == nil {
		return false, errors.New("scontrol show config: no PrivateData in it")
	}
	if !strings.Contains(m[1], "jobs") {
		return false, nil
	}
	uid, err := s.call(ctx, "id", "-u")
	if err != nil {
		return false, err
	}
	// root and Slurm's own user see all of them.
	uid = strings.TrimSpace(uid)
	owner := ownerOf.FindStringSubmatch(out)
	return uid != "0" && (owner == nil || owner[1] != uid), nil
}

// both asks for the nodes and for the jobs.
func (s *Slurm) both(ctx context.Context) (map[string]queue.Node, map[string]int, error) {
	// Side by side: with a controller that is gone, each takes until it gives up.
	type answered struct {
		jobs map[string]int
		err  error
	}
	second := make(chan answered, 1)
	go func() {
		jobs, err := s.jobs(ctx)
		second <- answered{jobs, err}
	}()
	// Without -a, nodes that are only in hidden partitions are left out. --local keeps
	// the other clusters of a federation away, where nodes can have the same names.
	out, err := s.call(ctx, "scontrol", "--local", "-a", "show", "nodes", "-o")
	jobs := <-second
	if err != nil { // The other one fails for the same reason then, as a rule.
		return nil, nil, err
	}
	if jobs.err != nil { // Without them, a node would look as if it had none.
		return nil, nil, jobs.err
	}
	// A Slurm without nodes says so in words. Nothing at all is no answer.
	if strings.TrimSpace(out) == "" {
		return nil, nil, errors.New("scontrol ended with 0 and said nothing")
	}
	nodes := map[string]queue.Node{}
	for line := range strings.Lines(out) {
		line = strings.TrimRight(line, "\n ")
		if line == "" || line == "No nodes in the system" {
			continue
		}
		first, _, _ := strings.Cut(line, " ")
		name, ok := strings.CutPrefix(first, "NodeName=")
		state := stateOf.FindStringSubmatch(line)
		if !ok || name == "" || state == nil {
			return nil, nil, fmt.Errorf("scontrol: cannot read %q", first)
		}
		n := queue.Node{State: state[1]}
		if r := reasonOf.FindStringSubmatch(line); r != nil {
			n.Reason = r[1]
		}
		nodes[name] = n
	}
	return nodes, jobs.jobs, nil
}

// jobs counts the jobs that have each node. One that is ending still has it.
func (s *Slurm) jobs(ctx context.Context) (map[string]int, error) {
	out, err := s.call(ctx, "squeue", "--local", "-a", "-h", "-o", "%A|%T|%N")
	if err != nil {
		return nil, err
	}
	jobs := map[string]int{}
	for line := range strings.Lines(out) {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		f := strings.Split(line, "|")
		if len(f) != 3 {
			return nil, fmt.Errorf("squeue: cannot read %q", line)
		}
		if f[1] == "PENDING" {
			continue // It waits, and has none yet.
		}
		names, err := expand(f[2])
		if err != nil {
			return nil, err
		}
		for _, n := range names {
			jobs[n]++
		}
	}
	return jobs, nil
}

// most is more nodes than any list has. One that is longer was not read right.
const most = 1 << 17

// expand writes out Slurm's lists: "cn[1-3,7],a[01-02]b[1-2]".
func expand(list string) ([]string, error) {
	var all []string
	depth, start := 0, 0
	for i := 0; i <= len(list); i++ {
		switch {
		case i == len(list) || list[i] == ',' && depth == 0:
			if part := list[start:i]; part != "" {
				names, err := numbers(part)
				if err != nil {
					return nil, fmt.Errorf("squeue: cannot read the nodes %q", list)
				}
				all = append(all, names...)
			}
			start = i + 1
		case list[i] == '[':
			depth++
		case list[i] == ']':
			depth--
		}
		if len(all) > most {
			return nil, fmt.Errorf("squeue: too many nodes in %q", list)
		}
	}
	return all, nil
}

var errList = errors.New("not a list of nodes")

// numbers writes out one item of a list, with any number of brackets.
func numbers(item string) ([]string, error) {
	before, rest, ok := strings.Cut(item, "[")
	if !ok {
		if strings.Contains(item, "]") {
			return nil, errList
		}
		return []string{item}, nil
	}
	inside, after, ok := strings.Cut(rest, "]")
	if !ok || strings.Contains(before, "]") {
		return nil, errList
	}
	tails, err := numbers(after)
	if err != nil {
		return nil, err
	}
	var all []string
	for _, r := range strings.Split(inside, ",") {
		from, to, ranged := strings.Cut(r, "-")
		if !ranged {
			to = from
		}
		a, err1 := strconv.Atoi(from)
		b, err2 := strconv.Atoi(to)
		if err1 != nil || err2 != nil || a < 0 || a > b || b-a >= most || (b-a+1)*len(tails) > most {
			return nil, errList
		}
		for i := a; i <= b; i++ {
			for _, t := range tails {
				all = append(all, fmt.Sprintf("%s%0*d%s", before, len(from), i, t))
			}
		}
	}
	return all, nil
}
