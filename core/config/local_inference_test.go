package config

import "testing"

func TestEffectiveLocalInference(t *testing.T) {
	cases := []struct {
		name        string
		set         string
		distributed bool
		want        string
	}{
		{"default is auto", "", false, LocalInferenceAuto},
		{"deprecated --distributed pins disabled", "", true, LocalInferenceDisabled},
		{"a chosen value wins over --distributed", LocalInferenceAuto, true, LocalInferenceAuto},
		{"preferred", "Preferred", false, LocalInferencePreferred},
		{"invalid falls back", "bogus", false, LocalInferenceAuto},
	}
	for _, c := range cases {
		o := &ApplicationConfig{LocalInference: c.set}
		o.Distributed.Enabled = c.distributed
		if got := o.EffectiveLocalInference(); got != c.want {
			t.Errorf("%s: got %q want %q", c.name, got, c.want)
		}
	}
	if ValidateLocalInference("bogus") == nil || ValidateLocalInference("") != nil {
		t.Error("ValidateLocalInference")
	}
}
