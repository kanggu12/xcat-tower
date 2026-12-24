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
	m.w, m.h = w, h
	m = settle(m, m.read())
	for _, k := range keys {
		next, cmd := m.Update(key(k))
		m = settle(next.(model), cmd)
	}
	return m.draw()
}

// settle runs a command and what follows from it until nothing does.
func settle(m model, cmd tea.Cmd) model {
	for cmd != nil {
		var next tea.Model
		next, cmd = m.Update(cmd())
		m = next.(model)
	}
	return m
}

// key is the message of a key by its name, or of a letter.
func key(name string) tea.KeyPressMsg {
	codes := map[string]rune{"enter": tea.KeyEnter, "esc": tea.KeyEscape, "up": tea.KeyUp, "down": tea.KeyDown, "left": tea.KeyLeft,
		"right": tea.KeyRight, "pgup": tea.KeyPgUp, "pgdown": tea.KeyPgDown, "home": tea.KeyHome, "end": tea.KeyEnd, "backspace": tea.KeyBackspace}
	if c, ok := codes[name]; ok {
		return tea.KeyPressMsg{Code: c}
	}
	return tea.KeyPressMsg{Code: []rune(name)[0], Text: name}
}
