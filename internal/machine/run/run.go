//go:build unix

// Package run starts other programs: xCAT's commands, ssh, the scheduler's.
//
// Every one has a time limit. What a program answered and what it complained
// about are kept apart, since xCAT writes warnings beside its answers. A program
// that could not be run, was cut off or failed always gives an error, so that an
// empty answer is never taken for "there is nothing".
package run

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"runtime"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/kanggu12/xcat-tower/internal/core/visible"
)

// grace is how long a program has to clean up after it was asked to stop, and
// how long to wait for output that a program it left behind still holds open.
const grace = 3 * time.Second

// Cmd is a program to run. Args[0] is its name or path; no shell is involved.
type Cmd struct {
	Args    []string
	Stdin   string
	Env     []string      // The whole environment, or nil for this program's own.
	Timeout time.Duration // Has to be set.
	Also    io.Writer     // Is given everything the program writes, as it comes. May be nil.
	// Mounts gives it mounts of its own: what it mounts is seen by nobody else, and gone
	// when it ends, however it ends. It takes root.
	Mounts bool
	// Own gives it processes of its own, and a name of the machine. It is the first of
	// them, and all others are gone when it ends or this program does. It takes root.
	Own bool
	// Alone has nothing that the program starts outlive it. Nothing else may run at the
	// same time: it would be ended too.
	Alone bool
	// Keep is a file that stays open in the program and in what it starts. A lock on it
	// lasts until all of them have ended, also when this program has before. May be nil.
	Keep *os.File
}

// Result is what a program that ended by itself with 0 has written.
type Result struct {
	Stdout string
	Stderr string // Warnings, for a program that ended with 0.
	Took   time.Duration
}

// Runner runs a program. Tests and the demo put their own in its place.
type Runner interface {
	Run(ctx context.Context, c Cmd) (Result, error)
}

// Failed is a program that did not end with 0. The Result that comes with it
// has what the program wrote before.
type Failed struct {
	Name     string
	Exit     int            // -1 when it did not end by itself.
	Signal   syscall.Signal // What ended it, when somebody else did.
	TimedOut bool           // It was stopped at its time limit.
	Limit    time.Duration
	Stderr   string
	Cause    error // Set when it could not be started or was stopped.
}

func (f *Failed) Unwrap() error { return f.Cause }

// Error is one line: the last thing the program said is the most useful one, and
// xCAT marks its own errors.
func (f *Failed) Error() string {
	switch {
	case f.TimedOut:
		return fmt.Sprintf("%s did not finish in %s", f.Name, f.Limit)
	case errors.Is(f.Cause, context.Canceled):
		return f.Name + " was stopped"
	case f.Signal != 0:
		return fmt.Sprintf("%s was ended by a signal: %s", f.Name, f.Signal)
	case f.Exit < 0:
		return fmt.Sprintf("%s did not run: %v", f.Name, f.Cause)
	}
	if say := complaint(f.Stderr); say != "" {
		return fmt.Sprintf("%s ended with %d: %s", f.Name, f.Exit, say)
	}
	return fmt.Sprintf("%s ended with %d and said nothing", f.Name, f.Exit)
}

// complaint picks the line of an error output to show: the first that is marked
// as an error, or else the last one.
func complaint(stderr string) string {
	last := ""
	for line := range strings.Lines(stderr) {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		if strings.Contains(line, "Error:") {
			return line
		}
		last = line
	}
	return last
}

// Local runs programs on this machine.
type Local struct{}

// Run runs c to its end. At its time limit, or when ctx ends, the program and
// everything it started in its process group are asked to stop, and killed when
// they do not.
func (Local) Run(ctx context.Context, c Cmd) (Result, error) {
	if len(c.Args) == 0 {
		return Result{}, errors.New("run: no program given")
	}
	name := c.Args[0][strings.LastIndexByte(c.Args[0], '/')+1:]
	// Without a limit one hanging xcatd would hold everything else.
	if c.Timeout <= 0 {
		return Result{}, fmt.Errorf("run: %s has no time limit", name)
	}
	limited, cancel := context.WithTimeout(ctx, c.Timeout)
	defer cancel()

	var out, errOut bytes.Buffer
	p := exec.CommandContext(limited, c.Args[0], c.Args[1:]...)
	p.Env = c.Env
	p.Stdin = strings.NewReader(c.Stdin)
	p.Stdout, p.Stderr = &out, &errOut
	if c.Keep != nil {
		p.ExtraFiles = []*os.File{c.Keep}
	}
	if c.Also != nil {
		// Both outputs come from goroutines of their own.
		also := &shared{w: c.Also}
		p.Stdout, p.Stderr = io.MultiWriter(&out, also), io.MultiWriter(&errOut, also)
	}
	// A group of its own: a stopped xdsh must not leave its ssh processes, and
	// Ctrl-C in this terminal must not reach a nodeset that is half done.
	p.SysProcAttr = Apart(c.Mounts, c.Own)
	p.SysProcAttr.Setpgid = true
	if c.Own { // Linux ends it with the thread that started it, so that one has to stay.
		runtime.LockOSThread()
		defer runtime.UnlockOSThread()
	}
	p.Cancel = func() error { return signalGroup(p.Process.Pid, syscall.SIGTERM) }
	p.WaitDelay = grace

	if c.Alone {
		if err := adopt(true); err != nil {
			return Result{}, err
		}
		defer func() { _ = adopt(false) }()
		defer rest(grace)
	}
	began := time.Now()
	err := p.Run()
	// Everything that other programs say comes through here, and some of it was
	// written on the nodes.
	r := Result{Stdout: visible.Text(out.String()), Stderr: visible.Text(errOut.String()), Took: time.Since(began)}
	stopped := limited.Err()
	// The program itself is gone by now. What it started and did not end when
	// asked to is still in the group.
	if stopped != nil && p.Process != nil {
		_ = signalGroup(p.Process.Pid, syscall.SIGKILL)
	}
	// It ended with 0 and left something running that holds its output open, as
	// `ssh -f` does. That is no failure.
	if errors.Is(err, exec.ErrWaitDelay) && stopped == nil {
		err = nil
	}
	if err == nil {
		return r, nil
	}
	f := &Failed{Name: name, Exit: -1, Limit: c.Timeout, Stderr: r.Stderr, Cause: err}
	var ended *exec.ExitError
	switch {
	case ctx.Err() != nil:
		f.Cause = ctx.Err() // The caller stopped it; its own limit was not reached.
	case stopped != nil:
		f.TimedOut, f.Cause = true, stopped
	case errors.As(err, &ended) && ended.Exited():
		f.Exit, f.Cause = ended.ExitCode(), nil
	case errors.As(err, &ended):
		if ws, ok := ended.Sys().(syscall.WaitStatus); ok && ws.Signaled() {
			f.Signal = ws.Signal()
		}
	}
	return r, f
}

// shared lets two goroutines write to one place. What goes wrong there is not the
// program's fault, and must not stop it: a full disk would end genimage half way.
type shared struct {
	mu sync.Mutex
	w  io.Writer
}

func (s *shared) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	_, _ = s.w.Write(p)
	return len(p), nil
}

// signalGroup sends sig to the process group that was made for a program. The
// group's number is the program's own; 0 and 1 would mean this program's group
// and every process there is.
func signalGroup(pid int, sig syscall.Signal) error {
	if pid <= 1 {
		return fmt.Errorf("run: no process group %d", pid)
	}
	return syscall.Kill(-pid, sig)
}
