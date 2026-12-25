// Package cli is the command line of xcat-tower.
package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/signal"
	"slices"
	"strings"
	"syscall"
	"time"

	"github.com/charmbracelet/x/term"
	"github.com/spf13/cobra"
	"github.com/spf13/pflag"

	"github.com/kanggu12/xcat-tower/internal/core/reason"
	"github.com/kanggu12/xcat-tower/internal/engine/demo"
	"github.com/kanggu12/xcat-tower/internal/engine/doctor"
	"github.com/kanggu12/xcat-tower/internal/engine/site"
	"github.com/kanggu12/xcat-tower/internal/front/report"
	"github.com/kanggu12/xcat-tower/internal/front/tui"
	"github.com/kanggu12/xcat-tower/internal/front/words"
	"github.com/kanggu12/xcat-tower/internal/machine/config"
	"github.com/kanggu12/xcat-tower/internal/machine/inside"
	"github.com/kanggu12/xcat-tower/internal/version"
)

// The exit statuses. Scripts act on them, so none ever changes its meaning.
const (
	exitDone    = 0
	exitSome    = 1 // Part of it failed. For a command that shows something: there is something to look at.
	exitUsage   = 2 // The command line is wrong.
	exitRefused = 3 // It is not safe, or cannot be done here.
	exitUnknown = 4 // Something that has to be known could not be read.
	exitHeld    = 5 // Another process has what it needs.
	exitGoing   = 6 // It has begun, and goes on.
)

// app is one run of the program.
type app struct {
	out, err io.Writer
	lookup   func(string) (string, bool)                // The environment.
	open     func(*config.Files) (doctor.Source, error) // xCAT, once it is needed.
	settings string                                     // The folder of the settings.
	host     string
	// screen opens the screen. nil: there is no terminal to open it on.
	screen func(context.Context, doctor.Source, tui.Options) error

	args []string // What was typed.
	asks bool     // Somebody sits at a terminal, and can be asked.
	live int      // How wide the terminal is that lines can be written again on, or 0.

	json, ascii, demo bool
	theme             string        // Of the screen. "": as the terminal says.
	more              bool          // What is done now is only a part of the command.
	files             *config.Files // What the settings say, once they are read.
	began             bool          // A command's own code runs.
	exit              int
	toy               *demo.Cluster // The demo, once it was asked for.
}

// Execute runs the command line and returns the exit status.
func Execute(args []string, in io.Reader, out, errOut io.Writer) int {
	return execute(args, in, out, errOut, config.Dir)
}

// execute is Execute with the folder of the settings. Nobody but a test has them elsewhere.
func execute(args []string, in io.Reader, out, errOut io.Writer, settings string) int {
	if len(args) == 2 && args[0] == inside.Command { // This program has started itself, in an image.
		return inside.Main(args[1])
	}
	host, _ := os.Hostname()
	host, _, _ = strings.Cut(host, ".")
	a := &app{out: out, err: errOut, lookup: os.LookupEnv, host: host, settings: settings}
	if terminal(in) && terminal(out) {
		a.screen, a.asks = tui.Run, true
	}
	a.ascii = plain(a.lookup)
	if f, ok := out.(*os.File); ok && terminal(out) && os.Getenv("TERM") != "dumb" {
		if w, _, err := term.GetSize(f.Fd()); err == nil {
			a.live = w
		}
	}
	a.open = func(f *config.Files) (doctor.Source, error) {
		s, err := site.Open(f, os.Environ())
		if err != nil {
			return nil, err // Not s: a nil pointer in an interface is not nil.
		}
		return s, nil
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM, syscall.SIGHUP)
	defer stop()
	return a.run(ctx, args)
}

// terminal reports whether a stream is one.
func terminal(stream any) bool {
	f, ok := stream.(*os.File)
	return ok && term.IsTerminal(f.Fd())
}

