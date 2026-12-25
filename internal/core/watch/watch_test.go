package watch

import (
	"fmt"
	"strings"
	"testing"
	"time"
)

func node(name, state string) Finding { return Finding{What: Node, Name: name, State: state} }

// say is a change in a line: "+n1 silent -n2 different".
func say(c Change) string {
	var all []string
	for _, f := range c.New {
		all = append(all, "+"+f.Name+" "+f.State)
	}
	for _, f := range c.Gone {
		all = append(all, "-"+f.Name+" "+f.State)
	}
	return strings.Join(all, ", ")
}

func TestWhatIsTold(t *testing.T) {
	silent, different, unknown := node("n1", "no-answer"), node("n1", "different"), node("n1", Unknown)
	all := func(f ...Finding) []Finding { return f }
	type look struct {
		now    []Finding
		unsure bool
		deaf   bool // Whoever is told does not hear it.
		want   string
	}
	for name, looks := range map[string][]look{
		"it stays":                   {{now: all(silent)}, {now: all(silent), want: "+n1 no-answer"}, {now: all(silent)}, {now: all(silent)}},
		"it was only once":           {{now: all(silent)}, {}, {now: all(silent)}, {}},
		"it is over":                 {{now: all(silent)}, {now: all(silent), want: "+n1 no-answer"}, {want: "-n1 no-answer"}, {}},
		"it is something else":       {{now: all(silent)}, {now: all(silent), want: "+n1 no-answer"}, {now: all(different)}, {now: all(different), want: "+n1 different"}, {want: "-n1 different"}},
		"something else, then over":  {{now: all(silent)}, {now: all(silent), want: "+n1 no-answer"}, {now: all(different)}, {want: "-n1 no-answer"}, {}},
		"it comes and goes back":     {{now: all(silent)}, {now: all(silent), want: "+n1 no-answer"}, {now: all(different)}, {now: all(silent)}, {now: all(silent)}},
		"nobody can tell":            {{now: all(silent)}, {now: all(silent), want: "+n1 no-answer"}, {unsure: true}, {now: all(unknown)}, {now: all(silent)}, {want: "-n1 no-answer"}},
		"nobody can tell for long":   {{now: all(unknown)}, {now: all(unknown), want: "+n1 unknown"}, {now: all(silent)}, {now: all(silent), want: "+n1 no-answer"}},
		"nobody knows, all at once":  {{now: all(silent)}, {now: all(unknown), want: "+n1 unknown"}, {now: all(unknown)}, {want: "-n1 unknown"}},
		"nobody hears of it":         {{now: all(silent)}, {now: all(silent), deaf: true, want: "+n1 no-answer"}, {now: all(silent), want: "+n1 no-answer"}, {now: all(silent)}},
		"nobody hears of its end":    {{now: all(silent)}, {now: all(silent), want: "+n1 no-answer"}, {deaf: true, want: "-n1 no-answer"}, {want: "-n1 no-answer"}, {}},
		"its end, and it is back":    {{now: all(silent)}, {now: all(silent), want: "+n1 no-answer"}, {deaf: true, want: "-n1 no-answer"}, {now: all(silent)}, {now: all(silent)}, {want: "-n1 no-answer"}},
		"another one comes later":    {{now: all(silent)}, {now: all(silent, node("n2", "different")), want: "+n1 no-answer"}, {now: all(silent, node("n2", "different")), want: "+n2 different"}},
		"the same name, another one": {{now: all(silent, Finding{What: Out, Name: "n1"})}, {now: all(silent, Finding{What: Out, Name: "n1"}), want: "+n1 no-answer, +n1 "}, {now: all(silent), want: "-n1 "}},
	} {
		m, at := Memory{}, time.Date(2026, 12, 25, 9, 0, 0, 0, time.UTC)
		for i, l := range looks {
			var c Change
			m, c = m.Next(l.now, func(Finding) bool { return l.unsure }, at, 2*time.Minute)
			if got := say(c); got != l.want {
				t.Errorf("%s: look %d told %q, want %q", name, i+1, got, l.want)
			}
			if !l.deaf {
				m = m.Told(c)
			}
			at = at.Add(2 * time.Minute)
		}
	}
}

