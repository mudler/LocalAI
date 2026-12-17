package model

import (
	"errors"
	"fmt"
	"strings"
)

// Placement says where a model may be served when the instance has worker
// nodes. It is the value of the local_inference setting.
type Placement string

const (
	// PlacementAuto sends a load to the workers first and runs it on this
	// machine only when no worker is eligible. With no workers it is plain
	// single-node serving.
	PlacementAuto Placement = "auto"
	// PlacementDisabled never runs a model on this machine: pure distributed.
	PlacementDisabled Placement = "disabled"
	// PlacementPreferred runs a model on this machine first; workers take
	// the load this machine cannot serve.
	PlacementPreferred Placement = "preferred"
)

// ErrFallbackLocal is returned by a ModelRouter to say that no remote node is
// eligible and the load should run on this machine. It is not a load failure:
// a worker that was picked and failed to load surfaces its own error.
var ErrFallbackLocal = errors.New("no eligible worker: serve on this machine")

// ParsePlacement normalises a local_inference value. Empty means auto.
func ParsePlacement(s string) (Placement, error) {
	switch p := Placement(strings.ToLower(strings.TrimSpace(s))); p {
	case "":
		return PlacementAuto, nil
	case PlacementAuto, PlacementDisabled, PlacementPreferred:
		return p, nil
	}
	return "", fmt.Errorf("invalid local_inference %q: want auto, disabled or preferred", s)
}

// SetPlacementResolver sets the function that reports the current placement.
// It is read on every load, so a change needs no restart. Without one the
// placement is PlacementDisabled when a ModelRouter is set (the behaviour
// before the setting existed) and irrelevant otherwise.
func (ml *ModelLoader) SetPlacementResolver(f func() Placement) {
	ml.mu.Lock()
	defer ml.mu.Unlock()
	ml.placement = f
}

// currentPlacement must be called without ml.mu held.
func (ml *ModelLoader) currentPlacement() Placement {
	ml.mu.Lock()
	f := ml.placement
	ml.mu.Unlock()
	if f == nil {
		return PlacementDisabled
	}
	if p := f(); p != "" {
		return p
	}
	return PlacementAuto
}
