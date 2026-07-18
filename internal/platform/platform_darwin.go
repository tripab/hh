//go:build darwin && cgo

package platform

import (
	"github.com/tripab/hh/internal/darwin"
	"github.com/tripab/hh/internal/engine"
)

func NewSampler() (engine.Sampler, error) {
	return darwin.New()
}
