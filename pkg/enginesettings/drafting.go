package enginesettings

import (
	"errors"
	"fmt"
	"slices"
)

// CapabilityDrafting: the engine describes its speculative decoding as a few
// modes (off, n-grams, a draft model...), so a client can offer one choice
// instead of the raw flags.
const CapabilityDrafting Capability = "drafting"

// ProfileSetDrafting is the Set of the drafting profiles: a drafting mode
// with the settings that suit one kind of use, picked apart from the batch
// and the concurrency profiles.
const ProfileSetDrafting = "drafting"

// NeedsMTPHead is the DraftMode.Needs value of a mode that runs only on a
// model whose file has a multi-token prediction head.
const NeedsMTPHead = "mtp_head"

// Drafting is the drafting capability. The modes write the flags of the
// table, so a file written by hand, a pasted command and the YAML tab all
// read back as a mode.
type Drafting struct {
	// Group is the editor section the modes are drawn in. A client draws
	// its other flags under the modes as "more options".
	Group Group `json:"group"`
	// TypeKey is the flag key of the drafting kind (a comma-separated list).
	TypeKey string `json:"type_key"`
	// ModelKey is the flag key of the draft model file.
	ModelKey string `json:"model_key"`
	// OffType is the kind Off writes, for an engine that can draft when no
	// kind is named (a mode with Auto or Unset). Empty: Off writes no kind.
	OffType string `json:"off_type,omitempty"`
	// Streams is the load limit of drafting. Optional.
	Streams *DraftStreams `json:"streams,omitempty"`
	// Length is the choice of how long drafts are, which a client draws
	// under every mode but Off. Optional.
	Length *DraftLength `json:"length,omitempty"`
	// Modes are the choices, the first one being Off (no model, and no kind
	// but OffType).
	Modes []DraftMode `json:"modes"`
}

// DraftLength is the draft length choice of the drafting capability. The
// choices are the values of an enum flag, without Off.
type DraftLength struct {
	// Key is the flag key of the enum flag the choice writes.
	Key string `json:"key"`
	// Auto is the value that equals an unset flag. A client offers it as
	// Automatic and writes nothing for it.
	Auto string `json:"auto"`
	// Off is the value that turns drafting off. A client reads a config that
	// holds it as the Off mode.
	Off string `json:"off"`
	// Aliases are other spellings the backend reads, each mapped to a value.
	Aliases map[string]string `json:"aliases,omitempty"`
	// LegacyKey is the flag key of an older bool flag that Key replaces. Key
	// wins over it. A client reads it as LegacyTrue or LegacyFalse, and
	// removes it when the person changes the choice. Optional.
	LegacyKey   string `json:"legacy_key,omitempty"`
	LegacyTrue  string `json:"legacy_true,omitempty"`
	LegacyFalse string `json:"legacy_false,omitempty"`
	// MaxKey is the flag key of the longest draft. While the choice is Auto
	// and the flag is unset, the backend picks the value, so a client does
	// not show the flag's default for it. Optional.
	MaxKey string `json:"max_key,omitempty"`
}

// DraftStreams is an option that pauses drafting under load. It is a plain
// option: a backend build without it ignores the entry, so it need not be in
// the table. When the table has it, it must be LocalAI only.
type DraftStreams struct {
	Option  string `json:"option"`
	Default string `json:"default"`
	// FixedDefault is the value that applies when the draft length is not
	// automatic (Adaptive, Fixed), where Default may depend on the drafter.
	// Optional.
	FixedDefault string `json:"fixed_default,omitempty"`
	Doc          string `json:"doc"`
}

// DraftMode is one choice of the drafting capability.
type DraftMode struct {
	ID    string `json:"id"`
	Label string `json:"label"`
	Doc   string `json:"doc"`
	// Note is the trade-off of the mode, said plainly. Optional.
	Note string `json:"note,omitempty"`
	// Types are the kinds read back as this mode. The first is written
	// when the mode is picked. Empty for Off and for a draft model.
	Types []string `json:"types,omitempty"`
	// Model: the mode needs a draft model file (ModelKey).
	Model bool `json:"model,omitempty"`
	// Needs names what the model must have, such as NeedsMTPHead. A client
	// offers the mode only when the model has it, or when the file already
	// uses the mode.
	Needs string `json:"needs,omitempty"`
	// Auto: the backend turns the mode on by itself for a model that has
	// what Needs names when the file sets no kind.
	Auto bool `json:"auto,omitempty"`
	// Unset: the mode is a file that names no kind and no model, where the
	// backend decides. Picking it writes neither. A client offers it only
	// for a model that no Auto mode covers.
	Unset bool `json:"unset,omitempty"`
	// Set lists flag values written when the mode is picked and the flag
	// is unset, such as the window LocalAI uses for MTP.
	Set map[string]any `json:"set,omitempty"`
	// Fields are the flag keys drawn under the mode, in order.
	Fields []string `json:"fields,omitempty"`
}

