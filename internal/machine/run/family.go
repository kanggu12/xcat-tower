//go:build linux

package run

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"golang.org/x/sys/unix"
)

// adopt makes this process the parent of what the programs that it runs leave behind,
// in place of the first process of the machine, or ends that. rest can end them then.
func adopt(yes bool) error {
	on := uintptr(0)
	if yes {
		on = 1
	}
	return unix.Prctl(unix.PR_SET_CHILD_SUBREAPER, on, 0, 0, 0)
}

// rest ends every process that programs of this one have left running since it adopts
// them, and returns the names of those that were still there after the time.
func rest(limit time.Duration) []string {
	self := os.Getpid()
	for end := time.Now().Add(limit); ; time.Sleep(20 * time.Millisecond) {
		// Only its own children, whose numbers belong to them until they are waited for.
		// Theirs become its own when they are gone.
		var left []string
		for _, p := range processes() {
			if p.parent != self {
				continue
			}
			_ = syscall.Kill(p.pid, syscall.SIGKILL)
			var how syscall.WaitStatus
			if gone, err := syscall.Wait4(p.pid, &how, syscall.WNOHANG, nil); gone != p.pid && !errors.Is(err, syscall.ECHILD) {
				left = append(left, p.name)
			}
		}
		if len(left) == 0 || time.Now().After(end) {
			return left
		}
	}
}

// Using returns the names of the processes that work in a folder: they are in it, have
// it for their root, or were given its name.
func Using(dir string) []string {
	dir = filepath.Clean(dir)
	in := func(path string) bool { return path == dir || strings.HasPrefix(path, dir+"/") }
	var names []string
	for _, p := range processes() {
		if p.pid == os.Getpid() {
			continue
		}
		at := filepath.Join("/proc", strconv.Itoa(p.pid))
		cwd, _ := os.Readlink(filepath.Join(at, "cwd")) // One that ended since then uses nothing.
		root, _ := os.Readlink(filepath.Join(at, "root"))
		args, _ := os.ReadFile(filepath.Join(at, "cmdline"))
		named := false
		for _, a := range bytes.Split(args, []byte{0}) {
			// Also as a part of an argument: --installroot=/install/..., of="/install/...".
			if i := strings.Index(string(a), dir); i >= 0 {
				rest := string(a[i+len(dir):])
				named = named || rest == "" || !strings.ContainsAny(rest[:1], "-._0123456789abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ")
			}
		}
		if in(cwd) || in(root) || named {
			names = append(names, p.name)
		}
	}
	return names
}

// Holding returns the names of the processes that have a file open.
func Holding(file string) []string {
	want, err := os.Stat(file)
	if err != nil {
		return nil
	}
	var names []string
	for _, p := range processes() {
		if p.pid == os.Getpid() {
			continue
		}
		open, _ := filepath.Glob(filepath.Join("/proc", strconv.Itoa(p.pid), "fd", "*"))
		for _, f := range open {
			// The link leads to the file itself, whatever its name is by now.
			if st, err := os.Stat(f); err == nil && os.SameFile(st, want) {
				names = append(names, p.name)
				break
			}
		}
	}
	return names
}

type process struct {
	pid, parent int
	name        string // What it is, with its number: "dnf (4711)".
}

// processes lists what runs on this machine.
func processes() []process {
	found, _ := filepath.Glob("/proc/[0-9]*/stat")
	all := make([]process, 0, len(found))
	for _, f := range found {
		text, err := os.ReadFile(f)
		if err != nil {
			continue // It has ended.
		}
		// "4711 (its name) S 1 ...", and a name can have brackets and spaces in it.
		open, shut := bytes.IndexByte(text, '('), bytes.LastIndexByte(text, ')')
		if open < 1 || shut < open {
			continue
		}
		pid, err := strconv.Atoi(strings.TrimSpace(string(text[:open])))
		rest := strings.Fields(string(text[shut+1:]))
		if err != nil || len(rest) < 2 {
			continue
		}
		parent, err := strconv.Atoi(rest[1])
		if err != nil {
			continue
		}
		all = append(all, process{pid, parent, string(text[open+1:shut]) + " (" + strconv.Itoa(pid) + ")"})
	}
	return all
}
