//go:build linux

// Package throwaway keeps tests that delete files off the machine of whoever runs them.
//
// A wrong deletion is only a failed test where nothing else is within its reach. So such
// tests are in files with the build tag "throwaway", which an ordinary go test leaves out,
// and their package starts them with Main, which runs none outside a container or a CI
// machine. scripts/throwaway.sh does both.
package throwaway

import (
	"bufio"
	"fmt"
	"io"
	"os"
	"strings"
	"testing"
)

// Main runs the tests of a package that deletes files, and ends the program. Where
// something could be lost it says so and runs none.
func Main(m *testing.M) {
	if err := here(); err != nil {
		fmt.Fprintf(os.Stderr, "These tests delete files, and a fault in what they test could delete any file here:\n%v.\nscripts/throwaway.sh runs them on a copy, in a container that is gone after.\n", err)
		os.Exit(1)
	}
	os.Exit(m.Run())
}

// here returns why nothing may be deleted on this system, or nil.
func here() error {
	if os.Getenv("XCAT_TOWER_THROWAWAY") == "" {
		return fmt.Errorf("XCAT_TOWER_THROWAWAY is not set")
	}
	// A CI machine of GitHub's own is made for one run. One that somebody lends it is not.
	if os.Getenv("GITHUB_ACTIONS") == "true" {
		if os.Getenv("RUNNER_ENVIRONMENT") != "github-hosted" {
			return fmt.Errorf("this CI machine is not one of GitHub's own")
		}
		return nil
	}
	_, docker := os.Lstat("/.dockerenv")
	if _, podman := os.Lstat("/run/.containerenv"); docker != nil && podman != nil {
		return fmt.Errorf("this is no container")
	}
	f, err := os.Open("/proc/self/mountinfo")
	if err != nil {
		return err
	}
	defer f.Close()
	return lent(f)
}

// lent returns an error when a folder of the machine is in the container and can be written
// to. in is the text of /proc/self/mountinfo.
func lent(in io.Reader) error {
	lines := bufio.NewScanner(in)
	for lines.Scan() {
		before, after, ok := strings.Cut(lines.Text(), " - ")
		f, kind := strings.Fields(before), strings.Fields(after)
		if !ok || len(f) < 6 || len(kind) < 3 {
			return fmt.Errorf("a mount that cannot be read: %q", lines.Text())
		}
		at := f[4]
		switch kind[0] {
		// What every container has, and nothing on a disk.
		case "proc", "sysfs", "devpts", "mqueue", "cgroup", "cgroup2":
			continue
		// Its own devices and shared memory, and what is put over something in /proc. Any
		// other can be the machine's, such as its /tmp, or the socket that Docker is given
		// orders by.
		case "tmpfs", "devtmpfs":
			if f[3] == "/" && (at == "/dev" || at == "/dev/shm") || strings.HasPrefix(at, "/proc/") || strings.HasPrefix(at, "/sys/") {
				continue
			}
		}
		switch {
		case at == "/" && (kind[0] == "overlay" || kind[0] == "fuse.fuse-overlayfs"):
		// The names and addresses that Docker gives a container, and the caches of Go,
		// which can be fetched again.
		case at == "/etc/hosts", at == "/etc/hostname", at == "/etc/resolv.conf", at == "/go/pkg/mod", at == "/root/.cache":
		case strings.HasPrefix(f[5]+",", "ro,"):
		default:
			return fmt.Errorf("%s is a folder of the machine itself, and can be written to", at)
		}
	}
	return lines.Err()
}
