//go:build linux

package platform

import (
	"github.com/tripab/hh/internal/engine"
	"github.com/tripab/hh/internal/linuxproc"
)

// NewSampler returns the /proc dev sampler. Linux is a development
// convenience only (PLAN §10); macOS is the production target.
func NewSampler() (engine.Sampler, error) {
	return linuxproc.New(), nil
}
