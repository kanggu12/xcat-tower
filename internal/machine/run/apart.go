//go:build linux

package run

import "syscall"

// Apart is how a program is started that has mounts or processes of its own.
func Apart(mounts, own bool) *syscall.SysProcAttr {
	a := &syscall.SysProcAttr{}
	if mounts {
		a.Unshareflags = syscall.CLONE_NEWNS // Go keeps what is mounted there from getting out.
	}
	if own {
		a.Cloneflags = syscall.CLONE_NEWPID | syscall.CLONE_NEWUTS | syscall.CLONE_NEWIPC
		a.Pdeathsig = syscall.SIGKILL
	}
	return a
}
