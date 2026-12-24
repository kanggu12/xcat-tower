package state

import (
	"errors"
	"testing"
	"time"

	"github.com/kanggu12/xcat-tower/internal/core/fact"
)

var now = time.Date(2026, 12, 24, 21, 0, 0, 0, time.UTC)

func ago(d time.Duration) time.Time { return now.Add(-d) }

// matching is a node for which everything is as it should be: given the image an
// hour ago, started half an hour ago.
func matching() Facts {
	return Facts{
		Assigned: "compute.20261218-1", AssignedID: fact.Some("id-new"), BootFile: fact.Some("compute.20261218-1"),
		Placed: fact.Some(ago(time.Hour)), KernelArgs: "quiet",
		Running: fact.Some(Running{Image: "compute.20261218-1", ID: "id-new", BootID: "b", Since: ago(30 * time.Minute), Args: "a=b quiet"}),
		Power:   fact.Some(true), Status: "booted", StatusAt: ago(29 * time.Minute), Now: now,
	}
}

func TestJudge(t *testing.T) {
	refused := errors.New("connection refused")
	old := Running{Image: "compute.20261120-2", ID: "id-old", Since: ago(24 * time.Hour), Args: "quiet"}
	for _, c := range []struct {
		name string
		set  func(*Facts)
		want State
	}{
		{"as it should be", func(*Facts) {}, Same},
		{"given a new image since it started", func(f *Facts) { f.Running = fact.Some(old) }, Reboot},
		{"started after that and still on the old one", func(f *Facts) {
			r := old
			r.Since = ago(10 * time.Minute)
			f.Running = fact.Some(r)
		}, Different},
		{"given the image while it was starting", func(f *Facts) {
			r := old
			r.Since = ago(time.Hour - time.Minute)
			f.Running = fact.Some(r)
		}, Reboot},
		// The same name, packed again: only the number differs.
		{"the same image packed again", func(f *Facts) {
			f.AssignedID, f.Placed = fact.Some("id-newer"), fact.Some(ago(time.Minute))
		}, Reboot},
		{"another name for the same files", func(f *Facts) {
			f.Assigned, f.BootFile = "compute.current", fact.Some("compute.current")
		}, Same},
		{"other kernel arguments", func(f *Facts) { f.KernelArgs = "quiet iommu=pt" }, Settings},
		{"nodeset wrote the database and not the boot file", func(f *Facts) { f.BootFile = fact.Some("compute.20261120-2") }, Misplaced},
		{"the same, and it runs the old image", func(f *Facts) {
			f.BootFile, f.Running = fact.Some("compute.20261120-2"), fact.Some(old)
		}, Misplaced},
		{"no boot file", func(f *Facts) { f.BootFile = fact.None[string]() }, Misplaced},
		{"the assigned image is not packed", func(f *Facts) { f.AssignedID = fact.None[string]() }, Misplaced},
		{"no osimage", func(f *Facts) { f.Assigned = "" }, Unassigned},
		{"from a disk, whatever it is assigned", func(f *Facts) { f.Running = fact.Some(Running{Disk: true}) }, Disk},
		{"in memory and told to install", func(f *Facts) { f.Installs = true }, Reboot},

		// What could not be read never counts as fine.
		{"the image's number was not read", func(f *Facts) { f.AssignedID = fact.Unknown[string](refused) }, Unknown},
		{"the node gives no number", func(f *Facts) { f.Running = fact.Some(Running{Image: "compute.20261218-1"}) }, Unknown},
		{"no number, and another name", func(f *Facts) {
			f.Running = fact.Some(Running{Image: "compute.20261120-2", Since: ago(24 * time.Hour)})
		}, Reboot},
		{"the node says nothing about its image", func(f *Facts) { f.Running = fact.Some(Running{}) }, Unknown},
		{"another image, and the boot file was not read", func(f *Facts) {
			f.Running, f.BootFile = fact.Some(old), fact.Unknown[string](refused)
		}, Unknown},

		// A node that does not answer.
		{"no answer", func(f *Facts) { f.Running = fact.Unknown[Running](refused) }, NoAnswer},
		{"no answer, and nobody can ask its BMC", func(f *Facts) {
			f.Running, f.Power = fact.Unknown[Running](refused), fact.Unknown[bool](refused)
		}, NoAnswer},
		{"switched off", func(f *Facts) { f.Running, f.Power = fact.Unknown[Running](refused), fact.Some(false) }, Off},
		{"on its way up", func(f *Facts) {
			f.Running, f.Status, f.StatusAt = fact.Unknown[Running](refused), "netbooting", ago(5*time.Minute)
		}, Booting},
		{"on its way up for two hours", func(f *Facts) {
			f.Running, f.Status, f.StatusAt = fact.Unknown[Running](refused), "netbooting", ago(2*time.Hour)
		}, NoAnswer},
		{"not asked yet", func(f *Facts) { f.Running, f.Power = fact.Of[Running]{}, fact.Of[bool]{} }, Unread},
		{"only its BMC was asked", func(f *Facts) { f.Running = fact.Of[Running]{} }, Unread},
	} {
		f := matching()
		c.set(&f)
		if got := Judge(f); got != c.want {
			t.Errorf("%s: got %s, want %s", c.name, got, c.want)
		}
	}
}

// With nothing known a node is unread, and never a match.
func TestNothingKnownIsNeverAMatch(t *testing.T) {
	if got := Judge(Facts{}); got != Unread {
		t.Errorf("got %s", got)
	}
	// Taking any one fact away from a node that matches must not leave it matching
	// for a wrong reason: the image's number and the node's answer both decide.
	for name, take := range map[string]func(*Facts){
		"the image's number": func(f *Facts) { f.AssignedID = fact.Of[string]{} },
		"the node's answer":  func(f *Facts) { f.Running = fact.Of[Running]{} },
	} {
		f := matching()
		take(&f)
		if got := Judge(f); got == Same {
			t.Errorf("without %s it still matches", name)
		}
	}
}

func TestHasArgs(t *testing.T) {
	const line = "imgurl=http://10.0.0.1:80//install/rootimg.cpio.gz XCAT=10.0.0.1:3001 console=tty0 console=ttyS0,115200 quiet dyndbg=\"file a.c +p\"\n"
	for added, want := range map[string]bool{
		"":                                     true,
		"quiet":                                true,
		"quiet  console=tty0":                  true,
		"console=ttyS1":                        false,
		"iommu=pt quiet":                       false,
		"quiet quiet":                          false, // Given twice, and it runs with one.
		`dyndbg="file a.c +p"`:                 true,
		`dyndbg="file b.c +p"`:                 false,
		"R::crashkernel=512M quiet":            true, // For installed systems only.
		"ip=#hosts.ip# quiet":                  true, // Filled in for each node.
		"hugepagesz=1G hugepages=4 console=t0": false,
	} {
		if got := hasArgs(line, added); got != want {
			t.Errorf("%q: got %v", added, got)
		}
	}
}

func TestEveryStateHasAName(t *testing.T) {
	seen := map[string]bool{}
	for s := Unread; s <= Unassigned; s++ {
		if s.String() == "" || seen[s.String()] {
			t.Errorf("state %d is called %q", s, s)
		}
		seen[s.String()] = true
	}
	if len(seen) != len(names) {
		t.Errorf("%d states and %d names", len(seen), len(names))
	}
}
