//go:build linux

package report

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/kanggu12/xcat-tower/internal/core/nodes"
	"github.com/kanggu12/xcat-tower/internal/core/reason"
	"github.com/kanggu12/xcat-tower/internal/engine/prune"
	"github.com/kanggu12/xcat-tower/internal/front/mark"
	"github.com/kanggu12/xcat-tower/internal/front/words"
)

// inUse are the reasons that mean that something needs an image.
var inUse = []string{reason.GivenTo, reason.InBootFile, reason.RunsOn, reason.InTask, reason.SharedWith, reason.StillUsed, reason.Busy}

// Spare shows which images would be deleted, and which stay. Those that somebody has
// named are always shown with the reason, and the others with all.
func (t Text) Spare(p *prune.Plan, all bool, now time.Time) {
	var rows [][]string
	var size int64
	var goes []*prune.Item
	used, newest, others := 0, 0, 0
	var stay []string
	for _, i := range p.Images {
		if i.Why == nil {
			goes = append(goes, i)
			size += i.Size
			made, room := "", ""
			if !i.Made.IsZero() {
				made = Ago(now.Sub(i.Made))
			}
			if i.Size > 0 {
				room = Size(i.Size)
			}
			fit := "" // Nobody knows about one that was made by other means.
			if i.Record != nil {
				fit = words.T("build." + Fitness(i.Record, nil))
			}
			if i.Rest {
				fit = words.T("build.half-gone")
			}
			if i.Only {
				fit = words.T("prune.far", strings.Join(nodes.Fold(i.Far), ","))
			}
			rows = append(rows, []string{i.Name, fit, room, made})
			continue
		}
		if i.Named || i.Rest || all {
			stay = append(stay, mark.OfTask(mark.Stopped, t.ASCII)+" "+i.Name+"  "+words.Why(i.Why))
			continue
		}
		var r *reason.Reason
		switch {
		case errors.As(i.Why, &r) && slices.Contains(inUse, r.Code):
			used++
		case r != nil && r.Code == reason.IsNewest:
			newest++
		default:
			others++
		}
	}
	if len(rows) == 0 {
		fmt.Fprintln(t.W, words.T("prune.none"))
	} else {
		fmt.Fprintln(t.W, words.T("prune.title"))
		table(t.W, "  ", []column{{words.T("col.image"), false}, {words.T("col.state"), false}, {words.T("col.size"), true}, {words.T("col.made"), true}}, rows)
		if len(rows) > 1 {
			fmt.Fprintln(t.W, "  "+words.T("prune.sum", words.N("count.images", len(rows)), Size(size)))
		}
	}
	for _, i := range goes {
		// Those that were made here have nothing in them that somebody put there.
		if !i.Named || i.Only || !i.Root && len(i.Files) == 0 {
			continue
		}
		files := slices.Concat(i.Files, i.Temps)
		if i.Root {
			files = append([]string{"rootimg/"}, files...)
		}
		fmt.Fprintln(t.W, "  "+i.Folder+": "+strings.Join(files, ", "))
		if i.Copies != "" {
			fmt.Fprintln(t.W, "  "+i.Copies+": "+words.T("prune.all"))
		}
	}
	if len(stay) > 0 {
		fmt.Fprintln(t.W, words.T("prune.stay"))
		for _, l := range stay {
			fmt.Fprintln(t.W, "  "+l)
		}
	}
	if used+newest+others > 0 {
		var parts []string
		for _, part := range []struct {
			n    int
			text string
		}{{used, words.T("prune.used", words.Count(used))}, {newest, words.T("prune.newest", words.Count(newest))}, {others, words.T("prune.others", words.Count(others))}} {
			if part.n > 0 {
				parts = append(parts, part.text)
			}
		}
		fmt.Fprintln(t.W, words.T("prune.rest", words.Count(used+newest+others), strings.Join(parts, ", ")))
	}
	if len(p.Servers) > 0 && slices.ContainsFunc(goes, func(i *prune.Item) bool { return !i.Only }) {
		fmt.Fprintln(t.W, words.T("prune.served", strings.Join(nodes.Fold(p.Servers), ",")))
	}
}

// Spare writes a line for each image that was looked at.
func (l Lines) Spare(p *prune.Plan) {
	for _, i := range p.Images {
		on := append([]string{}, p.Servers...)
		if i.Only {
			on = i.Far
		}
		_ = l.enc.Encode(struct {
			Type   string     `json:"type"`
			Image  string     `json:"image"`
			Folder string     `json:"folder"`
			Goes   bool       `json:"goes"`
			Why    *why       `json:"why"`       // Why it stays.
			Rest   bool       `json:"half_gone"` // It goes on with what was begun.
			Size   int64      `json:"size"`
			Made   *time.Time `json:"made"`
			Files  []string   `json:"files"`
			Copies string     `json:"copies"`      // The folder that nodes load its kernel from.
			On     []string   `json:"copies_on"`   // The service nodes that can have copies, which go, too.
			Only   bool       `json:"only_copies"` // It is gone here, and only those are left.
		}{"prune", i.Name, i.Folder, i.Why == nil, whyOf(i.Why), i.Rest, i.Size, moment(i.Made), slices.Concat(i.Files, i.Temps), i.Copies, on, i.Only})
	}
}
