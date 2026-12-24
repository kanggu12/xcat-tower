package xcat

import (
	"context"
	"errors"
	"io"
	"strings"
	"testing"

	"github.com/kanggu12/xcat-tower/internal/core/cluster"
	"github.com/kanggu12/xcat-tower/internal/core/reason"
	"github.com/kanggu12/xcat-tower/internal/machine/run"
)

const (
	recipe  = "rocky9.9-x86_64-netboot-compute"
	folder  = "/install/netboot/rocky9.9/x86_64/compute"
	made    = recipe + ".20261224-5"
	itsOwn  = "/install/netboot/rocky9.9/x86_64/" + made
	theLine = "cd /opt/xcat/share/xcat/netboot/rocky; ./genimage "
)

func TestImageDir(t *testing.T) {
	i := cluster.Image{OS: "rocky9.9", Arch: "x86_64", Profile: "compute"}
	for _, c := range []struct {
		dir  string
		site map[string]string
		want string
	}{
		{"/install/x/", nil, "/install/x"},
		{"", nil, folder},
		{"", map[string]string{"installdir": "/data"}, "/data/netboot/rocky9.9/x86_64/compute"},
	} {
		i.RootImgDir = c.dir
		if got := ImageDir(i, c.site); got != c.want {
			t.Errorf("%q, %v: got %s", c.dir, c.site, got)
		}
	}
	// Without one of them it would be the folder that many images are in.
	if got := ImageDir(cluster.Image{OS: "rocky9.9", Arch: "x86_64"}, nil); got != "" {
		t.Errorf("without a profile: got %s", got)
	}
}

func TestNamedDir(t *testing.T) {
	for name, want := range map[string]string{
		"rocky9.9-x86_64-netboot-compute":            "/install/netboot/rocky9.9/x86_64/compute",
		"rocky9.9-x86_64-netboot-compute.20261224-1": "/install/netboot/rocky9.9/x86_64/compute.20261224-1",
		"rocky9.9-x86_64-statelite-compute":          "/install/netboot/rocky9.9/x86_64/compute",
		"rocky9.9-x86_64-install-compute":            "",
		"rocky9.9-x86_64-netboot-":                   "",
		"rocky9.9-x86_64-netboot":                    "",
		"-x86_64-netboot-compute":                    "",
		"compute":                                    "",
	} {
		if got := NamedDir(name, nil); got != want {
			t.Errorf("%s: got %q", name, got)
		}
	}
}

func TestDefine(t *testing.T) {
	x, f := with(map[string]string{"lsdef": recorded(t, "build.txt")})
	if err := x.Define(t.Context(), made, recipe, itsOwn); err != nil {
		t.Fatal(err)
	}
	if want := "/opt/xcat/bin/mkdef -t osimage -o " + made + " --template " + recipe + " rootimgdir=" + itsOwn; f.calls[0] != want {
		t.Errorf("got %s", f.calls[0])
	}
	attrs, err := x.Definition(t.Context(), made)
	if err != nil || attrs["provmethod"] != "netboot" || attrs["permission"] != "755" || len(attrs) != 15 {
		t.Errorf("got %d: %v, %v", len(attrs), attrs, err)
	}
	// The new one has the folder of another: genimage would overwrite that image.
	if err := x.Define(t.Context(), made, recipe, itsOwn+"2"); err == nil {
		t.Error("the wrong folder was taken for the right one")
	}
	f.fails["mkdef"] = errors.New("no")
	if err := x.Define(t.Context(), made, recipe, itsOwn); err == nil {
		t.Error("mkdef failed, and nobody was told")
	}
}

func TestADefinitionThatCannotBeRead(t *testing.T) {
	for _, text := range []string{"", "Object name: other\n    a=b\n", "Object name: i\n    a=b\nmore\n", "Object name: i\n    more\n"} {
		x, _ := with(map[string]string{"lsdef": text})
		if attrs, err := x.Definition(t.Context(), "i"); err == nil {
			t.Errorf("%q: got %v", text, attrs)
		}
	}
}

