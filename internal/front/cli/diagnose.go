//go:build linux

package cli

import (
	"context"
	"errors"

	"github.com/spf13/cobra"

	"github.com/kanggu12/xcat-tower/internal/engine/diagnose"
	"github.com/kanggu12/xcat-tower/internal/engine/look"
	"github.com/kanggu12/xcat-tower/internal/front/report"
	"github.com/kanggu12/xcat-tower/internal/front/words"
)

func (a *app) diagnose() *cobra.Command {
	return &cobra.Command{
		Use: "diagnose NODERANGE", Args: cobra.ExactArgs(1),
		Short: "Find out why nodes do not come up: how far they got, and what went wrong",
		Long: `This reads the logs of DHCP, TFTP and the web server, what xCAT was told, and the consoles of
the nodes. Nodes that answer are asked for failed services and for the steps of their profile.
Nothing is changed.`,
		RunE: func(c *cobra.Command, args []string) error {
			v, found, err := a.examine(c.Context(), args[0])
			if err != nil {
				return err
			}
			if len(found) == 0 {
				a.began = false
				return errors.New(words.T("nodes.norange", args[0]))
			}
			for _, f := range found {
				if len(f.Causes) > 0 {
					a.exit = exitSome
				}
			}
			if a.json {
				l := report.NewLines(a.out)
				l.Diagnosis(v, found)
				l.Result(name(c), a.exit, v, nil)
				return nil
			}
			a.text().Diagnosis(v, found)
			return nil
		},
	}
}

// examine diagnoses the nodes of a noderange.
func (a *app) examine(ctx context.Context, noderange string) (*look.View, []diagnose.Finding, error) {
	if a.demo {
		r, err := a.toys()
		if err != nil {
			return nil, nil, err
		}
		return r.Diagnose(ctx, noderange)
	}
	s, records, err := a.here(ctx, true)
	if err != nil {
		return nil, nil, err
	}
	rules, err := s.Files.Rules()
	if err != nil {
		return nil, nil, err
	}
	d := diagnose.Doctor{On: s, Records: records, Set: s.Files.Settings, Rules: rules, Now: s.Clock}
	return d.Look(ctx, noderange)
}
