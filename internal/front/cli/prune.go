//go:build linux

package cli

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/kanggu12/xcat-tower/internal/core/nodes"
	"github.com/kanggu12/xcat-tower/internal/core/reason"
	"github.com/kanggu12/xcat-tower/internal/core/settings"
	"github.com/kanggu12/xcat-tower/internal/core/task"
	"github.com/kanggu12/xcat-tower/internal/engine/prune"
	"github.com/kanggu12/xcat-tower/internal/engine/site"
	"github.com/kanggu12/xcat-tower/internal/engine/work"
	"github.com/kanggu12/xcat-tower/internal/front/report"
	"github.com/kanggu12/xcat-tower/internal/front/words"
	"github.com/kanggu12/xcat-tower/internal/machine/inuse"
	"github.com/kanggu12/xcat-tower/internal/machine/store"
)

// pruner deletes images with the settings and the programs of a site.
func (a *app) pruner(s *site.Site, records *store.Store, id string, out io.Writer) *prune.Pruner {
	host, _ := os.Hostname() // All of it: xCAT has the domain in the names of its files, too.
	p := &prune.Pruner{Machine: s, Store: records, Settings: s.Files.Settings, Host: host, Task: id, Out: out, Now: time.Now, Users: inuse.By, Stay: []string{s.Root}}
	if dir := s.Files.State.Dir; dir != "" {
		p.Stay = append(p.Stay, dir)
	}
	return p
}

func (a *app) prune() *cobra.Command {
	var without string
	var stale, back, yes, all, detach, dry bool
	c := &cobra.Command{
		Use:   "prune [OSIMAGE...]",
		Short: "Delete images that no node needs",
		Long: `Without a name, this deletes images that were made with xcat-tower, that no node is assigned,
boots or runs, and that are not among the newest of their osimage. An image that is named is
deleted when no node needs it, whoever made it.

The list is shown first. Nothing is deleted while it is not known what every node runs.
--without leaves out nodes that do not answer.`,
		RunE: func(c *cobra.Command, args []string) error {
			if !dry && !yes && (a.json || !a.asks) {
				a.began = false
				return errors.New(words.T("prune.terminal"))
			}
			if a.demo && dry {
				r, err := a.toys()
				if err != nil {
					return err
				}
				silent := map[string]bool{}
				if without != "" {
					some, err := a.toy.Range(c.Context(), without)
					if err != nil {
						return err
					}
					for _, n := range some {
						silent[n] = true
					}
				}
				found, err := r.Prune(c.Context(), args, settings.Default().Prune.Keep, silent)
				if err != nil {
					return err
				}
				if len(args) > 0 && slices.ContainsFunc(found.Images, func(i *prune.Item) bool { return i.Why != nil }) {
					a.exit = exitRefused
				}
				a.spareable(found, all)
				if a.json {
					report.NewLines(a.out).Done(name(c), a.exit, "", false, nil)
				}
				return nil
			}
			q, err := a.request(c, task.Prune, "", dry)
			if err != nil {
				return err
			}
			if at, err := q.records.Pruning(); err != nil {
				return err
			} else if at && !dry {
				return reason.New(reason.Pruning, "")
			}
			o := prune.Order{Stale: stale, NoWay: back}
			if without != "" {
				silent, err := q.s.Range(c.Context(), without)
				if err != nil {
					return err
				}
				if len(silent) == 0 {
					a.began = false
					return errors.New(words.T("nodes.norange", without))
				}
				o.Without = map[string]bool{}
				for _, n := range silent {
					o.Without[n] = true
				}
			}
			slices.SortFunc(args, nodes.Compare)
			found, err := a.pruner(q.s, q.records, "", nil).Plan(c.Context(), slices.Compact(args), o)
			if err != nil {
				return err
			}
			refused := false
			for _, i := range found.Images {
				if i.Why == nil {
					i.By = q.plan.By
					o.Images = append(o.Images, i)
				} else if i.Named || i.Rest {
					refused = true
				}
			}
			a.spareable(found, all)
			switch {
			case refused && len(args) > 0 && (dry || len(o.Images) == 0):
				a.exit = exitRefused
			case refused: // Without names it is about one that is half gone, and cannot go on.
				a.exit = exitSome
			}
			if dry || len(o.Images) == 0 {
				if a.json {
					report.NewLines(a.out).Done(name(c), a.exit, "", false, nil)
				}
				return nil
			}
			if !yes && a.ask(c.Context(), words.T("prune.ask")) != "yes" {
				fmt.Fprintln(a.out, words.T("prune.no"))
				a.exit = exitDone
				return nil
			}
			return a.spare(q, o, detach)
		},
	}
	c.Flags().StringVar(&without, "without", "", "nodes that need not answer, as a `noderange`")
	c.Flags().BoolVar(&stale, "ignore-stale-boot-files", false, "ignore boot files of nodes that are no longer in xCAT")
	c.Flags().BoolVar(&back, "no-way-back", false, "also delete images that a rollback would need")
	c.Flags().BoolVarP(&yes, "yes", "y", false, "do not ask")
	c.Flags().BoolVar(&all, "all", false, "also list the images that are kept, and why")
	c.Flags().BoolVar(&detach, "detach", false, "return once the task has started")
	c.Flags().BoolVar(&dry, "dry-run", false, "show what would be deleted, and do nothing")
	return c
}

