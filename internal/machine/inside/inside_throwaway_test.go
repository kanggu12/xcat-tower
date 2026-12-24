//go:build linux && throwaway

package inside

import (
	"testing"

	"github.com/kanggu12/xcat-tower/internal/testutil/throwaway"
)

func TestMain(m *testing.M) { throwaway.Main(m) }

// Without processes of its own it would take the mounts of the machine for its own.
func TestItIsNotStartedByHand(t *testing.T) {
	if code := Main(`{"root":"/"}`); code != 125 {
		t.Errorf("got %d", code)
	}
}
