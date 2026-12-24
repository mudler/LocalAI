package enginesettings

import (
	"errors"
	"fmt"
)

// Speed levels. A row of the quick setup that groups speed switches has these
// levels, in this order; the last one exists only for a row with a switch that
// takes part in it.
const (
	// LevelOff writes every switch of the row off: the upstream behaviour.
	LevelOff = "off"
	// LevelAuto writes nothing: each switch does what its own default says on
	// the hardware it runs on.
	LevelAuto = "auto"
	// LevelMax additionally turns on the switches that have Maximum set, on
	// every device they support.
	LevelMax = "max"
)

// SpeedRow is one outcome of the quick setup, such as faster prompts, with
// the switches that serve it. A client draws the row as a choice of its
// Levels and reads the current level from the values of its switches, so it
// needs no knowledge of the engine.
type SpeedRow struct {
	// ID is the stable name of the row, such as "prompts".
	ID string `json:"id"`
	// Levels lists the levels of the row: off, auto and, when a switch has
	// Maximum, max.
	Levels []string `json:"levels"`
	// Switches are the switches of the row, by flag key, in table order.
	Switches []SpeedSwitch `json:"switches"`
	// Quality is the measured line a client shows for the max level. It is
	// set exactly when a switch of the row has Maximum.
	Quality string `json:"quality,omitempty"`
	// Needs says what a model must have for the row to be offered. Empty:
	// every model. NeedsDisk: a model that runs partly from disk or has a MoE
	// cache.
	Needs string `json:"needs,omitempty"`
}

// NeedsDisk is the Needs of a row that only applies to a model that runs
// partly from disk or has a MoE cache.
const NeedsDisk = "disk"

// SpeedSwitch is one switch of a speed row.
type SpeedSwitch struct {
	// Key is the key of the flag the switch writes.
	Key string `json:"key"`
	// ChangesOutput is true when the switch can change the text a model
	// writes, even slightly. False only where a measurement shows the same
	// output.
	ChangesOutput bool `json:"changes_output,omitempty"`
	// Quality is the measured line about the change. It is set exactly when
	// ChangesOutput is true.
	Quality string `json:"quality,omitempty"`
	// Maximum is true when the max level writes true for the switch.
	Maximum bool `json:"maximum,omitempty"`
}

// validateSpeedRows checks the rows against the flag table.
func (e *Engine) validateSpeedRows(keys map[string]bool) error {
	seen := map[string]string{}
	var errs []error
	bad := func(format string, a ...any) { errs = append(errs, fmt.Errorf(format, a...)) }
	for _, r := range e.SpeedRows {
		if r.ID == "" || len(r.Switches) == 0 {
			bad("engine %s: a speed row needs an id and switches", e.ID)
		}
		hasMax := false
		for _, s := range r.Switches {
			f := e.flag(s.Key)
			switch {
			case !keys[s.Key]:
				bad("engine %s: speed row %s names the unknown key %s", e.ID, r.ID, s.Key)
				continue
			case f.Type != TypeBool:
				bad("engine %s: speed row %s: %s is not a bool", e.ID, r.ID, s.Key)
			}
			if other, ok := seen[s.Key]; ok {
				bad("engine %s: %s is in the speed rows %s and %s", e.ID, s.Key, other, r.ID)
			}
			seen[s.Key] = r.ID
			if s.ChangesOutput && s.Quality == "" {
				bad("engine %s: %s changes the output, so it needs a quality line", e.ID, s.Key)
			}
			if !s.ChangesOutput && (s.Quality != "" || s.Maximum) {
				bad("engine %s: %s keeps the output, so it has no quality line and no maximum", e.ID, s.Key)
			}
			hasMax = hasMax || s.Maximum
		}
		if hasMax != (r.Quality != "") {
			bad("engine %s: speed row %s has a maximum level exactly when it has a quality line", e.ID, r.ID)
		}
		want := []string{LevelOff, LevelAuto}
		if hasMax {
			want = append(want, LevelMax)
		}
		if fmt.Sprint(r.Levels) != fmt.Sprint(want) {
			bad("engine %s: speed row %s has the levels %v, want %v", e.ID, r.ID, r.Levels, want)
		}
	}
	return errors.Join(errs...)
}
