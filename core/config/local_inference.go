package config

import (
	"fmt"
	"strings"
)

// Values of the local_inference setting: whether a distributed frontend may
// run a model itself. Without --distributed there are no workers, every
// model runs on this machine, and the setting has no effect.
const (
	// LocalInferenceDisabled never runs a model on the frontend. It is the
	// default of a distributed frontend.
	LocalInferenceDisabled = "disabled"
	// LocalInferenceAuto sends loads to the workers first and runs a model
	// on the frontend only when no worker can serve it at all.
	LocalInferenceAuto = "auto"
)

// ValidateLocalInference reports whether v is a local_inference value. Empty
// is valid and means "not chosen".
func ValidateLocalInference(v string) error {
	switch strings.ToLower(strings.TrimSpace(v)) {
	case "", LocalInferenceDisabled, LocalInferenceAuto:
		return nil
	}
	return fmt.Errorf("invalid local_inference %q: want %s or %s",
		v, LocalInferenceDisabled, LocalInferenceAuto)
}

// EffectiveLocalInference is the placement in force. A value that was chosen
// wins. Otherwise a distributed frontend gets "disabled", which is what it
// did before the setting existed. An instance without workers reports
// "auto": its models run on this machine.
func (o *ApplicationConfig) EffectiveLocalInference() string {
	if v := strings.ToLower(strings.TrimSpace(o.LocalInference)); v != "" && ValidateLocalInference(v) == nil {
		return v
	}
	if o.Distributed.Enabled {
		return LocalInferenceDisabled
	}
	return LocalInferenceAuto
}

// WithLocalInference sets ApplicationConfig.LocalInference.
func WithLocalInference(v string) AppOption {
	return func(o *ApplicationConfig) {
		o.LocalInference = strings.ToLower(strings.TrimSpace(v))
	}
}
