package cli

import (
	"context"
	"errors"
	"fmt"
	"os"
	"slices"

	"github.com/spf13/cobra"

	"github.com/kanggu12/xcat-tower/internal/core/fact"
	"github.com/kanggu12/xcat-tower/internal/core/reason"
	"github.com/kanggu12/xcat-tower/internal/core/settings"
	"github.com/kanggu12/xcat-tower/internal/engine/doctor"
	"github.com/kanggu12/xcat-tower/internal/engine/look"
	"github.com/kanggu12/xcat-tower/internal/front/report"
	"github.com/kanggu12/xcat-tower/internal/front/words"
	"github.com/kanggu12/xcat-tower/internal/machine/config"
)

// The commands in this file read and change nothing.

func (a *app) status() *cobra.Command {
	return &cobra.Command{
		Use: "status [NODERANGE]", Args: cobra.MaximumNArgs(1),
		Short: "What needs a look, and which images the nodes are assigned",
		RunE: func(c *cobra.Command, args []string) error {
			return a.view(c, look.Options{Range: first(args)}, report.Text.Status, report.Lines.Assigned)
		},
	}
}

func (a *app) nodes() *cobra.Command {
	return &cobra.Command{
		Use: "nodes [NODERANGE]", Args: cobra.MaximumNArgs(1),
		Short: "What each node runs and what it is assigned",
		RunE: func(c *cobra.Command, args []string) error {
			return a.view(c, look.Options{Range: first(args)}, report.Text.Nodes, report.Lines.Nodes)
		},
	}
}

func (a *app) node() *cobra.Command {
	return &cobra.Command{
		Use: "node NODERANGE", Args: cobra.ExactArgs(1),
		Short: "Everything about a node, with its power",
		RunE: func(c *cobra.Command, args []string) error {
			return a.view(c, look.Options{Range: args[0], Power: true}, report.Text.Node, report.Lines.Nodes)
		},
	}
}

func (a *app) images() *cobra.Command {
	return &cobra.Command{
		Use: "images", Args: cobra.NoArgs,
		Short: "Every osimage, and how many nodes have it",
		RunE: func(c *cobra.Command, _ []string) error {
			return a.view(c, look.Options{Packed: true}, report.Text.Images, report.Lines.Images, report.Sorted)
		},
	}
}

func (a *app) image() *cobra.Command {
	return &cobra.Command{
		Use: "show OSIMAGE", Args: cobra.ExactArgs(1),
		Short: "Everything about an osimage, with its nodes",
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
	group := &cobra.Command{Use: "config", Short: "The settings: whether they are right, and what holds"}
	group.AddCommand(&cobra.Command{
		Use: "check [FOLDER]", Args: cobra.MaximumNArgs(1),
		Short: "Read the settings and name every mistake with its line",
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
		Short: "Every setting that holds, and where it is written",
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