// validateDrafting checks the drafting capability against the table.
func (e *Engine) validateDrafting(groups map[Group]bool, keys map[string]bool) error {
	d := e.Drafting
	if d == nil {
		for _, p := range e.Presets {
			if p.DraftMode != "" {
				return fmt.Errorf("engine %s: preset %s picks a drafting mode but the engine has no drafting capability", e.ID, p.ID)
			}
		}
		return nil
	}
	var errs []error
	bad := func(format string, a ...any) { errs = append(errs, fmt.Errorf(format, a...)) }
	if !groups[d.Group] {
		bad("engine %s: the drafting group %q is not a group", e.ID, d.Group)
	}
	if !keys[d.TypeKey] || !keys[d.ModelKey] {
		bad("engine %s: drafting needs a known type key and model key (%q, %q)", e.ID, d.TypeKey, d.ModelKey)
	}
	if s := d.Streams; s != nil {
		if s.Option == "" || s.Doc == "" {
			bad("engine %s: the drafting streams option needs a name and a doc", e.ID)
		}
		if f := e.optionFlag(s.Option); f != nil && !f.LocalAIOnly {
			bad("engine %s: the drafting streams option %s is in the table but not LocalAI only", e.ID, s.Option)
		}
	}
	if l := d.Length; l != nil {
		f := e.flag(l.Key)
		if f == nil || f.Type != TypeEnum || f.Group != d.Group {
			bad("engine %s: the draft length key %q must be an enum flag of the drafting group", e.ID, l.Key)
		} else {
			values := []string{l.Auto, l.Off}
			if l.LegacyKey != "" {
				values = append(values, l.LegacyTrue, l.LegacyFalse)
			}
			for _, v := range l.Aliases {
				values = append(values, v)
			}
			for _, v := range values {
				if !slices.Contains(f.Enum, v) {
					bad("engine %s: the draft length names %q, which is not a value of %s", e.ID, v, l.Key)
				}
			}
		}
		if k := l.MaxKey; k != "" && e.flag(k) == nil {
			bad("engine %s: the draft length max key %q is unknown", e.ID, k)
		}
		if k := l.LegacyKey; k != "" {
			if f := e.flag(k); f == nil || f.Type != TypeBool || f.Group != d.Group {
				bad("engine %s: the draft length legacy key %q must be a bool flag of the drafting group", e.ID, k)
			}
		}
	}
	if len(d.Modes) == 0 || len(d.Modes[0].Types) > 0 || d.Modes[0].Model {
		bad("engine %s: the first drafting mode must be Off (no kind and no model)", e.ID)
	}
	ids := map[string]bool{}
	for _, m := range d.Modes {
		if m.ID == "" || ids[m.ID] || m.Label == "" || m.Doc == "" {
			bad("engine %s: drafting mode %q needs a new id, a label and a doc", e.ID, m.ID)
		}
		ids[m.ID] = true
		if m.Unset && (len(m.Types) > 0 || m.Model || m.Needs != "" || d.OffType == "") {
			bad("engine %s: drafting mode %s is the unset one, so it has no kind, model or need, and Off needs an off kind", e.ID, m.ID)
		}
		if m.Auto && m.Needs == "" {
			bad("engine %s: drafting mode %s is automatic but needs nothing", e.ID, m.ID)
		}
		for _, k := range m.Fields {
			if !keys[k] {
				bad("engine %s: drafting mode %s draws the unknown key %s", e.ID, m.ID, k)
			}
		}
		for k, v := range m.Set {
			f := e.flag(k)
			if f == nil {
				bad("engine %s: drafting mode %s sets the unknown key %s", e.ID, m.ID, k)
				continue
			}
			if _, err := NormalizeValue(f, fmt.Sprint(v)); err != nil {
				bad("engine %s: drafting mode %s: %s: %v", e.ID, m.ID, k, err)
			}
		}
	}
	for _, p := range e.Presets {
		if p.DraftMode == "" {
			continue
		}
		if !p.Profile || p.Set != ProfileSetDrafting || !ids[p.DraftMode] {
			bad("engine %s: preset %s picks the drafting mode %q, so it must be a profile of the drafting set and name a mode", e.ID, p.ID, p.DraftMode)
		}
	}
	return errors.Join(errs...)
}

// isDraftStreams reports whether an option name is the drafting streams
// option, which a build reads with no flag.
func (e *Engine) isDraftStreams(name string) bool {
	return e.Drafting != nil && e.Drafting.Streams != nil && e.Drafting.Streams.Option == name
}
