// Package cli is the command line of xcat-tower.
package cli

import (
	"fmt"
	"io"

	"github.com/kanggu12/xcat-tower/internal/version"
)

// Execute runs one command line and returns the program's exit status.
func Execute(args []string, _ io.Reader, out, errOut io.Writer) int {
	if len(args) == 1 && (args[0] == "version" || args[0] == "--version") {
		fmt.Fprintln(out, "xcat-tower "+version.String())
		return 0
	}
	fmt.Fprintln(errOut, "usage: xcat-tower version")
	return 2
}
