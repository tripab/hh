// Package cmd implements the hh subcommands. Each subcommand registers
// itself in Commands from its own file; platform-specific commands (spike)
// register only on the platforms where they exist.
package cmd

// Commands maps subcommand name to implementation. Populated by init()
// functions in this package.
var Commands = map[string]func(args []string) error{}
