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
	// LevelMax writes the row's MaxKey and leaves the switches unset. The
	// backend then turns on the switches that have Maximum set, but only on
	// the devices where their Maximum effect was measured.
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
	// MaxKey is the key of the bool flag the max level writes true. It is
	// set exactly when the row has a max level. A client draws the flag only
	// as the max level of the row, never as a field of its own.
	MaxKey string `json:"max_key,omitempty"`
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
	// Maximum is true when the max level of the row can turn the switch on.
	// The backend turns it on only on the devices where it was measured.
	Maximum bool `json:"maximum,omitempty"`
}

// validateSpeedRows checks the rows against the flag table.
func (e *Engine) validateSpeedRows(keys map[string]bool) error {
	seen := map[string]string{}
	maxKeys := map[string]string{}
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
		if hasMax != (r.MaxKey != "") {
			bad("engine %s: speed row %s has a maximum level exactly when it has a max key", e.ID, r.ID)
		}
		if r.MaxKey != "" {
			switch {
			case !keys[r.MaxKey]:
				bad("engine %s: speed row %s names the unknown max key %s", e.ID, r.ID, r.MaxKey)
			case e.flag(r.MaxKey).Type != TypeBool:
				bad("engine %s: speed row %s: the max key %s is not a bool", e.ID, r.ID, r.MaxKey)
			}
			if other, ok := maxKeys[r.MaxKey]; ok {
				bad("engine %s: %s is the max key of the speed rows %s and %s", e.ID, r.MaxKey, other, r.ID)
			}
			maxKeys[r.MaxKey] = r.ID
		}
		want := []string{LevelOff, LevelAuto}
		if hasMax {
			want = append(want, LevelMax)
		}
		if fmt.Sprint(r.Levels) != fmt.Sprint(want) {
			bad("engine %s: speed row %s has the levels %v, want %v", e.ID, r.ID, r.Levels, want)
		}
	}
	// After the loop, so a max key that is a switch of a later row is found too.
	for _, r := range e.SpeedRows {
		if other, ok := seen[r.MaxKey]; ok && r.MaxKey != "" {
			bad("engine %s: the max key %s of the speed row %s is a switch of the speed row %s", e.ID, r.MaxKey, r.ID, other)
		}
	}
	return errors.Join(errs...)
}
