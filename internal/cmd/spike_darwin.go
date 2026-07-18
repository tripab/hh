//go:build darwin && cgo

package cmd

import (
	"os"

	"github.com/tripab/hh/internal/darwin"
)

func init() {
	Commands["spike"] = func(args []string) error { return darwin.RunSpike(os.Stdout) }
}
