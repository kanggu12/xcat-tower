package tui

import (
	"testing"
	"time"

	"github.com/kanggu12/xcat-tower/internal/engine/demo"
)

// BenchmarkDraw is what a key costs on a cluster of 2,000 nodes: it is taken, and
// the screen is drawn.
func BenchmarkDraw(b *testing.B) {
	for name, keys := range map[string][]string{"home": nil, "nodes": {"n"}, "node": {"enter"}} {
		b.Run(name, func(b *testing.B) {
			m := newModel(b.Context(), demo.New(time.Now(), 2000), Options{})
			m.w, m.h = 200, 50
			m = press(settle(m, m.read()), keys...)
			for b.Loop() {
				m = press(m, "down")
				m.draw()
			}
		})
	}
}