// plain reports whether the signs could not be shown: the text console has no
// letters for them, and in a locale without UTF-8 each would be three others.
func plain(lookup func(string) (string, bool)) bool {
	if t, _ := lookup("TERM"); t == "linux" || t == "dumb" {
		return true
	}
	for _, k := range []string{"LC_ALL", "LC_CTYPE", "LANG"} {
		if v, _ := lookup(k); v != "" { // The first one that is set decides.
			v = strings.ToLower(v)
			return !strings.Contains(v, "utf-8") && !strings.Contains(v, "utf8")
		}
	}
	return true // The C locale.
}

// kept is an output that remembers the first thing that went wrong with it. A list
// that ends in the middle, on a full disk, must not look like a shorter one.
type kept struct {
	w   io.Writer
	err error
}

func (k *kept) Write(p []byte) (int, error) {
	n, err := k.w.Write(p)
	if err != nil && k.err == nil {
		k.err = err
	}
	return n, err
}

func (a *app) run(ctx context.Context, args []string) int {
	out := &kept{w: a.out}
	a.out = out
	exit := a.command(ctx, args)
	if out.err != nil {
		fmt.Fprintln(a.err, "xcat-tower: "+words.T("output.failed", out.err.Error()))
		return exitUnknown
	}
	return exit
}

// refusals are the reasons for which nothing is done, and trying again does not help.
var refusals = map[string]bool{
	reason.IsBuild: true, reason.NotDiskless: true, reason.OtherArch: true, reason.NotPlain: true, reason.NoFolder: true, reason.NoRoom: true,
	reason.Demo: true, reason.NotRoot: true, reason.NotOurs: true, reason.Finished: true, reason.NotCopied: true, reason.NotPacked: true, reason.NotAtWork: true, reason.NewerRecords: true,
	reason.OtherRmimage: true, reason.OtherDaemon: true, reason.BeingDeleted: true,
	reason.NotLoaded: true, reason.Rejected: true, reason.Unfinished: true, reason.NotFirst: true, reason.Count: true, reason.NotEnded: true,
	reason.HereSteps: true, reason.OneGo: true, reason.AtWork: true, reason.GoesBack: true, reason.GaveNone: true,
}

// strict has every group of commands refuse what is none of them. cobra shows the help and
// ends with 0, and a script would go on.
func (a *app) strict(c *cobra.Command) {
	for _, sub := range c.Commands() {
		a.strict(sub)
	}
	if !c.HasSubCommands() || c.Runnable() {
		return
	}
	var names []string
	for _, sub := range c.Commands() {
		names = append(names, sub.Name())
	}
	c.Args = cobra.ArbitraryArgs
	c.RunE = func(c *cobra.Command, args []string) error {
		a.began = false // It is about the command line.
		if len(args) > 0 {
			return errors.New(words.T("group.unknown", args[0], name(c), strings.Join(names, ", ")))
		}
		return errors.New(words.T("group.what", name(c), strings.Join(names, ", ")))
	}
}

func (a *app) command(ctx context.Context, args []string) int {
	root := a.root()
	root.InitDefaultCompletionCmd(args...) // Or cobra would add it after this.
	a.strict(root)
	root.SetArgs(args)
	a.args = args
	root.SetOut(a.out)
	root.SetErr(a.err)
	c, err := root.ExecuteContextC(ctx)
	if err == nil {
		return a.exit
	}
	// cobra's own errors have no type. All of them are about the command line, and
	// come before a command has begun.
	exit := exitUsage
	if a.began {
		exit = exitUnknown
		var r *reason.Reason
		if errors.As(err, &r) && refusals[r.Code] {
			exit = exitRefused
		}
		if r != nil && (r.Code == reason.Busy || r.Code == reason.Pruning || r.Code == reason.Taken) {
			exit = exitHeld
		}
	}
	if !a.began && !a.json { // The parser stops at a mistake, and what comes after that counts as well.
		until := slices.Index(args, "--")
		if until < 0 {
			until = len(args)
		}
		a.json = slices.Contains(args[:until], "--json")
	}
	if a.json {
		report.NewLines(a.out).Result(name(c), exit, nil, err)
		return exit
	}
	var bad *config.Invalid
	if errors.As(err, &bad) {
		report.Text{W: a.err}.Problems(bad.Problems)
		return exit
	}
	fmt.Fprintln(a.err, "xcat-tower: "+words.Why(err))
	return exit
}

