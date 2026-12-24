package task

import (
	"errors"
	"testing"
	"time"

	"github.com/kanggu12/xcat-tower/internal/core/reason"
)

func at(s int) time.Time { return time.Unix(int64(s), 0) }

func TestFold(t *testing.T) {
	events := []Event{
		{At: at(1), What: Started, Owner: 1},
		{At: at(2), What: Begins, Step: "define"},
		{At: at(3), What: Done, Step: "define"},
		{At: at(4), What: Begins, Step: "make"},
		{At: at(5), What: Says, About: "212 packages"},
		// The process was gone here, and another one took over.
		{At: at(9), What: Started, Owner: 2},
		{At: at(10), What: Asked, About: "abort", By: "kim"},
	}
	s := Fold(events)
	if s.Owner != 2 || s.Began != at(1) || s.Result != "" || len(s.Steps) != 2 || s.Asked != "abort" {
		t.Fatalf("got %+v", s)
	}
	if d, m := s.Steps[0], s.Steps[1]; d.Ended != at(3) || d.Err != nil || !m.Ended.IsZero() || m.Says != "212 packages" {
		t.Errorf("got %+v", s.Steps)
	}
	s = Fold(append(events, Event{At: at(11), What: Failed, Step: "make", Code: reason.Stopped}, Event{At: at(12), What: Ended, Result: Stopped}))
	var r *reason.Reason
	if !errors.As(s.Steps[1].Err, &r) || r.Code != reason.Stopped || s.Result != Stopped || s.Ended != at(12) || s.Err != nil {
		t.Errorf("got %+v", s)
	}
}

func TestNumber(t *testing.T) {
	for id, want := range map[string]int{"t1": 1, "t47": 47, "t0": 0, "t-1": 0, "t007": 0, "47": 0, "t": 0, "t1/../t2": 0, "T1": 0, "": 0} {
		if got := Number(id); got != want {
			t.Errorf("%q: got %d", id, got)
		}
	}
}