// spareable shows what would be deleted, and what stays.
func (a *app) spareable(p *prune.Plan, all bool) {
	if a.json {
		report.NewLines(a.out).Spare(p)
		return
	}
	a.text().Spare(p, all, time.Now())
}

// ask asks something and returns what was typed, or "" when nobody answers any more.
func (a *app) ask(ctx context.Context, what string) string {
	fmt.Fprint(a.out, what)
	said := make(chan string, 1)
	go func() {
		line, err := bufio.NewReader(os.Stdin).ReadString('\n')
		if err != nil { // Ctrl-D, or half a line.
			fmt.Fprintln(a.out)
			line = ""
		}
		said <- strings.TrimSpace(line)
	}()
	select {
	case word := <-said:
		if ctx.Err() != nil {
			return ""
		}
		return word
	case <-ctx.Done():
		fmt.Fprintln(a.out)
		return ""
	}
}

// spare has a process of its own delete what was shown.
func (a *app) spare(q *request, o prune.Order, detach bool) error {
	files := map[string][]byte{}
	for name, v := range map[string]any{settingsFile: q.s.Files.Settings, orderFile: o} {
		text, err := json.Marshal(v)
		if err != nil {
			return err
		}
		files[name] = text
	}
	q.detach = detach
	for _, i := range o.Images {
		q.plan.Images = append(q.plan.Images, i.Name)
	}
	// The room on each disk that they are on.
	type room struct {
		disk   uint64
		at     string
		before int64
	}
	var rooms []room
	for _, i := range o.Images {
		at := filepath.Dir(i.Folder)
		if i.Ino == 0 || slices.ContainsFunc(rooms, func(r room) bool { return r.disk == i.Dev }) {
			continue
		}
		if n, err := q.s.Free(at); err == nil {
			rooms = append(rooms, room{i.Dev, at, n})
		}
	}
	exit := a.exit
	if err := a.launch(q, files); err != nil {
		return err
	}
	if a.exit == exitDone {
		a.exit = exit // One that was named has stayed.
	}
	for _, r := range rooms {
		if after, err := q.s.Free(r.at); err == nil && !a.json && !detach && a.exit != exitGoing {
			line := words.T("prune.room", words.Size(after), words.Size(r.before))
			if len(rooms) > 1 {
				line = r.at + ": " + line
			}
			fmt.Fprintln(a.out, "  "+line)
		}
	}
	return nil
}

// spared works at a task that deletes images.
func (a *app) spared(ctx context.Context, s *site.Site, records *store.Store, r *store.Record, k *store.Task) error {
	var o prune.Order
	text, err := records.File(k.ID, orderFile)
	if err != nil {
		return err
	}
	if err := json.Unmarshal(text, &o); err != nil {
		return err
	}
	var steps []work.Step
	lock, err := records.Sole()
	switch {
	case errors.Is(err, store.ErrHeld):
		steps = []work.Step{{Name: o.Images[0].Name, Do: func(context.Context, func(string) error) error { return reason.New(reason.Pruning, "") }}}
	case err != nil:
		return err
	default:
		defer lock.Release() // Not before all of them are done.
		steps = a.pruner(s, records, k.ID, a.out).Steps(o)
	}
	return work.Run(ctx, r, steps)
}
