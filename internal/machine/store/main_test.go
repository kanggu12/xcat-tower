//go:build linux && throwaway

package store

import (
	"testing"

	"github.com/kanggu12/xcat-tower/internal/testutil/throwaway"
)

// These tests replace and cut files.
func TestMain(m *testing.M) { throwaway.Main(m) }
