package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"slices"
	"time"

	"github.com/spf13/cobra"

	"github.com/kanggu12/xcat-tower/internal/core/fact"
	"github.com/kanggu12/xcat-tower/internal/core/reason"
	"github.com/kanggu12/xcat-tower/internal/core/settings"
	"github.com/kanggu12/xcat-tower/internal/engine/doctor"
	"github.com/kanggu12/xcat-tower/internal/engine/look"
	"github.com/kanggu12/xcat-tower/internal/engine/ready"
	"github.com/kanggu12/xcat-tower/internal/front/report"
	"github.com/kanggu12/xcat-tower/internal/front/words"
	"github.com/kanggu12/xcat-tower/internal/machine/config"
)

// The commands in this file read and change nothing.

func (a *app) status() *cobra.Command {
	return &cobra.Command{
		Use: "status [NODERANGE]", Args: cobra.MaximumNArgs(1),
		Short: "Show problems, and which images the nodes are assigned",
		RunE: func(c *cobra.Command, args []string) error {
			return a.view(c, look.Options{Range: first(args)}, report.Text.Status, report.Lines.Assigned)
		},
	}
}

func (a *app) nodes() *cobra.Command {
	return &cobra.Command{
		Use: "nodes [NODERANGE]", Args: cobra.MaximumNArgs(1),
		Short: "Show what each node runs and what it is assigned",
		RunE: func(c *cobra.Command, args []string) error {
			return a.view(c, look.Options{Range: first(args)}, report.Text.Nodes, report.Lines.Nodes)
		},
	}
}

func (a *app) node() *cobra.Command {
	return &cobra.Command{
		Use: "node NODERANGE", Args: cobra.ExactArgs(1),
		Short: "Show everything about a node, including its power",
		RunE: func(c *cobra.Command, args []string) error {
			return a.view(c, look.Options{Range: args[0], Power: true}, report.Text.Node, report.Lines.Nodes)
		},
	}
}

func (a *app) images() *cobra.Command {
	return &cobra.Command{
		Use: "images", Args: cobra.NoArgs,
		Short: "List the osimages, and how many nodes have each",
		RunE: func(c *cobra.Command, _ []string) error {
			return a.view(c, look.Options{Packed: true}, report.Text.Images, report.Lines.Images, report.Sorted)
		},
	}
}

func (a *app) image() *cobra.Command {
	return &cobra.Command{
		Use: "show OSIMAGE", Args: cobra.ExactArgs(1),
		Short: "Show everything about an osimage, including its nodes",
		RunE: func(c *cobra.Command, args []string) error {
			src, err := a.source()
			if err != nil {
				return err
			}
			v, err := look.Look(c.Context(), src, look.Options{Packed: true})
			if err != nil {
				return err
			}
			i, ok := v.Images[args[0]]
			if !ok {
				return reason.New(reason.Undefined, args[0])
			}
			// What other images and nodes are like is not the question here.
			v.Nodes = slices.DeleteFunc(v.Nodes, func(n look.Node) bool {
				return n.Assigned != i.Name && n.Runs != i.Name
			})
			a.exit = images(v, i)
			if a.json {
				l := report.NewLines(a.out)
				l.Image(v, i)
				l.Result(name(c), a.exit, v, nil)
				return nil
			}
			a.text().Image(v, i)
			return nil
		},
	}
}

// view reads the cluster and shows it. shown is the images it is about, if it is.
func (a *app) view(c *cobra.Command, o look.Options, text func(report.Text, *look.View), lines func(report.Lines, *look.View),
	shown ...func(*look.View) []look.Image) error {
	src, err := a.source()
	if err != nil {
		return err
	}
	v, err := look.Look(c.Context(), src, o)
	if err != nil {
		return err
	}
	a.exit = verdict(v)
	for _, of := range shown {
		a.exit = images(v, of(v)...)
	}
	if a.json {
		l := report.NewLines(a.out)
		lines(l, v)
		l.Result(name(c), a.exit, v, nil)
		return nil
	}
	t := a.text()
	t.Range = o.Range
	text(t, v)
	return nil
}

func (a *app) doctor() *cobra.Command {
	return &cobra.Command{
		Use: "doctor", Args: cobra.NoArgs,
		Short: "Check that everything xcat-tower needs is there and answers",
		RunE: func(c *cobra.Command, _ []string) error {
			src, err := a.source()
			if err != nil {
				return err
			}
			all := doctor.Run(c.Context(), src)
			for _, check := range all {
				switch {
				case !check.OK.Known():
					a.exit = exitUnknown
				case fact.Is(check.OK, false) && a.exit == exitDone:
					a.exit = exitSome
				}
			}
			if a.json {
				l := report.NewLines(a.out)
				l.Doctor(all)
				l.Result(name(c), a.exit, nil, nil)
				return nil
			}
			a.text().Doctor(all)
			return nil
		},
	}
}

