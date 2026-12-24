// Package hook runs the commands that a site has set for certain times.
package hook

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"slices"
	"strings"

	"github.com/kanggu12/xcat-tower/internal/core/reason"
	"github.com/kanggu12/xcat-tower/internal/core/settings"
	"github.com/kanggu12/xcat-tower/internal/core/watch"
	"github.com/kanggu12/xcat-tower/internal/machine/run"
)

// The times. The settings have them by these names.
const (
	BuildDone    = "build.done"
	WatchChanged = "watch.changed"
)

// format is the version of what the commands are given.
const format = 1

// Call is what a command is told, as one JSON object on its standard input.
type Call struct {
	Type   string   `json:"type"`
	Format int      `json:"format"`
	ID     string   `json:"id"` // The same when it is called again for the same thing.
	On     string   `json:"on"`
	Host   string   `json:"host"`
	Task   string   `json:"task,omitempty"`
	Kind   string   `json:"kind,omitempty"`
	By     string   `json:"by,omitempty"`
	Image  string   `json:"image,omitempty"`
	Nodes  []string `json:"nodes,omitempty"`
	Result string   `json:"result,omitempty"`
	Code   string   `json:"code,omitempty"` // Why, as the events of a task have it.
	About  string   `json:"about,omitempty"`

	// For watch.changed: what somebody should look at now, and what is over.
	New  []watch.Group `json:"new,omitempty"`
	Gone []watch.Group `json:"gone,omitempty"`
}

// Set returns the hooks for a time and a kind of task.
func Set(all []settings.Hook, on, kind string) []settings.Hook {
	return slices.DeleteFunc(slices.Clone(all), func(h settings.Hook) bool {
		if h.On != on {
			return true
		}
		if len(h.Tasks) == 0 { // Going back must not depend on what a site has thought of.
			return kind == "rollback" || kind == "abort"
		}
		return !slices.Contains(h.Tasks, kind)
	})
}

// Run runs hooks one after the other. The first one that has to pass and does not
// ends it. say is given what went wrong with one that need not.
func Run(ctx context.Context, r run.Runner, env []string, hooks []settings.Hook, c Call, out io.Writer, say func(string) error) error {
	id := cmp.Or(c.ID, c.Task+":"+c.On)
	for i, h := range hooks {
		c.Type, c.Format, c.ID = "hook", format, fmt.Sprintf("%s:%d", id, i)
		text, err := json.Marshal(c)
		if err != nil {
			return err
		}
		args := make([]string, len(h.Run))
		for i, a := range h.Run {
			args[i] = strings.NewReplacer("{image}", c.Image, "{nodes}", strings.Join(c.Nodes, ","), "{task}", c.Task).Replace(a)
		}
		_, err = r.Run(ctx, run.Cmd{Args: args, Env: env, Stdin: string(text) + "\n", Timeout: h.Timeout.Duration, Also: out})
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if err == nil {
			continue
		}
		if h.MustPass != nil && *h.MustPass {
			return reason.New(reason.Refusal, err.Error())
		}
		if err := say(err.Error()); err != nil {
			return err
		}
	}
	return nil
}