// A sick node can give another reason each time. A node that starts is fine for a while, and
// is told of when it has been at it for longer than any should be.
func TestHowLongItHasBeenSo(t *testing.T) {
	ssh, refused := node("n1", "no-answer"), node("n1", "no-answer")
	ssh.Code, refused.Code = "ssh", "refused"
	starts := node("n1", "booting")
	starts.Wait = time.Hour
	m, at := Memory{}, time.Date(2026, 12, 25, 9, 0, 0, 0, time.UTC)
	look := func(want string, shown int, now ...Finding) {
		t.Helper()
		var c Change
		m, c = m.Next(now, func(Finding) bool { return false }, at, 2*time.Minute)
		if got := say(c); got != want {
			t.Errorf("told %q, want %q", got, want)
		}
		if len(m.Shown()) != shown {
			t.Errorf("shows %v", m.Shown())
		}
		m, at = m.Told(c), at.Add(time.Minute)
	}
	look("", 1, ssh)
	look("", 1, refused)
	look("+n1 no-answer", 1, ssh)
	for range 30 { // Somebody has restarted it, and that is not the end of it.
		look("", 0, starts)
	}
	look("-n1 no-answer", 0)
	for range 60 { // It starts again and again.
		look("", 0, starts)
	}
	look("+n1 booting", 1, starts)
	look("", 1, starts)
	look("", 1, ssh)
	look("", 1, ssh)
	look("+n1 no-answer", 1, ssh)
	look("-n1 no-answer", 0)
	// One that has started for a while and then says nothing is as new as that.
	look("", 0, starts)
	look("", 0, starts)
	look("", 0, starts)
	look("", 1, ssh)
	look("", 1, ssh)
	look("+n1 no-answer", 1, ssh)
	look("-n1 no-answer", 0)
	// One that has started and then hangs, so that nobody can tell, is told of as well.
	look("", 0, starts)
	look("", 1, node("n1", Unknown))
	look("", 1, node("n1", Unknown))
	look("+n1 unknown", 1, node("n1", Unknown))
	look("", 1, node("n1", Unknown))
	look("-n1 unknown", 0)
	// The same for one that they were told of before somebody restarted it.
	look("", 1, ssh)
	look("", 1, ssh)
	look("+n1 no-answer", 1, ssh)
	look("", 0, starts)
	look("", 1, node("n1", Unknown))
	look("", 1, node("n1", Unknown))
	look("+n1 unknown", 1, node("n1", Unknown))
}

// Nobody has heard that it is over, and then nobody can tell for a while. It is told later.
func TestTheEndIsNotLost(t *testing.T) {
	m, at := Memory{}, time.Date(2026, 12, 25, 9, 0, 0, 0, time.UTC)
	var c Change
	next := func(unsure bool, now ...Finding) string {
		m, c = m.Next(now, func(Finding) bool { return unsure }, at, 0)
		at = at.Add(time.Minute)
		return say(c)
	}
	if got := next(false, node("n1", "no-answer")); got != "+n1 no-answer" {
		t.Fatal(got)
	}
	m = m.Told(c)
	if got := next(false); got != "-n1 no-answer" { // The hook fails.
		t.Fatal(got)
	}
	if got := next(true); got != "" {
		t.Fatal(got)
	}
	m = m.Told(c)
	if got := next(false); got != "-n1 no-answer" {
		t.Errorf("told %q", got)
	}
	if m = m.Told(c); len(m.Found) != 0 {
		t.Errorf("remembers %v", m.Found)
	}
}

func TestGroups(t *testing.T) {
	early, late := time.Unix(100, 0), time.Unix(200, 0)
	got := Groups([]Finding{{What: Task, Name: "t1", State: "paused", Since: late}, {What: Node, Name: "n1", State: "no-answer", Since: late},
		{What: Node, Name: "n2", State: "different", Since: late}, {What: Node, Name: "n3", State: "no-answer", Since: early}, {What: Read, Name: "slurm", Since: late}})
	var all []string
	for _, g := range got {
		all = append(all, fmt.Sprintf("%s %v %s %d", g.What, g.Names, g.State, g.Since.Unix()))
	}
	want := "read [slurm]  200; node [n1 n3] no-answer 100; node [n2] different 200; task [t1] paused 200"
	if strings.Join(all, "; ") != want {
		t.Errorf("got %s", strings.Join(all, "; "))
	}
}
