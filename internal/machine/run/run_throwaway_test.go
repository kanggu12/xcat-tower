//go:build linux && throwaway

package run

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

// sh runs a line of shell with a limit.
func sh(ctx context.Context, line string, limit time.Duration) (Result, error) {
	return Local{}.Run(ctx, Cmd{Args: []string{"/bin/sh", "-c", line}, Timeout: limit})
}

func TestAnswersAndComplaintsAreKeptApart(t *testing.T) {
	t.Parallel()
	r, err := sh(t.Context(), "echo node01; echo 'Warning: old name' >&2", 5*time.Second)
	if err != nil || r.Stdout != "node01\n" || r.Stderr != "Warning: old name\n" {
		t.Errorf("got %q and %q, %v", r.Stdout, r.Stderr, err)
	}
}

func TestInputReachesTheProgram(t *testing.T) {
	t.Parallel()
	r, err := Local{}.Run(t.Context(), Cmd{Args: []string{"cat"}, Stdin: "a\nb\n", Timeout: 5 * time.Second})
	if err != nil || r.Stdout != "a\nb\n" {
		t.Errorf("got %q, %v", r.Stdout, err)
	}
}

func TestEveryFailureIsAnError(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		name string
		args []string
		exit int
		say  string
	}{
		{"ends with 3", []string{"/bin/sh", "-c", "echo half; exit 3"}, 3, "sh ended with 3 and said nothing"},
		{"xCAT marks the line that matters", []string{"/bin/sh", "-c", "printf 'Error: no such node\\nTry lsdef -h\\n' >&2; exit 1"}, 1, "sh ended with 1: Error: no such node"},
		{"the last line without a mark", []string{"/bin/sh", "-c", "printf 'reading\\nconnection refused\\n\\n' >&2; exit 1"}, 1, "sh ended with 1: connection refused"},
		{"no such program", []string{"/no/such/lsdef"}, -1, "lsdef did not run: "},
		// Killed from outside: it gave no answer, whatever it had written.
		{"killed", []string{"/bin/sh", "-c", "echo half; kill -9 $$"}, -1, "sh was ended by a signal: killed"},
	} {
		_, err := Local{}.Run(t.Context(), Cmd{Args: c.args, Timeout: 5 * time.Second})
		var f *Failed
		if !errors.As(err, &f) {
			t.Errorf("%s: got %v, want a *Failed", c.name, err)
			continue
		}
		if f.Exit != c.exit || f.TimedOut || !strings.HasPrefix(f.Error(), c.say) {
			t.Errorf("%s: exit %d, timed out %v, %q", c.name, f.Exit, f.TimedOut, f.Error())
		}
	}
}

func TestNoLimitIsRefused(t *testing.T) {
	t.Parallel()
	if _, err := (Local{}).Run(t.Context(), Cmd{Args: []string{"true"}}); err == nil {
		t.Error("a program without a time limit was run")
	}
}

// alive reports whether the process whose number is in the file still runs.
func alive(t *testing.T, file string) bool {
	t.Helper()
	b, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	stat, err := os.ReadFile("/proc/" + strings.TrimSpace(string(b)) + "/stat")
	if err != nil {
		return false
	}
	// A container without an init keeps ended orphans as zombies.
	return !strings.Contains(string(stat), ") Z ")
}

func TestTheLimitStopsTheWholeGroup(t *testing.T) {
	t.Parallel()
	for name, trap := range map[string]string{
		"it stops when asked":       "",
		"it ignores being asked to": "trap '' TERM; ",
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			pid := filepath.Join(t.TempDir(), "pid")
			began := time.Now()
			_, err := sh(t.Context(), trap+"sleep 60 & echo $! >"+pid+"; wait; sleep 60", 300*time.Millisecond)
			var f *Failed
			if !errors.As(err, &f) || !f.TimedOut || f.Error() != "sh did not finish in 300ms" {
				t.Errorf("got %v", err)
			}
			if took := time.Since(began); took > grace+2*time.Second {
				t.Errorf("took %s", took)
			}
			time.Sleep(50 * time.Millisecond) // The kernel ends a killed process on its own time.
			if alive(t, pid) {
				t.Error("what the program started still runs")
			}
		})
	}
}

func TestTheCallerStoppingIsNotATimeout(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithCancel(t.Context())
	time.AfterFunc(100*time.Millisecond, cancel)
	_, err := sh(ctx, "sleep 60", time.Minute)
	var f *Failed
	if !errors.As(err, &f) || f.TimedOut || !errors.Is(err, context.Canceled) || f.Error() != "sh was stopped" {
		t.Errorf("got %v", err)
	}
}

// `ssh -f` ends with 0 and leaves a tunnel that holds the output open.
func TestSomethingLeftRunningIsNoFailure(t *testing.T) {
	t.Parallel()
	pid := filepath.Join(t.TempDir(), "pid")
	r, err := sh(t.Context(), "sleep 60 & echo $! >"+pid+"; echo up", 30*time.Second)
	if err != nil || r.Stdout != "up\n" {
		t.Errorf("got %q, %v", r.Stdout, err)
	}
	if !alive(t, pid) {
		t.Error("what it left running was ended")
	}
}

// Group 0 is this program's own, and -1 is every process on the machine.
func TestOnlyAProgramsOwnGroupIsSignalled(t *testing.T) {
	t.Parallel()
	for _, pid := range []int{-1, 0, 1} {
		if signalGroup(pid, syscall.Signal(0)) == nil {
			t.Errorf("%d was accepted as a process group", pid)
		}
	}
}

// A lock that a program was given lasts for as long as the program, or what it has started.
func TestALockGoesOnInAProgram(t *testing.T) {
	name := filepath.Join(t.TempDir(), "lock")
	f, err := os.Create(name)
	if err != nil {
		t.Fatal(err)
	}
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX); err != nil {
		t.Fatal(err)
	}
	// The program ends at once, and leaves another one behind.
	if _, err := (Local{}).Run(t.Context(), Cmd{Args: []string{"/bin/sh", "-c", "sleep 1 >/dev/null 2>&1 &"}, Timeout: 5 * time.Second, Keep: f}); err != nil {
		t.Fatal(err)
	}
	// One that was not given it does not have it.
	if _, err := sh(t.Context(), "sleep 3 >/dev/null 2>&1 &", 5*time.Second); err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	if got := Holding(name); len(got) != 1 || !strings.HasPrefix(got[0], "sleep (") {
		t.Errorf("held by %v", got)
	}
	g, err := os.Open(name)
	if err != nil {
		t.Fatal(err)
	}
	defer g.Close()
	if err := syscall.Flock(int(g.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); !errors.Is(err, syscall.EWOULDBLOCK) {
		t.Errorf("it could be had: %v", err)
	}
	began := time.Now()
	if err := syscall.Flock(int(g.Fd()), syscall.LOCK_EX); err != nil || time.Since(began) > 2500*time.Millisecond {
		t.Errorf("%v after %s", err, time.Since(began))
	}
}
