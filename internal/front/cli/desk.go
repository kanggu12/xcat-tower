//go:build linux

package cli

import (
	"bytes"
	"context"
	"errors"
	"os"
	"time"

	"github.com/kanggu12/xcat-tower/internal/core/reason"
	"github.com/kanggu12/xcat-tower/internal/core/settings"
	"github.com/kanggu12/xcat-tower/internal/engine/demo"
	"github.com/kanggu12/xcat-tower/internal/engine/doctor"
	"github.com/kanggu12/xcat-tower/internal/engine/site"
	"github.com/kanggu12/xcat-tower/internal/front/tui"
	"github.com/kanggu12/xcat-tower/internal/machine/store"
)

// desk is what the screen works with: the records of a site, and this program's own
// commands.
func (a *app) desk(ctx context.Context, src doctor.Source) *tui.Desk {
	d := &tui.Desk{Do: a.runs}
	switch s := src.(type) {
	case *demo.Cluster:
		d.Records, d.Demo = s.Records(time.Now), true
		usual(d, settings.Default().Rollout)
	case *site.Site:
		usual(d, s.Files.Rollout)
		if os.Geteuid() != 0 { // The records are root's, and so are the folders of images.
			d.Why = reason.New(reason.NotRoot, "")
			return d
		}
		records, err := s.Records(ctx, true)
		var newer *store.Newer
		if errors.As(err, &newer) {
			err = reason.New(reason.NewerRecords, "")
		}
		d.Records, d.Why = records, err
	default:
		return nil
	}
	return d
}

// usual tells the screen what holds when nobody says how a rollout goes.
func usual(d *tui.Desk, r settings.Rollout) {
	d.Canary, d.Fanout, d.After = r.Canary, r.Fanout, r.AfterCanary
}

// runs runs a command line for the screen, in this process and with nobody who could be
// asked anything.
func (a *app) runs(ctx context.Context, args ...string) (int, string) {
	var said bytes.Buffer
	b := &app{out: &said, err: &said, lookup: a.lookup, open: a.open, settings: a.settings, host: a.host, ascii: a.ascii, toy: a.toy}
	if a.demo {
		args = append(args, "--demo")
	}
	return b.run(ctx, args), said.String()
}
