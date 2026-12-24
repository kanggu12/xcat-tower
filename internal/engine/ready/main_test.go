//go:build linux && throwaway

package ready

import (
	"testing"

	"github.com/kanggu12/xcat-tower/internal/testutil/throwaway"
)

func TestMain(m *testing.M) { throwaway.Main(m) }
