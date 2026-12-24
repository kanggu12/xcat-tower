//go:build linux

package report

import (
	"fmt"
	"strings"
	"time"

	"github.com/kanggu12/xcat-tower/internal/core/reason"
	"github.com/kanggu12/xcat-tower/internal/core/watch"
	"github.com/kanggu12/xcat-tower/internal/engine/survey"
	"github.com/kanggu12/xcat-tower/internal/front/mark"
	"github.com/kanggu12/xcat-tower/internal/front/words"
)

// found is a group of findings as columns: its sign, how it is, and why.
func (t Text) found(g watch.Group) (sign, is, why string) {
	sign = mark.OfTask(mark.Failed, t.ASCII)
	switch g.What {
	case watch.Out:
		is = words.T("watch.out")
	case watch.Room:
		is = words.T("watch.room")
	case watch.Read:
		sign, is = "?", words.T("watch.read")
	case watch.Node:
		if is = words.T("state." + g.State); g.State == watch.Unknown {
			sign = "?"
		}
	case watch.Task:
		went := map[string]mark.Went{"paused": mark.Paused, "held": mark.Held}
		w, ok := went[g.State]
		if !ok {
			w = mark.Cut
		}
		sign, is = mark.OfTask(w, t.ASCII), words.T("task."+w.String())
	}
	if g.Code != "" {
		why = words.Why(reason.New(g.Code, g.About))
	}
	return sign, is, why
}

// Survey writes everything that somebody should look at.
func (t Text) Survey(s *survey.Seen, all []watch.Finding) {
	head := []string{t.Host}
	if s.View != nil {
		head = append(head, "xCAT "+s.View.Version, words.N("head.nodes", len(s.View.Nodes)))
	}
	fmt.Fprintln(t.W, strings.Join(head, "  "))
	fmt.Fprintln(t.W)
	if len(all) == 0 {
		fmt.Fprintln(t.W, words.T("look.none"))
		return
	}
	fmt.Fprintln(t.W, words.T("look.title"))
	var rows [][]string
	wide := [2]int{}
	for _, g := range watch.Groups(all) {
		sign, is, why := t.found(g)
		for i, l := range lines(g.Names, 40) {
			row := []string{" ", l, "", ""}
			if i == 0 {
				if d := s.At.Sub(g.Since); d >= time.Minute { // It was there before.
					why = strings.TrimPrefix(why+", "+words.T("watch.since", age(d)), ", ")
				}
				row = []string{sign, l, is, why}
			}
			rows = append(rows, row)
			wide[0], wide[1] = max(wide[0], len(l)), max(wide[1], len(row[2]))
		}
	}
	for _, r := range rows {
		fmt.Fprintln(t.W, strings.TrimRight(fmt.Sprintf("  %s %s  %s  %s", r[0], pad(r[1], wide[0]), pad(r[2], wide[1]), r[3]), " "))
	}
}

// Change writes what is new and what is over, for somebody who watches.
func (t Text) Change(c watch.Change, at time.Time) {
	when := at.Local().Format("15:04:05")
	for _, g := range watch.Groups(c.New) {
		sign, is, why := t.found(g)
		for _, l := range lines(g.Names, 60) {
			fmt.Fprintln(t.W, strings.TrimRight(when+"  "+sign+" "+l+"  "+is+"  "+why, " "))
		}
	}
	for _, g := range watch.Groups(c.Gone) {
		_, is, _ := t.found(g)
		for _, l := range lines(g.Names, 60) {
			fmt.Fprintln(t.W, when+"  "+mark.OfTask(mark.Done, t.ASCII)+" "+l+"  "+words.T("watch.over", is))
		}
	}
}

// Found writes findings for programs. change is "new", "gone", or "" for how it is now.
func (l Lines) Found(all []watch.Finding, change string, at time.Time) {
	for _, g := range watch.Groups(all) {
		g.Since = g.Since.UTC().Truncate(time.Second)
		_ = l.enc.Encode(struct {
			Type   string    `json:"type"`
			Change string    `json:"change,omitempty"`
			At     time.Time `json:"at"`
			watch.Group
		}{"finding", change, at.UTC().Truncate(time.Second), g})
	}
}
