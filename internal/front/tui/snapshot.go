package tui

import (
	"context"

	tea "charm.land/bubbletea/v2"

	"github.com/kanggu12/xcat-tower/internal/engine/doctor"
)

// Snapshot draws one frame without a terminal: the screen after everything was
// read and the keys were pressed. Tests and the pictures in the documentation are
// made with it.
func Snapshot(ctx context.Context, src doctor.Source, w, h int, o Options, keys ...string) string {
	m := newModel(ctx, src, o)
	m.w, m.h, m.calm = w, h, 0
	m = settle(m, tea.Batch(m.read(), m.records()))
	for _, k := range keys {
		next, cmd := m.Update(key(k))
		m = settle(next.(model), cmd)
	}
	return m.draw()
}

// settle runs a command and what follows from it until nothing does.
func settle(m model, cmd tea.Cmd) model {
	for todo := []tea.Cmd{cmd}; len(todo) > 0; {
		cmd, todo = todo[0], todo[1:]
		if cmd == nil {
			continue
		}
		msg := cmd()
		if some, ok := msg.(tea.BatchMsg); ok {
			todo = append(todo, some...)
			continue
		}
		next, then := m.Update(msg)
		m = next.(model)
		todo = append(todo, then)
	}
	return m
}
