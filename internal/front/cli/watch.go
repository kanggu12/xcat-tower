//go:build linux

package cli

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/spf13/cobra"

	"github.com/kanggu12/xcat-tower/internal/core/watch"
	"github.com/kanggu12/xcat-tower/internal/engine/hook"
	"github.com/kanggu12/xcat-tower/internal/engine/site"
	"github.com/kanggu12/xcat-tower/internal/engine/survey"
	"github.com/kanggu12/xcat-tower/internal/front/report"
	"github.com/kanggu12/xcat-tower/internal/front/words"
	"github.com/kanggu12/xcat-tower/internal/machine/store"
)

func (a *app) watch() *cobra.Command {
	var once bool
	var every time.Duration
	c := &cobra.Command{
		Use: "watch", Args: cobra.NoArgs,
		Short: "Tell what needs a look when it begins, and when it is over",
		RunE: func(c *cobra.Command, _ []string) error {
			if every < time.Second {
				a.began = false
				return errors.New(words.T("watch.every"))
			}
			s, records, err := a.here(c.Context(), false)
			if err != nil {
				return err
			}
			if once {
				return a.survey(c, s, records)
			}
			var shown watch.Memory // Who sits here is shown a change at once.
			for first := true; ; first = false {
				seen, err := a.look(c.Context(), s, records, func(seen *survey.Seen, _ watch.Memory, _ watch.Change) {
					next, change := shown.Next(seen.Found, seen.Unsure, seen.At, 0)
					shown = next.Told(change)
					switch {
					case a.json && first:
						report.NewLines(a.out).Found(next.Found, "", seen.At)
					case a.json:
						report.NewLines(a.out).Found(change.New, "new", seen.At)
						report.NewLines(a.out).Found(change.Gone, "gone", seen.At)
					case first:
						a.text().Survey(seen, next.Found)
					default:
						a.text().Change(change, seen.At)
					}
				})
				if c.Context().Err() != nil {
					break
				}
				if seen == nil {
					return err
				}
				if err != nil { // The next look may do better.
					fmt.Fprintln(a.err, "xcat-tower: "+words.Why(err))
				}
				select {
				case <-c.Context().Done():
				case <-time.After(every):
				}
				if c.Context().Err() != nil {
					break
				}
			}
			if a.json {
				report.NewLines(a.out).Result(name(c), a.exit, nil, nil)
			}
			return nil
		},
	}
	c.Flags().BoolVar(&once, "once", false, "look once, for a timer")
	c.Flags().DurationVar(&every, "every", time.Minute, "how long to wait between two looks")
	return c
}

// survey looks once.
func (a *app) survey(c *cobra.Command, s *site.Site, records *store.Store) error {
	var counts map[string]int
	seen, err := a.look(c.Context(), s, records, func(seen *survey.Seen, m watch.Memory, change watch.Change) {
		var all []watch.Finding // What is over is not to be looked at any more.
		for _, f := range m.Found {
			if !f.Over {
				all = append(all, f)
			}
		}
		counts = map[string]int{"all": len(all), "new": len(change.New), "gone": len(change.Gone)}
		if a.json {
			report.NewLines(a.out).Found(all, "", seen.At)
		} else {
			a.text().Survey(seen, all)
		}
		switch {
		case seen.Err != nil:
			a.exit = exitUnknown
		case len(all) > 0:
			a.exit = max(verdict(seen.View), exitSome)
		default:
			a.exit = verdict(seen.View)
		}
	})
	if err != nil {
		return err
	}
	if a.json {
		report.NewLines(a.out).Watched(name(c), a.exit, seen.View, counts, seen.Err)
	}
	return nil
}

// look looks once, shows it, and tells the hooks and Prometheus. Only what a hook has taken
// is told: the next look tells the rest again.
func (a *app) look(ctx context.Context, s *site.Site, records *store.Store, show func(*survey.Seen, watch.Memory, watch.Change)) (*survey.Seen, error) {
	alone, err := records.Watching(ctx)
	if err != nil {
		return nil, err
	}
	defer alone.Release()
	before, err := records.Memory()
	if err != nil {
		return nil, err
	}
	seen, err := survey.Look(ctx, s, records, *s.Files.Scheduler.Resume, time.Now)
	if err != nil {
		return nil, err
	}
	next, change := before.Next(seen.Found, seen.Unsure, seen.At, s.Files.Watch.After.Duration)
	show(seen, next, change)
	var failed []error
	if file := s.Files.Watch.Prometheus; file != "" {
		failed = append(failed, publish(file, seen.Metrics()))
	}
	hooks := hook.Set(s.Files.Hook, hook.WatchChanged, "watch")
	if !change.Empty() && len(hooks) > 0 {
		call := hook.Call{On: hook.WatchChanged, Host: a.host, New: watch.Groups(change.New), Gone: watch.Groups(change.Gone)}
		call.ID = id(call)
		heard := true
		err := hook.Run(ctx, s.Run, s.Env, hooks, call, nil, func(says string) error {
			heard = false
			fmt.Fprintln(a.err, "xcat-tower: "+words.T("roll.hook", hook.WatchChanged, says))
			return nil
		})
		if err != nil || !heard {
			return seen, errors.Join(append(failed, err, records.Remember(next))...)
		}
	}
	return seen, errors.Join(append(failed, records.Remember(next.Told(change)))...)
}

// id is the same when the same is told again, and at no other time: it is made of what
// is told, which has the time in it at which that began.
func id(c hook.Call) string {
	text, _ := json.Marshal(c)
	return fmt.Sprintf("watch:%x", sha256.Sum256(text))[:22]
}

// publish puts a file in place that another program reads. It never sees half of it.
func publish(path, text string) (err error) {
	f, err := os.CreateTemp(filepath.Dir(path), "."+filepath.Base(path)+"-*")
	if err != nil {
		return err
	}
	defer func() {
		if err != nil {
			_ = os.Remove(f.Name())
		}
	}()
	_, err = f.WriteString(text)
	if err = errors.Join(err, f.Chmod(0o644), f.Close()); err != nil { // node_exporter is not root.
		return err
	}
	return os.Rename(f.Name(), path)
}
