package enginesettings

import (
	"errors"
	"fmt"
	"strings"
)

// ProfileSetPromptCache is the Set of the prompt cache profiles: the size of
// the cache that keeps the state of earlier prompts.
const ProfileSetPromptCache = "promptCache"

// BatchSet is the key of the default profile set (Set ""), the batch sizes,
// in Behavior.Picks.
const BatchSet = "batch"

// SpeedSetPrefix starts the key of a speed row in Behavior.Picks: "speed:"
// and the row id. The value is a level of the row.
const SpeedSetPrefix = "speed:"

// Behavior is a named bundle of choices of the quick setup, so a person picks
// by intent instead of by setting. It holds no settings of its own: it names
// one profile of some sets, and a client applies each one as if the person
// had picked it. A behavior is current when every set it names holds that
// profile.
type Behavior struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	Description string `json:"description"`
	// Picks maps a set to the id of one of its profiles: BatchSet for the
	// default set, a profile set name (ProfileSetConcurrency,
	// ProfileSetPromptCache), or SpeedSetPrefix and a row id to a level of
	// that row. A set it does not name is left as it is.
	Picks map[string]string `json:"picks"`
	// LongContext, when above 0, also writes the context size: the model's
	// trained context, at most this many tokens. A client that does not know
	// the trained context leaves the context alone.
	LongContext int `json:"long_context,omitempty"`
}

// validateBehaviors checks that every pick names a profile of its set.
func (e *Engine) validateBehaviors() error {
	var errs []error
	bad := func(format string, a ...any) { errs = append(errs, fmt.Errorf(format, a...)) }
	profiles := map[string]map[string]bool{}
	for _, p := range e.Presets {
		if !p.Profile {
			continue
		}
		set := p.Set
		if set == "" {
			set = BatchSet
		}
		if profiles[set] == nil {
			profiles[set] = map[string]bool{}
		}
		profiles[set][p.ID] = true
	}
	for _, r := range e.SpeedRows {
		set := SpeedSetPrefix + r.ID
		profiles[set] = map[string]bool{}
		for _, l := range r.Levels {
			profiles[set][l] = true
		}
	}
	ids := map[string]bool{}
	for _, b := range e.Behaviors {
		if b.ID == "" || b.Name == "" || ids[b.ID] || len(b.Picks) == 0 {
			bad("engine %s: behavior %q needs a new id, a name and picks", e.ID, b.ID)
		}
		ids[b.ID] = true
		if b.LongContext < 0 {
			bad("engine %s: behavior %s has a negative context", e.ID, b.ID)
		}
		for set, id := range b.Picks {
			known, ok := profiles[set]
			switch {
			case !ok && strings.HasPrefix(set, SpeedSetPrefix):
				bad("engine %s: behavior %s names the unknown speed row %s", e.ID, b.ID, strings.TrimPrefix(set, SpeedSetPrefix))
			case !ok:
				bad("engine %s: behavior %s names the unknown set %s", e.ID, b.ID, set)
			case !known[id]:
				bad("engine %s: behavior %s picks %q, which is not a profile of %s", e.ID, b.ID, id, set)
			}
		}
	}
	return errors.Join(errs...)
}
