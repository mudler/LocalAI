package model

import (
	"errors"
	"fmt"
	"strings"
)

// Placement says whether a distributed frontend may run a model itself. It
// is the value of the local_inference setting.
type Placement string

const (
	// PlacementDisabled never runs a model on this machine: every load goes
	// to a worker, and a load that no worker can take is an error.
	PlacementDisabled Placement = "disabled"
	// PlacementAuto sends every load to the workers first and runs it on
	// this machine only when no worker can serve the model at all.
	PlacementAuto Placement = "auto"
)

// ErrFallbackLocal marks a router error that says no worker can serve the
// model, so the load may run on this machine. It is not a load failure: a
// worker that was picked and failed to load surfaces its own error. Build
// the error with FallbackLocal.
var ErrFallbackLocal = errors.New("no worker can serve the model: serve on this machine")

// FallbackLocal wraps the router error cause as a request to serve the model
// on this machine. The result matches ErrFallbackLocal and still is cause: a
// frontend that cannot run the model returns it unchanged, so the client gets
// the answer of the cluster and not an error of a local load that never
// started.
func FallbackLocal(cause error) error {
	return &fallbackLocalError{cause: cause}
}

type fallbackLocalError struct{ cause error }

func (e *fallbackLocalError) Error() string { return e.cause.Error() }

func (e *fallbackLocalError) Unwrap() error { return e.cause }

func (e *fallbackLocalError) Is(target error) bool { return target == ErrFallbackLocal }

// RetryLater marks the error as an answer to retry, not a fault: a worker
// that joins, or a local load, changes it.
func (e *fallbackLocalError) RetryLater() bool { return true }

// ParsePlacement normalises a local_inference value.
func ParsePlacement(s string) (Placement, error) {
	switch p := Placement(strings.ToLower(strings.TrimSpace(s))); p {
	case PlacementAuto, PlacementDisabled:
		return p, nil
	}
	return "", fmt.Errorf("invalid local_inference %q: want disabled or auto", s)
}
