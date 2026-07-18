//go:build !(darwin && cgo)

package cmd

import "errors"

func init() {
	Commands["spike"] = func(args []string) error {
		return errors.New("spike requires macOS (cgo)")
	}
}
