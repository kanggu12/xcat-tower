package logs

import (
	"bytes"
	"compress/gzip"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

var day = time.Date(2026, 12, 24, 0, 0, 0, 0, time.UTC)

// when reads the lines of these tests, "2026-12-24T01:02:03Z what".
func when(line string) time.Time {
	at, _, _ := strings.Cut(line, " ")
	t, _ := time.Parse(time.RFC3339, at)
	return t
}

func put(t *testing.T, root, name, text string, at time.Time) {
	t.Helper()
	p := filepath.Join(root, name)
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(text), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(p, at, at); err != nil {
		t.Fatal(err)
	}
}

// every has a line for each second from one hour to another.
func every(from, to int) string {
	var b strings.Builder
	for at := day.Add(time.Duration(from) * time.Hour); at.Before(day.Add(time.Duration(to) * time.Hour)); at = at.Add(time.Second) {
		fmt.Fprintf(&b, "%s something that a server has to say\n", at.Format(time.RFC3339))
	}
	return b.String()
}

func read(t *testing.T, root string, since time.Time) (names, lines []string) {
	t.Helper()
	names, err := Read(t.Context(), root, since, when, func(l string) { lines = append(lines, l) })
	if err != nil {
		t.Fatal(err)
	}
	return names, lines
}

// All from a time on is read, and not much of what was before it.
func TestReadFrom(t *testing.T) {
	root := t.TempDir()
	put(t, root, "var/log/messages", every(0, 24), day.Add(24*time.Hour))
	for _, since := range []time.Duration{0, time.Second, 7*time.Hour + 13*time.Second, 23*time.Hour + 59*time.Minute, 24 * time.Hour, 30 * time.Hour} {
		names, lines := read(t, root, day.Add(since))
		if !slices.Equal(names, []string{"/var/log/messages"}) {
			t.Errorf("read %q", names)
		}
		later := 0
		for _, l := range lines {
			if at := when(l); !at.IsZero() && !at.Before(day.Add(since)) {
				later++
			}
		}
		want := max(0, int((24*time.Hour-since)/time.Second))
		if later != want {
			t.Errorf("from %s: %d lines of %d", since, later, want)
		}
		// What is before it is as much as is read to tell the time at a place, and the size of the last step.
		if more := len(lines) - later; more > some+2*longest/50 {
			t.Errorf("from %s: %d lines from before it", since, more)
		}
	}
}

// The clock of a node that starts can be hours behind, and what it says comes in hundreds of
// lines. Nothing from before them is passed over.
func TestReadPastAnEarlyClock(t *testing.T) {
	root := t.TempDir()
	early := strings.ReplaceAll(every(3, 4), "2026-12-24T03:", "2026-12-24T01:")[:60*1500]
	put(t, root, "var/log/messages", every(0, 12)+early+"\n"+every(12, 24), day.Add(24*time.Hour))
	_, lines := read(t, root, day.Add(6*time.Hour))
	if !slices.ContainsFunc(lines, func(l string) bool { return strings.HasPrefix(l, "2026-12-24T06:00:00Z") }) {
		t.Errorf("read from %q", lines[0])
	}
}

// All that was put away since then is read, the oldest first.
func TestReadAllThatWasPutAway(t *testing.T) {
	root := t.TempDir()
	put(t, root, "var/log/messages", every(6, 7), day.Add(7*time.Hour))
	for i, n := range []string{"messages.3", "messages.2", "messages.1"} {
		put(t, root, "var/log/"+n, every(2*i, 2*i+2), day.Add(time.Duration(2*i+2)*time.Hour))
	}
	_, lines := read(t, root, day.Add(3*time.Hour))
	var last time.Time
	got := 0
	for _, l := range lines {
		at := when(l)
		if at.IsZero() {
			continue
		}
		if at.Before(last) {
			t.Fatalf("%s after %s", at, last)
		}
		if last = at; !at.Before(day.Add(3 * time.Hour)) {
			got++
		}
	}
	if got != 4*3600 {
		t.Errorf("%d lines", got)
	}
}

// What was before the log was put away is in the last file that has been.
func TestReadWhatWasPutAway(t *testing.T) {
	var packed bytes.Buffer
	z := gzip.NewWriter(&packed)
	if _, err := z.Write([]byte(every(0, 2))); err != nil {
		t.Fatal(err)
	}
	if err := z.Close(); err != nil {
		t.Fatal(err)
	}
	for name, text := range map[string]string{"messages-20261224": every(0, 2), "messages.1": every(0, 2), "messages-20261224.gz": packed.String()} {
		root := t.TempDir()
		put(t, root, "var/log/messages", every(2, 3), day.Add(3*time.Hour))
		put(t, root, "var/log/"+name, text, day.Add(2*time.Hour))
		put(t, root, "var/log/messages-20261217", "2026-12-24T01:30:00Z an older file\n", day.Add(-7*24*time.Hour))
		_, lines := read(t, root, day.Add(time.Hour+30*time.Minute))
		if !slices.ContainsFunc(lines, func(l string) bool { return strings.HasPrefix(l, "2026-12-24T01:30:00Z some") }) || !strings.HasPrefix(lines[len(lines)-1], "2026-12-24T02:59:59Z") {
			t.Errorf("%s: %d lines, from %q to %q", name, len(lines), lines[0], lines[len(lines)-1])
		}
		if slices.Contains(lines, "2026-12-24T01:30:00Z an older file") {
			t.Errorf("%s: an older one was read", name)
		}
		// It is let be when all that is asked for came after it.
		if _, lines = read(t, root, day.Add(2*time.Hour+time.Minute)); when(lines[0]).Before(day.Add(2 * time.Hour)) {
			t.Errorf("%s: read from %q", name, lines[0])
		}
	}
}

// One log that cannot be read does not keep the others from being read.
func TestReadWhatThereIs(t *testing.T) {
	root := t.TempDir()
	put(t, root, "var/log/messages", every(0, 1)+"2026-12-24T01:00:00Z half a li", day.Add(time.Hour))
	put(t, root, "var/log/httpd/access_log", strings.Repeat("x", 3*longest)+"\n2026-12-24T00:59:59Z the next one\n", day.Add(time.Hour))
	if err := os.MkdirAll(filepath.Join(root, "var/log/syslog"), 0o755); err != nil { // Reading it is an error.
		t.Fatal(err)
	}
	var lines []string
	names, err := Read(t.Context(), root, day.Add(59*time.Minute), when, func(l string) { lines = append(lines, l) })
	var bad *fs.PathError
	if !errors.As(err, &bad) || !strings.HasSuffix(bad.Path, "syslog") {
		t.Errorf("got %v", err)
	}
	if want := []string{"/var/log/messages", "/var/log/httpd/access_log"}; !slices.Equal(names, want) {
		t.Errorf("read %q", names)
	}
	if last := lines[len(lines)-1]; last != "2026-12-24T00:59:59Z the next one" {
		t.Errorf("the last line is %.80q", last)
	}
	if slices.ContainsFunc(lines, func(l string) bool { return strings.HasSuffix(l, "half a li") }) {
		t.Error("a line that is still being written was read")
	}
	ctx, stop := context.WithCancel(t.Context())
	stop()
	if _, err := Read(ctx, root, day, when, func(string) {}); !errors.Is(err, context.Canceled) {
		t.Errorf("got %v after it was stopped", err)
	}
}

func TestLast(t *testing.T) {
	root := t.TempDir()
	put(t, root, "var/log/consoles/cn1", "\x1b[0;32m[  OK  ]\x1b[0m Reached\r\n10%\r50%\r100%\r\n\r\n\x1b]0;title\x07login: ", day)
	put(t, root, "var/log/goconserver/nodes/cn2.log", "\x1b[2J\x1b[01;01HBooting from Hard Disk...\x1b[03;01HNo bootable device.", day)
	put(t, root, "var/log/consoles/cn3", strings.Repeat("a line of 20 letters\n", 20000)+"the end\n", day)
	put(t, root, "elsewhere/cn4", "x\n", day)
	put(t, root, "secret", "x\n", day)
	if err := os.MkdirAll(filepath.Join(root, "var/log/consoles/cn6"), 0o755); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		dir, node string
		want      []string // nil: there is none.
	}{
		{"", "cn1", []string{"[  OK  ] Reached", "100%", "login:"}},
		{"", "cn2", []string{"Booting from Hard Disk...", "No bootable device."}},
		{"", "cn4", nil},
		{"/elsewhere", "cn4", []string{"x"}},
		{"/elsewhere", "cn1", nil}, // Only there, once a site has said where they are.
		{"/elsewhere", "../secret", nil},
		{"", "cn6", nil},
	} {
		got, err := Last(root, c.dir, c.node)
		if err != nil {
			t.Fatal(err)
		}
		if (got == nil) != (c.want == nil) || got != nil && (!slices.Equal(got.Lines, c.want) || !got.At.Equal(day)) {
			t.Errorf("%s: got %+v", c.node, got)
		}
	}
	got, err := Last(root, "", "cn3")
	if err != nil {
		t.Fatal(err)
	}
	if n := len(got.Lines); n > tail/20 || got.Lines[n-1] != "the end" {
		t.Errorf("%d lines, the last one %q", n, got.Lines[n-1])
	}
}
