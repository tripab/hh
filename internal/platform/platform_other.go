//go:build !linux && !(darwin && cgo)

package platform

import (
	"errors"

	"github.com/tripab/hh/internal/engine"
)

func NewSampler() (engine.Sampler, error) {
	return nil, errors.New("no sampler for this platform (build on macOS with cgo, or linux for dev)")
}