// shells keeps what is run in a shell.
type shells struct {
	*told
	ran []run.Cmd
}

func (s *shells) Run(ctx context.Context, c run.Cmd) (run.Result, error) {
	if c.Args[0] == "/bin/sh" {
		s.ran = append(s.ran, c)
		return run.Result{}, s.fails["sh"]
	}
	return s.told.Run(ctx, c)
}

func TestGenerate(t *testing.T) {
	x, f := with(map[string]string{"genimage": recorded(t, "dryrun.txt")})
	s := &shells{told: f}
	x.Run, x.Env = s, []string{"PATH=/bin"}
	if err := x.Generate(t.Context(), recipe, folder, map[string]string{"b": "2 3", "a": "1"}, io.Discard); err != nil {
		t.Fatal(err)
	}
	c := s.ran[0]
	if !strings.HasPrefix(c.Args[2], theLine) || strings.Join(c.Env, " ") != "PATH=/bin a=1 b=2 3" || !c.Mounts || !c.Alone {
		t.Errorf("got %+v", c)
	}
	// What people know is genimage, and not the shell that it was started with.
	f.fails["sh"] = &run.Failed{Name: "sh", Exit: 1}
	if err := x.Generate(t.Context(), recipe, folder, nil, io.Discard); err == nil || !strings.HasPrefix(err.Error(), "genimage") {
		t.Errorf("got %v", err)
	}
}

// An image that somebody has changed must not go through the script for new ones again.
func TestInitrd(t *testing.T) {
	said := strings.Replace(recorded(t, "dryrun.txt"), " "+recipe+"\n", ` --onlyinitrd -k 5.14.0-1 --postinstall "/install/custom/a b.postinstall" `+recipe+"\n", 1)
	x, f := with(map[string]string{"genimage": said})
	s := &shells{told: f}
	x.Run = s
	if err := x.Initrd(t.Context(), recipe, folder, "5.14.0-1", map[string]string{"a": "1"}, io.Discard); err != nil {
		t.Fatal(err)
	}
	if want := "genimage --dryrun --onlyinitrd -k 5.14.0-1 " + recipe; !strings.HasSuffix(f.calls[0], want) {
		t.Errorf("asked %q", f.calls)
	}
	if c := s.ran[0]; strings.Contains(c.Args[2], "postinstall") || !strings.Contains(c.Args[2], "-k 5.14.0-1 "+recipe) || !c.Mounts {
		t.Errorf("got %+v", c)
	}
}

// What does not say clearly that it makes this image in this folder is not run.
func TestALineThatIsNotTheRightOneIsNotRun(t *testing.T) {
	right := recorded(t, "dryrun.txt")
	for _, c := range []struct{ what, says, code string }{
		{"the definition has another folder by now", strings.ReplaceAll(right, folder, folder+"-gpu"), reason.Replaced},
		{"no folder is named", strings.ReplaceAll(right, "--rootimgdir "+folder, ""), reason.Replaced},
		{"two lines", right + right, reason.Unreadable},
		{"nothing", "", reason.Unreadable},
		{"a complaint", "Generating image: \nError: [mn1]: Cannot find image 'x' from the osimage table.\n", ""},
	} {
		x, f := with(map[string]string{"genimage": c.says})
		s := &shells{told: f}
		x.Run = s
		err := x.Generate(t.Context(), recipe, folder, nil, io.Discard)
		var r *reason.Reason
		if len(s.ran) > 0 || err == nil || errors.As(err, &r) != (c.code != "") || r != nil && r.Code != c.code {
			t.Errorf("%s: ran %v, %v", c.what, s.ran, err)
		}
	}
}

func TestPack(t *testing.T) {
	x, f := with(nil)
	if err := x.Pack(t.Context(), made, io.Discard); err != nil || f.calls[0] != "/opt/xcat/sbin/packimage "+made {
		t.Errorf("got %v, %v", f.calls, err)
	}
}
