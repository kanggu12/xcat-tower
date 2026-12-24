//go:build linux && throwaway

package store

import (
	"context"
	"errors"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/kanggu12/xcat-tower/internal/core/task"
	"github.com/kanggu12/xcat-tower/internal/core/watch"
)

func TestWhatIsRememberedOfALook(t *testing.T) {
	s := open(t)
	if m, err := s.Memory(); err != nil || m.Found != nil {
		t.Fatalf("%v, got %+v before the first look", err, m)
	}
	at := time.Date(2026, 12, 25, 9, 0, 0, 0, time.UTC)
	want := watch.Memory{Format: watch.Format, At: at, Found: []watch.Finding{{What: watch.Node, Name: "cn1", State: "no-answer", Code: "ssh", Since: at, As: "no-answer ssh"}}}
	if err := s.Remember(want); err != nil {
		t.Fatal(err)
	}
	if m, err := s.Memory(); err != nil || len(m.Found) != 1 || m.Found[0] != want.Found[0] || !m.At.Equal(at) {
		t.Errorf("%v, got %+v", err, m)
	}
	// Nobody is told everything once more because of a file that this program cannot read.
	for text, says := range map[string]string{"{": "watch.json", `{"format":9}`: ""} {
		if err := os.WriteFile(s.path(watchFile), []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := s.Memory(); err == nil || !strings.Contains(err.Error(), says) {
			t.Errorf("%s: got %v", text, err)
		}
	}
	var newer *Newer
	if err := os.WriteFile(s.path(watchFile), []byte(`{"format":9}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Memory(); !errors.As(err, &newer) {
		t.Errorf("got %v for one from a newer version", err)
	}
}

func TestOneLooksAtATime(t *testing.T) {
	s := open(t)
	first, err := s.Watching(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	ctx, stop := context.WithTimeout(t.Context(), 200*time.Millisecond)
	defer stop()
	if _, err := s.Watching(ctx); err == nil {
		t.Fatal("two look at the same time")
	}
	time.AfterFunc(100*time.Millisecond, first.Release)
	second, err := s.Watching(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	second.Release()
}

func TestUnended(t *testing.T) {
	s := open(t)
	first, second, third := begin(t, s), begin(t, s), begin(t, s)
	r, err := s.Take(second)
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	if err := r.Add(task.Event{What: task.Ended, Result: task.OK}); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(s.path("tasks", "t4"), 0o700); err != nil { // One that never got its plan.
		t.Fatal(err)
	}
	all, err := s.Unended()
	if err != nil || len(all) != 2 || all[0].ID != first || all[1].ID != third {
		t.Errorf("%v, got %+v", err, all)
	}
}
