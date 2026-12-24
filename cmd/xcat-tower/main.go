// Command xcat-tower keeps every build of an xCAT diskless image, rolls one out
// a few nodes at a time, and takes it back.
package main

import (
	"os"

	"github.com/kanggu12/xcat-tower/internal/front/cli"
)

func main() { os.Exit(cli.Execute(os.Args[1:], os.Stdin, os.Stdout, os.Stderr)) }