func (a *app) config() *cobra.Command {
	group := &cobra.Command{Use: "config", Short: "Check or show the settings"}
	group.AddCommand(&cobra.Command{
		Use: "check [FOLDER]", Args: cobra.MaximumNArgs(1),
		Short: "Check the settings, and name every mistake with its line",
		RunE: func(c *cobra.Command, args []string) error {
			dir := a.settings
			if len(args) > 0 {
				dir = args[0]
				// Without a folder in /etc everything is as it comes. One that was typed is
				// meant to be there.
				if info, err := os.Stat(dir); err != nil || !info.IsDir() {
					a.began = false // A mistake on the command line.
					return fmt.Errorf("%s: %s", dir, words.T("config.nofolder"))
				}
			}
			files, err := config.Read(dir)
			if err == nil { // What lines on consoles mean is in a file of its own.
				_, err = files.Rules()
			}
			var bad *config.Invalid
			if err != nil && !errors.As(err, &bad) {
				return err
			}
			if bad != nil {
				a.exit = exitSome
			}
			if a.json {
				l := report.NewLines(a.out)
				if bad != nil {
					for _, p := range bad.Problems {
						l.Problem(p)
					}
				}
				l.Result(name(c), a.exit, nil, nil)
				return nil
			}
			if bad != nil {
				a.text().Problems(bad.Problems)
				return nil
			}
			a.text().Fine(dir, files.Names)
			return nil
		},
	}, &cobra.Command{
		Use: "show [NODE]", Args: cobra.MaximumNArgs(1),
		Short: "Show every setting in effect, and where it is set",
		RunE: func(c *cobra.Command, args []string) error {
			files, err := config.Read(a.settings)
			if err != nil {
				return err
			}
			items := files.Flat()
			if len(args) > 0 {
				if items, err = a.of(c.Context(), args[0]); err != nil {
					return err
				}
			}
			if a.json {
				l := report.NewLines(a.out)
				for _, i := range items {
					l.Setting(i.Path, i.Value, files.Where(i.Path))
				}
				l.Result(name(c), a.exit, nil, nil)
				return nil
			}
			a.text().Settings(items, files.Where)
			return nil
		},
	})
	return group
}

// profile is about the kinds of nodes that the settings have.
func (a *app) profile() *cobra.Command {
	group := &cobra.Command{Use: "profile", Short: "Work with the settings for a kind of node"}
	spread := 30 * time.Second
	c := &cobra.Command{
		Use: "export NAME", Args: cobra.ExactArgs(1),
		Short: "Write a script with which nodes run the steps of a profile themselves",
		Long: `The script is for xCAT's postbootscripts, so that nodes get ready however they are rebooted.
It does the same with these steps as a rollout does, and the two keep out of each other's way.`,
		Example: `  xcat-tower profile export compute > /install/postscripts/ready-compute
  chmod 755 /install/postscripts/ready-compute
  chdef -t osimage -o rocky9-compute -p postbootscripts=ready-compute`,
		RunE: func(c *cobra.Command, args []string) error {
			files, err := config.Read(a.settings)
			if err != nil {
				return err
			}
			p, ok := files.Profile[args[0]]
			switch {
			case !ok:
				a.began = false
				return errors.New(words.T("profile.none", args[0]))
			case len(p.Steps) == 0:
				a.began = false
				return errors.New(words.T("profile.bare", args[0]))
			case spread < 0:
				a.began = false
				return errors.New(words.T("profile.spread"))
			}
			text, err := ready.Export(args[0], p.Steps, files.Step, func(step string) ([]byte, error) { return os.ReadFile(files.Step[step].Script) }, spread)
			if err != nil {
				return err
			}
			if a.json {
				l := report.NewLines(a.out)
				l.Script(args[0], text)
				l.Result(name(c), a.exit, nil, nil)
				return nil
			}
			_, err = io.WriteString(a.out, text)
			return err
		},
	}
	c.Flags().DurationVar(&spread, "spread", spread, "the time over which nodes that boot together spread their start")
	group.AddCommand(c)
	return group
}

// of lists the settings that hold for one node.
func (a *app) of(ctx context.Context, node string) ([]settings.Item, error) {
	src, err := a.source()
	if err != nil {
		return nil, err
	}
	names, err := src.Range(ctx, node)
	if err != nil {
		return nil, err
	}
	if len(names) != 1 {
		return nil, reason.New(reason.OneNode, node)
	}
	s, ok := src.(interface {
		Profile(ctx context.Context, node string) (string, error)
	})
	if !ok { // The demo has no settings of its own.
		return settings.Default().Flat(), nil
	}
	profile, err := s.Profile(ctx, names[0])
	if err != nil {
		return nil, err
	}
	return a.files.Of(profile).Flat(), nil
}

func first(args []string) string {
	if len(args) == 0 {
		return ""
	}
	return args[0]
}
