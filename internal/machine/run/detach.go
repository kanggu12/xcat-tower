//go:build unix

package run

import (
	"os"
	"os/exec"
	"syscall"
)

// Given is the number of the file that a detached program is given. It comes after the
// three that every program has.
const Given = 3

// Detach starts a program that goes on when this one ends and when its terminal is
// closed. What it writes goes to out. give is open in it as file Given, and may be nil.
// The channel is closed when it has ended, for a caller that is still there.
func Detach(args, env []string, out, give *os.File) (pid int, ended <-chan struct{}, err error) {
	p := exec.Command(args[0], args[1:]...)
	p.Env = env
	p.Dir = "/" // No folder of the caller's is kept in use.
	p.Stdout, p.Stderr = out, out
	if give != nil {
		p.ExtraFiles = []*os.File{give}
	}
	// A session of its own has no terminal, so nobody's Ctrl-C and no hangup gets there.
	p.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if err := p.Start(); err != nil {
		return 0, nil, err
	}
	done := make(chan struct{})
	go func() {
		_ = p.Wait() // How it went is in its records.
		close(done)
	}()
	return p.Process.Pid, done, nil
}
