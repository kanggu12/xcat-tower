//go:build unix && throwaway

package xcat

import (
	"crypto/sha256"
	"encoding/hex"
)

// StandIn is an rmimage.pm that deletes nothing. The tests of the whole program have it in
// an xCAT that is made of a script, and it is only known where they are built.
const StandIn = "package xCAT_plugin::rmimage; # A stand-in for tests.\n1;\n"

func init() {
	sum := sha256.Sum256([]byte(StandIn))
	rmimages[hex.EncodeToString(sum[:])] = "a stand-in for tests"
}
