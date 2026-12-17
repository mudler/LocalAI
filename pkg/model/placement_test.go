package model

import "testing"

func TestParsePlacement(t *testing.T) {
	for in, want := range map[string]Placement{"": PlacementAuto, " Auto ": PlacementAuto, "disabled": PlacementDisabled, "PREFERRED": PlacementPreferred} {
		got, err := ParsePlacement(in)
		if err != nil || got != want {
			t.Errorf("ParsePlacement(%q) = %q, %v; want %q", in, got, err, want)
		}
	}
	if _, err := ParsePlacement("nope"); err == nil {
		t.Error("want an error for an unknown value")
	}
}
