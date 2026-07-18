// hh is a macOS heavy-hitters monitor: a sampling daemon plus CLI clients
// over a unix socket. See PLAN.md.
package main

import (
	"fmt"
	"os"

	"github.com/tripab/hh/internal/cmd"
)

func main() {
	os.Exit(run(os.Args[1:]))
}

func run(args []string) int {
	if len(args) == 0 {
		usage()
		return 2
	}
	sub, rest := args[0], args[1:]
	if fn, ok := cmd.Commands[sub]; ok {
		if err := fn(rest); err != nil {
			fmt.Fprintf(os.Stderr, "hh %s: %v\n", sub, err)
			return 1
		}
		return 0
	}
	fmt.Fprintf(os.Stderr, "hh: unknown command %q\n\n", sub)
	usage()
	return 2
}

func usage() {
	fmt.Fprint(os.Stderr, `usage: hh <command> [flags]

commands:
  daemon     run the sampling daemon (normally via launchd)
  top        show heavy hitters over a trailing window
  status     show daemon status
  history    query on-disk minute rollups (works with daemon down)
  install    install and start the LaunchAgent (macOS)
  uninstall  stop and remove the LaunchAgent (macOS)
  spike      phase-0 platform probe (macOS)
`)
}
