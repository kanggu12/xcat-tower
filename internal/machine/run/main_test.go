//go:build linux && throwaway

package run

import (
	"testing"

	"github.com/kanggu12/xcat-tower/internal/testutil/throwaway"
)

// These tests make the package end processes.
func TestMain(m *testing.M) { throwaway.Main(m) }
