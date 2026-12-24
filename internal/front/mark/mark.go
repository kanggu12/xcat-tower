// Package mark gives every state its sign, so that the commands and the screen
// show the same one and none depends on its colour alone.
package mark

import "github.com/kanggu12/xcat-tower/internal/core/state"

// Of returns the sign of a state, and the one for terminals without these
// characters.
func Of(s state.State, ascii bool) string {
	sign, plain := "", ""
	switch s {
	case state.Same:
		sign, plain = "■", "#"
	case state.Booting:
		sign, plain = "◐", "+"
	case state.Reboot, state.Settings:
		sign, plain = "○", "o"
	case state.Different, state.Misplaced, state.NoAnswer:
		sign, plain = "▲", "!"
	case state.Off:
		sign, plain = "□", "-"
	case state.Unknown:
		sign, plain = "?", "?"
	default: // Nothing to compare, or nothing read.
		sign, plain = " ", " "
	}
	if ascii {
		return plain
	}
	return sign
}
