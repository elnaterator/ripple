// Command ripple reports which parts of a repo changed so CI can skip the rest.
package main

import (
	"os"

	"github.com/elnaterator/ripple/internal/cli"
)

func main() {
	os.Exit(cli.Run(os.Args[1:], os.Stdout, os.Stderr, os.Getenv))
}
