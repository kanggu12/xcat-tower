// Package cli is the command line of xcat-tower.
package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/spf13/cobra"

	"github.com/kanggu12/xcat-tower/internal/engine/demo"
	"github.com/kanggu12/xcat-tower/internal/engine/look"
	"github.com/kanggu12/xcat-tower/internal/front/i18n"
	"github.com/kanggu12/xcat-tower/internal/front/report"
	"github.com/kanggu12/xcat-tower/internal/machine/run"
	"github.com/kanggu12/xcat-tower/internal/machine/xcat"
	"github.com/kanggu12/xcat-tower/internal/version"
)

// The exit statuses. Scripts act on them, so none ever changes its meaning.
const (
	exitDone    = 0
	exitSome    = 1 // Part of it failed. For a command that shows something: there is something to look at.
	exitUsage   = 2 // The command line is wrong.
	exitUnknown = 4 // Something that has to be known could not be read.
)

// app is one run of the program.
type app struct {
	out, err io.Writer
	lookup   func(string) (string, bool) // The environment.
	source   func() (look.Source, error) // xCAT, once it is needed.
	host     string

	json, ascii, demo bool
	lang              string
	exit              int
}

// Execute runs the command line and returns the exit status.
func Execute(args []string, _ io.Reader, out, errOut io.Writer) int {
	host, _ := os.Hostname()
	host, _, _ = strings.Cut(host, ".")
	a := &app{out: out, err: errOut, lookup: os.LookupEnv, host: host}
	a.source = func() (look.Source, error) { return installed(a.lookup) }
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM, syscall.SIGHUP)
	defer stop()
	return a.run(ctx, args)
}

// installed finds xCAT on this machine.
func installed(lookup func(string) (string, bool)) (look.Source, error) {
	root, ok := lookup("XCATROOT")
	if !ok || root == "" {
		root = "/opt/xcat"
	}
	if _, err := os.Stat(root + "/bin/lsdef"); err != nil {
		return nil, errors.New(i18n.T("error.no-xcat", root))
	}
	return &xcat.XCAT{Root: root, Run: run.Local{}, Env: xcat.Environ(root, os.Environ())}, nil
}

// usageError is a mistake in how the program was called.
type usageError struct{ error }

func (a *app) run(ctx context.Context, args []string) int {
	i18n.Set(i18n.Detect(a.lookup))
	root := a.root()
	root.SetArgs(args)
	root.SetOut(a.out)
	root.SetErr(a.err)
	c, err := root.ExecuteContextC(ctx)
	if err == nil {
		return a.exit
	}
	exit := exitUnknown
	// cobra's own errors have no type. All of them are about the command line, and
	// come before a command has begun.
	if wrong := (usageError{}); errors.As(err, &wrong) || !a.began(c) {
		exit = exitUsage
	}
	if a.json {
		report.NewLines(a.out).Result(c.Name(), exit, nil, err)
		return exit
	}
	fmt.Fprintln(a.err, "xcat-tower: "+i18n.Why(err))
	return exit
}

// began reports whether a command's own code ran.
func (a *app) began(c *cobra.Command) bool { return c.Annotations["began"] != "" }

func (a *app) root() *cobra.Command {
	root := &cobra.Command{
		Use:           "xcat-tower",
		Short:         "Keep every build of an xCAT diskless image, roll one out a few nodes at a time, and take it back",
		SilenceUsage:  true,
		SilenceErrors: true,
		Version:       version.String(),
		Args:          cobra.NoArgs,
		PersistentPreRunE: func(c *cobra.Command, _ []string) error {
			c.Annotations = map[string]string{"began": "yes"}
			switch a.lang {
			case "":
			case "en", "ko":
				i18n.Set(i18n.Lang(a.lang))
			default:
				return usageError{fmt.Errorf("--lang %s: en or ko", a.lang)}
			}
			return nil
		},
		RunE: func(c *cobra.Command, _ []string) error { return c.Help() },
	}
	root.SetVersionTemplate("xcat-tower {{.Version}}\n")
	root.PersistentFlags().BoolVar(&a.json, "json", false, "one JSON object to a line, the last one with the result")
	root.PersistentFlags().BoolVar(&a.ascii, "ascii", false, "signs that every terminal can draw")
	root.PersistentFlags().BoolVar(&a.demo, "demo", false, "a cluster that does not exist, to look around in")
	root.PersistentFlags().StringVar(&a.lang, "lang", "", "en or ko (default: the locale's)")
	root.AddCommand(
		a.show("status [NODERANGE]", "What needs a look, and which images the nodes are assigned", report.Text.Status, report.Lines.Assigned),
		a.show("nodes [NODERANGE]", "What each node runs and what it is assigned", report.Text.Nodes, report.Lines.Nodes),
	)
	return root
}

// show makes a command that reads the cluster and changes nothing.
func (a *app) show(use, short string, text func(report.Text, *look.View), lines func(report.Lines, *look.View)) *cobra.Command {
	return &cobra.Command{Use: use, Short: short, Args: cobra.MaximumNArgs(1), RunE: func(c *cobra.Command, args []string) error {
		src, err := a.source()
		if a.demo {
			// A picture of the demo must not show the name of the machine it was made on.
			src, err, a.host = demo.New(time.Now(), 200), nil, "mn01"
		}
		if err != nil {
			return err
		}
		v, err := look.Look(c.Context(), src, strings.Join(args, ""))
		if err != nil {
			return err
		}
		a.exit = verdict(v)
		if a.json {
			l := report.NewLines(a.out)
			lines(l, v)
			l.Result(c.Name(), a.exit, v, nil)
			return nil
		}
		text(report.Text{W: a.out, Host: a.host, ASCII: a.ascii}, v)
		return nil
	}}
}
