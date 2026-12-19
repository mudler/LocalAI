package config

import (
	"fmt"
	"strings"
)

// Values of the local_inference setting: where a model runs when the
// instance has worker nodes.
const (
	// LocalInferenceAuto sends loads to workers first and runs locally only
	// when no worker is eligible. Without workers it is single-node serving.
	LocalInferenceAuto = "auto"
	// LocalInferenceDisabled never runs a model on this machine.
	LocalInferenceDisabled = "disabled"
	// LocalInferencePreferred runs locally first; workers take the overflow.
	LocalInferencePreferred = "preferred"
)

// ValidateLocalInference reports whether v is a local_inference value. Empty
// is valid and means "not chosen".
func ValidateLocalInference(v string) error {
	switch strings.ToLower(strings.TrimSpace(v)) {
	case "", LocalInferenceAuto, LocalInferenceDisabled, LocalInferencePreferred:
		return nil
	}
	return fmt.Errorf("invalid local_inference %q: want %s, %s or %s",
		v, LocalInferenceAuto, LocalInferenceDisabled, LocalInferencePreferred)
}

// EffectiveLocalInference is the placement in force. A value that was chosen
// wins. Otherwise an instance started with the deprecated --distributed is
// pinned to "disabled" (what it did before the setting existed), and every
// other instance gets "auto".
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
