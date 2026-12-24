package xcat

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"maps"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/kanggu12/xcat-tower/internal/core/cluster"
	"github.com/kanggu12/xcat-tower/internal/core/reason"
	"github.com/kanggu12/xcat-tower/internal/machine/run"
)

// making is how long an image may take. Nobody knows how many packages it has, and
// whoever waits can abort it.
const making = 24 * time.Hour

// ImageDir is the folder of an image: its rootimgdir, or where xCAT has it when that
// is not set. It is "" for one that has none.
func ImageDir(i cluster.Image, site map[string]string) string {
	if i.RootImgDir != "" {
		return filepath.Clean(i.RootImgDir)
	}
	if i.OS == "" || i.Arch == "" || i.Profile == "" { // It would be a folder with many images in it.
		return ""
	}
	return filepath.Join(InstallDir(site), "netboot", i.OS, i.Arch, i.Profile)
}

// InstallDir is where xCAT has everything that nodes get.
func InstallDir(site map[string]string) string { return cmp.Or(site["installdir"], "/install") }

// NamedDir is the folder that xCAT takes for that of an osimage that is not defined, by
// its name alone, or "" when the name has not the form for it.
func NamedDir(name string, site map[string]string) string {
	f := strings.SplitN(name, "-", 4)
	if len(f) < 4 || f[0] == "" || f[1] == "" || f[3] == "" {
		return ""
	}
	switch f[2] {
	case "netboot", "statelite", "raw", "sysclone":
		return filepath.Join(InstallDir(site), "netboot", f[0], f[1], f[3])
	}
	return ""
}

// Definition returns every attribute of an osimage that is set.
func (x *XCAT) Definition(ctx context.Context, name string) (map[string]string, error) {
	out, err := x.call(ctx, answer, "lsdef", "-t", "osimage", "-l", "-o", name)
	if err != nil {
		return nil, err
	}
	attrs := map[string]string{}
	for i, line := range strings.Split(strings.TrimRight(out, "\n"), "\n") {
		if i == 0 {
			if line != "Object name: "+name {
				return nil, fmt.Errorf("lsdef: cannot read the line %q", line)
			}
			continue
		}
		attr, ok := strings.CutPrefix(line, "    ")
		key, value, has := strings.Cut(attr, "=")
		if !ok || !has {
			return nil, fmt.Errorf("lsdef: cannot read the line %q", line)
		}
		attrs[key] = value
	}
	return attrs, nil
}

// Define makes an osimage out of another one, with a folder of its own. Both in one
// command: a definition that still had the folder of the other one would have genimage
// overwrite that image.
func (x *XCAT) Define(ctx context.Context, name, from, folder string) error {
	if _, err := x.call(ctx, answer, "mkdef", DefineArgs(name, from, folder)...); err != nil {
		return err
	}
	// mkdef can end with 0 and complain.
	attrs, err := x.Definition(ctx, name)
	if err != nil {
		return err
	}
	if attrs["rootimgdir"] != folder {
		return fmt.Errorf("mkdef gave %s the rootimgdir %q, not %s", name, attrs["rootimgdir"], folder)
	}
	return nil
}

// DefineArgs are the arguments of mkdef for that.
func DefineArgs(name, from, folder string) []string {
	return []string{"-t", "osimage", "-o", name, "--template", from, "rootimgdir=" + folder}
}

// Generate installs an image into its folder. env is added to the environment of the
// programs that do it.
//
// The genimage command has xCAT's daemon do the work. The variables would not get there,
// an installation would go on when somebody stops the command, and what it mounts would
// stay behind. So the command is only asked for the line that the daemon would run, which
// its --dryrun is for, and that runs below this program.
//
// folder is where the image has to go. A line for another one is not run: somebody has
// changed the definition, and there may be an image that nodes use.
func (x *XCAT) Generate(ctx context.Context, name, folder string, env map[string]string, out io.Writer) error {
	line, err := x.line(ctx, folder, name)
	if err != nil {
		return err
	}
	return x.generate(ctx, line, env, out)
}

// Initrd makes the kernel file and the initrd of an image anew, for one of the kernels
// that are installed in it.
func (x *XCAT) Initrd(ctx context.Context, name, folder, kernel string, env map[string]string, out io.Writer) error {
	line, err := x.line(ctx, folder, "--onlyinitrd", "-k", kernel, name)
	if err != nil {
		return err
	}
	// Also this one would run the script for new images again, over what somebody has
	// changed since.
	return x.generate(ctx, postinstall.ReplaceAllString(line, ""), env, out)
}

var postinstall = regexp.MustCompile(` --postinstall "[^"]*"`)

// line asks for what the daemon would run.
func (x *XCAT) line(ctx context.Context, folder string, args ...string) (string, error) {
	said, err := x.call(ctx, answer, "genimage", append([]string{"--dryrun"}, args...)...)
	if err != nil {
		return "", err
	}
	line := ""
	for l := range strings.Lines(said) {
		if l = strings.TrimSpace(l); strings.HasPrefix(l, "cd ") && strings.Contains(l, "; ./genimage ") {
			if line != "" {
				return "", reason.New(reason.Unreadable, "genimage --dryrun")
			}
			line = l
		}
	}
	if line == "" {
		if last := strings.TrimSpace(said); last != "" { // It says what is missing, and ends with 0.
			return "", errors.New(last[strings.LastIndexByte(last, '\n')+1:])
		}
		return "", reason.New(reason.Unreadable, "genimage --dryrun")
	}
	if _, after, ok := strings.Cut(line, " --rootimgdir "); !ok || !strings.HasPrefix(after+" ", folder+" ") {
		return "", reason.New(reason.Replaced, args[len(args)-1])
	}
	return line, nil
}

// generate runs such a line.
func (x *XCAT) generate(ctx context.Context, line string, env map[string]string, out io.Writer) error {
	all := slices.Clone(x.Env)
	for _, k := range slices.Sorted(maps.Keys(env)) {
		all = append(all, k+"="+env[k])
	}
	_, err := x.Run.Run(ctx, run.Cmd{Args: []string{"/bin/sh", "-c", line}, Env: all, Timeout: making, Also: out, Mounts: true, Alone: true})
	return named(err, "genimage")
}

// Pack makes the file that nodes load out of the folder of an image.
func (x *XCAT) Pack(ctx context.Context, name string, out io.Writer) error {
	_, err := x.Run.Run(ctx, run.Cmd{Args: []string{x.path("packimage"), name}, Env: x.Env, Timeout: making, Also: out})
	return err
}

// named has a failure tell the program that people know, in place of the shell.
func named(err error, name string) error {
	var f *run.Failed
	if errors.As(err, &f) {
		f.Name = name
	}
	return err
}
