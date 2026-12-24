//go:build linux

package store

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"time"

	"github.com/kanggu12/xcat-tower/internal/core/reason"
	"github.com/kanggu12/xcat-tower/internal/core/watch"
)

// watchFile has what was found when the cluster was looked at last.
const watchFile = "watch.json"

// Watching gives this process alone what is remembered between two looks. A timer and
// somebody at a terminal can both look: what one has told the other does not tell again.
// It waits for the other one, whose hook can take minutes, until ctx is done.
func (s *Store) Watching(ctx context.Context) (*Lock, error) {
	for {
		l, err := s.hold("watch.lock", false)
		if !errors.Is(err, ErrHeld) {
			return l, err
		}
		select {
		case <-ctx.Done():
			return nil, reason.New(reason.Stopped, "")
		case <-time.After(100 * time.Millisecond):
		}
	}
}

// Memory is what was remembered last.
func (s *Store) Memory() (m watch.Memory, err error) {
	text, err := os.ReadFile(s.path(watchFile))
	if errors.Is(err, fs.ErrNotExist) {
		return m, nil
	}
	if err != nil {
		return m, err
	}
	if err := json.Unmarshal(text, &m); err != nil {
		return m, fmt.Errorf("%s: %w", s.path(watchFile), err)
	}
	if m.Format > watch.Format {
		return m, &Newer{m.Format}
	}
	return m, nil
}

// Remember puts that down.
func (s *Store) Remember(m watch.Memory) error {
	text, err := json.Marshal(m)
	if err != nil {
		return err
	}
	return s.write(watchFile, append(text, '\n'))
}
