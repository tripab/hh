package cmd

import (
	"os"

	"github.com/tripab/hh/internal/launchd"
)

func init() {
	Commands["install"] = func(args []string) error {
		bin, err := os.Executable()
		if err != nil {
			return err
		}
		return launchd.Install(bin)
	}
	Commands["uninstall"] = func(args []string) error {
		return launchd.Uninstall()
	}
}