// name is a command as it is typed: "config check".
func name(c *cobra.Command) string {
	return strings.TrimPrefix(strings.TrimPrefix(c.CommandPath(), "xcat-tower"), " ")
}

// introduced has the help of every command begin with what it does. cobra shows only the long
// text where there is one, and that goes on from the short one.
func introduced(c *cobra.Command) {
	if c.Long != "" {
		c.Long = c.Short + ".\n\n" + c.Long
	}
	for _, sub := range c.Commands() {
		introduced(sub)
	}
}

// nothing reports whether an argument names nothing.
func nothing(arg string) bool { return strings.Trim(arg, ", \t\r\n") == "" }

func (a *app) root() *cobra.Command {
	root := &cobra.Command{
		Use:           "xcat-tower",
		Short:         "Keep every build of an xCAT diskless image, roll builds out a few nodes at a time, and roll them back",
		SilenceUsage:  true,
		SilenceErrors: true,
		Version:       version.String(),
		Args:          cobra.NoArgs,
		PersistentPreRunE: func(c *cobra.Command, args []string) error {
			// A script whose variable is empty has not asked for all nodes. The shell completes an
			// empty word all the same.
			var first []string
			if f := c.Flags().Lookup("canary-nodes"); f != nil {
				first = f.Value.(pflag.SliceValue).GetSlice()
			}
			if !strings.HasPrefix(c.Name(), cobra.ShellCompRequestCmd) && slices.ContainsFunc(slices.Concat(args, first), nothing) {
				return errors.New(words.T("args.empty"))
			}
			a.began = true
			return nil
		},
		RunE: func(c *cobra.Command, _ []string) error {
			if a.json {
				a.began = false
				return errors.New(words.T("json.nocommand"))
			}
			if a.screen == nil { // Its output goes to a file or another program.
				return c.Help()
			}
			src, err := a.source()
			if err != nil {
				return err
			}
			return a.screen(c.Context(), src, tui.Options{Host: a.host, ASCII: a.ascii, Theme: a.theme, Desk: a.desk(c.Context(), src)})
		},
	}
	root.SetVersionTemplate("xcat-tower {{.Version}}\n")
	root.PersistentFlags().BoolVar(&a.json, "json", false, "one JSON object per line, the result last")
	root.PersistentFlags().BoolVar(&a.ascii, "ascii", a.ascii, "use ASCII characters only")
	root.PersistentFlags().BoolVar(&a.demo, "demo", false, "try it on a made-up cluster")
	// These do not ask. Whoever writes a script says --yes to every command that changes
	// something, and need not know which ones would have asked.
	plain := []*cobra.Command{a.build(), a.commit(), a.imports(), a.pause(), a.resume(), a.abort()}
	for _, c := range plain {
		c.Flags().BoolP("yes", "y", false, "it does not ask")
		if err := c.Flags().MarkHidden("yes"); err != nil {
			panic(err) // The flag was made one line above.
		}
	}
	root.AddCommand(plain...)
	root.AddCommand(a.status(), a.nodes(), a.node(), a.images(), a.image(), a.watch(), a.diagnose(), a.doctor(), a.config(),
		a.prune(), a.history(), a.diff(), a.assign(), a.deploy(), a.retry(), a.rollback(), a.power(), a.ready(), a.recover(),
		a.locks(), a.profile(), a.tasks(), a.attach(), a.audit(), a.work())
	introduced(root)
	return root
}

// source reads the settings and opens what they are about.
func (a *app) source() (doctor.Source, error) {
	if a.demo {
		// A picture of the demo must not show the name of the machine it was made on,
		// nor its settings.
		a.host = "mn01"
		if a.toy == nil {
			a.toy = demo.New(time.Now(), 200)
		}
		return a.toy, nil
	}
	files, err := config.Read(a.settings)
	if err != nil {
		return nil, err
	}
	a.files = files
	a.ascii, a.theme = a.ascii || files.Screen.ASCII, files.Screen.Theme
	return a.open(files)
}

// text writes for people.
func (a *app) text() report.Text { return report.Text{W: a.out, Host: a.host, ASCII: a.ascii} }
