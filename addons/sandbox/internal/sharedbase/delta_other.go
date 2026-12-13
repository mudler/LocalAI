// SPDX-License-Identifier: MIT

//go:build !linux

package sharedbase

import (
	"context"
	"errors"

	"github.com/mudler/LocalAI/core/services/studio/workspace"
)

// Delta is what BuildDelta wrote.
type Delta struct {
	Rev       int64
	Paths     int
	Files     int
	Whiteouts int
	Bytes     int64
}

// BuildDelta needs overlay whiteouts, which only Linux has.
func BuildDelta(context.Context, workspace.Store, workspace.View, int64, string, string, string) (Delta, error) {
	return Delta{}, errors.ErrUnsupported
}
