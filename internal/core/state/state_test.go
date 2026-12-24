package state

import (
	"errors"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/kanggu12/xcat-tower/internal/core/fact"
	"github.com/kanggu12/xcat-tower/internal/core/reason"
)

var now = time.Date(2026, 12, 24, 21, 0, 0, 0, time.UTC)

func ago(d time.Duration) time.Time { return now.Add(-d) }

// matching is a node for which everything is as it should be: given the image an
// hour ago, started half an hour ago.
func matching() Facts {
	return Facts{
		Assigned: "compute.20261218-1", AssignedID: fact.Some("id-new"), BootFile: fact.Some("compute.20261218-1"),
		SameFolder: fact.Some(true), BootArgs: "a=b quiet", Loads: fact.Some(true),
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
		{"a kernel argument was taken away", func(f *Facts) { f.BootArgs = "quiet" }, Settings},
		{"the kernel on the server is not the image's", func(f *Facts) { f.Loads = fact.Some(false) }, Misplaced},
		{"nobody compared the kernels", func(f *Facts) { f.Loads = fact.Unknown[bool](refused) }, Same},
		// Statelite nodes mount the folder: what is in it is what they run.
		{"statelite, mounted", func(f *Facts) { statelite(f); f.Mounted, f.AssignedID = true, fact.None[string]() }, Same},
		{"statelite, mounted from elsewhere", func(f *Facts) {
			statelite(f)
			f.Mounted, f.SameFolder, f.Placed = true, fact.Some(false), fact.Some(ago(time.Minute))
		}, Reboot},
		{"statelite, mounted, and the folder is not known", func(f *Facts) {
			statelite(f)
			f.Mounted, f.SameFolder = true, fact.Unknown[bool](refused)
		}, Unknown},
		{"statelite, in memory", statelite, Same},
		// xCAT's own netboot and statelite osimages share a folder and its number.
		{"statelite, and assigned the netboot image of the same folder", func(f *Facts) { statelite(f); f.Statelite = false }, Different},
		{"nodeset wrote the database and not the boot file", func(f *Facts) { f.BootFile = fact.Some("compute.20261120-2") }, Misplaced},
		{"the same, and it runs the old image", func(f *Facts) {
			f.BootFile, f.Running = fact.Some("compute.20261120-2"), fact.Some(old)
		}, Misplaced},
		{"no boot file", func(f *Facts) { f.BootFile = fact.None[string]() }, Misplaced},
		{"the assigned image is not packed", func(f *Facts) { f.AssignedID = fact.None[string]() }, Misplaced},
		{"no osimage", func(f *Facts) { f.Assigned = "" }, Unassigned},
		{"from a disk, whatever it is assigned", func(f *Facts) { f.Running = fact.Some(Running{Disk: true}) }, Disk},
		{"in memory and told to install", func(f *Facts) { f.Installs = true }, Reboot},
		{"the same, and nodeset was not run", func(f *Facts) { f.Installs, f.BootFile = true, fact.Some("compute.20261120-2") }, Misplaced},
		{"the same, and the boot file was not read", func(f *Facts) { f.Installs, f.BootFile = true, fact.Unknown[string](refused) }, Unknown},

		// What could not be read never counts as fine.
		{"the image's number was not read", func(f *Facts) { f.AssignedID = fact.Unknown[string](refused) }, Unknown},
		{"the node gives no number", func(f *Facts) { f.Running = fact.Some(Running{Image: "compute.20261218-1"}) }, Unknown},
		// Another name can be another name for the same files.
		{"no number, and another name", func(f *Facts) {
			f.Running, f.SameFolder = fact.Some(Running{Image: "compute.20261120-2", Since: ago(24 * time.Hour)}), fact.Unknown[bool](refused)
		}, Unknown},
		{"no number, and another folder", func(f *Facts) {
			f.Running, f.SameFolder = fact.Some(Running{Since: ago(24 * time.Hour)}), fact.Some(false)
		}, Reboot},
		{"the image's number was not read, and it runs from another folder", func(f *Facts) {
			f.AssignedID, f.SameFolder = fact.Unknown[string](refused), fact.Some(false)
		}, Different},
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
		{"on its way up, by a clock that is a little ahead", func(f *Facts) {
			f.Running, f.Status, f.StatusAt = fact.Unknown[Running](refused), "netbooting", ago(-time.Minute)
		}, Booting},
		// Read in another time zone, a node that hangs would be on its way up for hours.
		{"on its way up in three hours from now", func(f *Facts) {
			f.Running, f.Status, f.StatusAt = fact.Unknown[Running](refused), "netbooting", ago(-3*time.Hour)
		}, NoAnswer},
		{"the question never reached it", func(f *Facts) { f.Running = fact.Unknown[Running](reason.New(reason.AskFailed, "x")) }, Unknown},
		{"its answer was not understood", func(f *Facts) { f.Running = fact.Unknown[Running](reason.New(reason.Unreadable, "x")) }, Unknown},
		{"the question never reached it, and its BMC says that it is off", func(f *Facts) {
			f.Running, f.Power = fact.Unknown[Running](reason.New(reason.AskFailed, "x")), fact.Some(false)
		}, Off},
		{"the question never reached it, and it is assigned nothing", func(f *Facts) {
			f.Assigned, f.Running = "", fact.Unknown[Running](reason.New(reason.AskFailed, "x"))
		}, Unknown},
		{"a switch does not answer", func(f *Facts) { f.Assigned, f.Running = "", fact.Unknown[Running](refused) }, Unassigned},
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

// What a node starts next can be told of one that is off, and matters most then.
func TestStarts(t *testing.T) {
	refused := errors.New("permission denied")
	other, silent := fact.Some("compute.20261120-2"), fact.Unknown[Running](refused)
	for _, c := range []struct {
		name string
		set  func(*Facts)
		want string
	}{
		{"as it should be", func(*Facts) {}, "yes"},
		{"it still runs another image", func(f *Facts) { f.Running = fact.Some(Running{Image: "old", ID: "id-old"}) }, "yes"},
		{"its boot file starts another", func(f *Facts) { f.BootFile = other }, "no"},
		{"the same, and it is off", func(f *Facts) { f.BootFile, f.Running, f.Power = other, silent, fact.Some(false) }, "no"},
		{"the same, and it does not answer", func(f *Facts) { f.BootFile, f.Running = other, silent }, "no"},
		{"it has no boot file, and is off", func(f *Facts) { f.BootFile, f.Running = fact.None[string](), silent }, "no"},
		{"it loads another kernel", func(f *Facts) { f.Loads, f.Running = fact.Some(false), silent }, "no"},
		{"nothing is packed", func(f *Facts) { f.AssignedID = fact.None[string]() }, "no"},
		{"its boot file was not read", func(f *Facts) { f.BootFile = fact.Unknown[string](refused) }, "?"},
		{"it is assigned nothing", func(f *Facts) { f.Assigned, f.BootFile = "", fact.None[string]() }, "yes"},
		{"it runs from its disk", func(f *Facts) { f.Running, f.BootFile = fact.Some(Running{Disk: true}), fact.None[string]() }, "yes"},
		{"it was installed, and is off", func(f *Facts) { f.Installs, f.BootFile, f.Running = true, fact.None[string](), silent }, "yes"},
		{"it is to be installed, and its boot file starts another", func(f *Facts) { f.Installs, f.BootFile, f.Running = true, other, silent }, "no"},
		{"it runs from memory, is to be installed, and has no boot file", func(f *Facts) { f.Installs, f.BootFile = true, fact.None[string]() }, "no"},
	} {
		f := matching()
		c.set(&f)
		got := "?"
		if starts, ok := Starts(f).Get(); ok && starts {
			got = "yes"
		} else if ok {
			got = "no"
		}
		if got != c.want {
			t.Errorf("%s: got %s, want %s", c.name, got, c.want)
		}
	}
}

// statelite makes a node that runs a statelite image from memory.
func statelite(f *Facts) {
	r, _ := f.Running.Get()
	r.Root.Statelite = true
	f.Running, f.Statelite = fact.Some(r), true
}

// Taking any one fact away from a node that matches leaves it matching only where
// the table says why that is right.
func TestNothingKnownIsNeverAMatch(t *testing.T) {
	if got := Judge(Facts{Assigned: "x"}); got != Unread {
		t.Errorf("got %s", got)
	}
	still := map[string]string{
		"SameFolder": "the numbers decide",
		"BootFile":   "it runs the right image now; that the next boot is not known is said beside it",
		"BootArgs":   "there is nothing to compare with",
		"Loads":      "as for the boot file",
		"Placed":     "asked only when it runs something else",
		"KernelArgs": "the osimage adds none",
		"Power":      "it answered, so it is on",
		"Status":     "it answered",
		"StatusAt":   "it answered",
		"Now":        "it answered",
		"Installs":   "false is as it was",
		"Statelite":  "false is as it was",
		"Mounted":    "false is as it was",
	}
	fields := reflect.TypeOf(Facts{})
	for i := range fields.NumField() {
		f, name := matching(), fields.Field(i).Name
		reflect.ValueOf(&f).Elem().Field(i).SetZero()
		if got := Judge(f); (got == Same) != (still[name] != "") {
			t.Errorf("without %s: got %s", name, got)
		}
	}
}

func TestExtraArgs(t *testing.T) {
	const given = "imgurl=http://${next-server}:80//install/x/rootimg.cpio.gz XCAT=${next-server}:3001 NODE=cn1 FC=0  console=tty0 console=ttyS0,115200  quiet  BOOTIF=01-${netX/mac:hexhyp}"
	const line = "imgurl=http://10.0.0.1:80//install/x/rootimg.cpio.gz XCAT=10.0.0.1:3001 NODE=cn1 FC=0 console=tty0 console=ttyS0,115200 quiet BOOTIF=01-52-54-00-78-01-12"
	for _, c := range []struct{ line, given, want string }{
		{line, given, ""},
		{line + " nomodeset", given, "nomodeset"},
		{line + " initrd=initrd", given, ""}, // UEFI has the loader add it.
		{line + " quiet", given, "quiet"},
		{line, strings.Replace(given, "console=ttyS0,115200", "", 1), "console=ttyS0,115200"},
		{line, "", ""}, // Not read: nothing can be said.
	} {
		if got := strings.Join(ExtraArgs(c.line, c.given), " "); got != c.want {
			t.Errorf("%s: got %q, want %q", c.line, got, c.want)
		}
	}
}

func TestRootOf(t *testing.T) {
	for line, want := range map[string]Root{
		"imgurl=http://10.0.0.1:80//install/netboot/a/x86_64/compute/rootimg.cpio.gz quiet": {Folder: "/install/netboot/a/x86_64/compute", Statelite: false},
		"imgurl=http://${next-server}:80//install/netboot/a/rootimg.cpio.gz.metainfo":       {Folder: "/install/netboot/a", Statelite: false},
		"imgurl=https://[fd00::1]:80//install/netboot/a/rootimg-statelite.gz STATEMNT=":     {Folder: "/install/netboot/a", Statelite: true},
		"root=nfs:10.0.0.1:/install/netboot/a/rootimg:ro,vers=4 STATEMNT= XCAT=x":           {Folder: "/install/netboot/a", Statelite: true, Server: "10.0.0.1"},
		"root=nfs:[fd00::1]:/install/netboot/a/rootimg:ro STATEMNT=10.0.0.1:/state":         {Folder: "/install/netboot/a", Statelite: true, Server: "fd00::1"},
		"NFSROOT=10.0.0.1:/install/netboot/a STATEMNT=":                                     {Folder: "/install/netboot/a", Statelite: true, Server: "10.0.0.1"},
		"root=/dev/sda3 quiet": {},
		"imgurl=nonsense":      {},
		"":                     {},
	} {
		if got := RootOf(line); got != want {
			t.Errorf("%s: got %+v", line, got)
		}
	}
}

func TestMissingArgs(t *testing.T) {
	const line = "imgurl=http://10.0.0.1:80//install/rootimg.cpio.gz XCAT=10.0.0.1:3001 console=tty0 console=ttyS0,115200 quiet dyndbg=\"file a.c +p\"\n"
	for added, want := range map[string]string{
		"":                          "",
		"quiet":                     "",
		"quiet  console=tty0":       "",
		"console=ttyS1":             "console=ttyS1",
		"iommu=pt quiet":            "iommu=pt",
		"quiet quiet":               "quiet", // Given twice, and it runs with one.
		`dyndbg="file a.c +p"`:      "",
		`dyndbg="file b.c +p"`:      `dyndbg="file b.c +p"`,
		"R::crashkernel=512M quiet": "", // For installed systems only.
		"ip=#hosts.ip# quiet":       "", // Filled in for each node.
		"LOG=!myipfn!:514 quiet":    "", // The same, with the address of its server.
		"hugepages=4 console=t0":    "hugepages=4 console=t0",
	} {
		if got := strings.Join(MissingArgs(line, added), " "); got != want {
			t.Errorf("%q: got %q, want %q", added, got, want)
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
