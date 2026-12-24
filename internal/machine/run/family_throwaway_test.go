//go:build linux && throwaway

package run

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

// full is a disk without room.
type full struct{ got int }

func (f *full) Write(p []byte) (int, error) {
	f.got += len(p)
	return 0, errors.New("no space left on device")
}

func TestWhatAProgramWritesIsPassedOn(t *testing.T) {
	var b strings.Builder
	r, err := Local{}.Run(t.Context(), Cmd{Args: []string{"sh", "-c", "echo one; echo two >&2; sleep 0.1; echo three"}, Timeout: time.Minute, Also: &b})
	if err != nil || r.Stdout != "one\nthree\n" || r.Stderr != "two\n" {
		t.Errorf("got %+v, %v", r, err)
	}
	if got := b.String(); len(got) != len("one\ntwo\nthree\n") || !strings.HasSuffix(got, "three\n") {
		t.Errorf("passed on %q", got)
	}
	// Where the copy cannot be written, the program must not end by a broken pipe.
	f := &full{}
	if r, err := (Local{}).Run(t.Context(), Cmd{Args: []string{"sh", "-c", "echo one; echo two"}, Timeout: time.Minute, Also: f}); err != nil || r.Stdout != "one\ntwo\n" || f.got == 0 {
		t.Errorf("without room for the copy: %+v, %v", r, err)
	}
}

// A task goes on when the terminal that it was started in is closed.
func TestADetachedProgramHasNoTerminal(t *testing.T) {
	out, err := os.Create(filepath.Join(t.TempDir(), "out"))
	if err != nil {
		t.Fatal(err)
	}
	pid, ended, err := Detach([]string{"/bin/sh", "-c", `echo "$MARK $(pwd)"; cut -d" " -f6 /proc/$$/stat; echo no >&2; exit 3`}, []string{"MARK=here", "PATH=/usr/bin:/bin"}, out, nil)
	if err != nil {
		t.Fatal(err)
	}
	select {
	case <-ended:
	case <-time.After(10 * time.Second):
		t.Fatal("it did not end")
	}
	got, _ := os.ReadFile(out.Name())
	if want := "here /\n" + strconv.Itoa(pid) + "\nno\n"; string(got) != want { // The leader of its own session.
		t.Errorf("got %q, want %q", got, want)
	}
	if _, _, err := Detach([]string{"/none"}, nil, out, nil); err == nil {
		t.Error("a program that is not there was started")
	}
}

// left starts a program that leaves three processes behind: one in its group, one in a
// session of its own, and one below that. It returns their numbers.
func left(t *testing.T, c Cmd, last string) []int {
	t.Helper()
	pids := filepath.Join(t.TempDir(), "pids")
	c.Args = []string{"sh", "-c", `sleep 300 & echo $! >>` + pids + `
setsid sh -c 'sleep 301 & echo $! >>` + pids + `; echo $$ >>` + pids + `; trap "" TERM; wait' >/dev/null 2>&1 &
sleep 0.5; ` + last}
	_, err := Local{}.Run(t.Context(), c)
	if (err != nil) != (last != "") {
		t.Fatal(err)
	}
	text, _ := os.ReadFile(pids)
	var all []int
	for _, p := range strings.Fields(string(text)) {
		pid, _ := strconv.Atoi(p)
		all = append(all, pid)
	}
	if len(all) != 3 {
		t.Fatalf("started %v", all)
	}
	return all
}

// What a stopped installation leaves running would go on writing into the image.
func TestNothingOutlivesAProgramThatRunsAlone(t *testing.T) {
	for last, limit := range map[string]time.Duration{"": time.Minute, "sleep 300": 2 * time.Second} {
		for _, pid := range left(t, Cmd{Alone: true, Timeout: limit}, last) {
			if err := syscall.Kill(pid, 0); !errors.Is(err, syscall.ESRCH) {
				t.Errorf("%q: %d: %v", last, pid, err)
			}
		}
	}
	if err := syscall.Kill(os.Getppid(), 0); err != nil { // go test, and whatever else is above.
		t.Errorf("the process above: %v", err)
	}
}

// A command that opens a tunnel leaves it open on purpose, also when a program runs
// alone after it.
func TestWhatWasLeftOnPurposeStays(t *testing.T) {
	all := left(t, Cmd{Timeout: time.Minute}, "")
	defer func() {
		for _, pid := range all {
			_ = syscall.Kill(pid, syscall.SIGKILL)
		}
	}()
	left(t, Cmd{Alone: true, Timeout: time.Minute}, "")
	for _, pid := range all {
		if err := syscall.Kill(pid, 0); err != nil {
			t.Errorf("%d: %v", pid, err)
		}
	}
}

func TestWhoUsesAFolder(t *testing.T) {
	dir := t.TempDir()
	image, other := filepath.Join(dir, "i.1"), filepath.Join(dir, "i.12")
	for _, d := range []string{image, other} {
		if err := os.Mkdir(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	start := func(where string, args ...string) string {
		p := exec.CommandContext(ctx, args[0], args[1:]...)
		p.Dir = where
		if err := p.Start(); err != nil {
			t.Fatal(err)
		}
		return filepath.Base(args[0]) + " (" + strconv.Itoa(p.Process.Pid) + ")"
	}
	want := []string{
		start(image, "sleep", "300"),
		start("/", "tail", "-f", "/dev/null", "--pid="+strconv.Itoa(os.Getpid()), image+"/rootimg"),
	}
	start(other, "sleep", "300") // The name of this folder begins with that of the image.
	start("/", "tail", "-f", "/dev/null", other)
	time.Sleep(200 * time.Millisecond) // Until they are the programs, not copies of this one.
	got := Using(image)
	slices.Sort(got)
	slices.Sort(want)
	if !slices.Equal(got, want) {
		t.Errorf("got %v, want %v", got, want)
	}
}
