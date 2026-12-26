// SPDX-License-Identifier: MIT
package workerctl

import (
	"bytes"
	"encoding/json"
	"fmt"
)

// ReclaimLimitsPatch changes the override of one category. In JSON a field
// with a value sets it, a field set to null removes it, so the flag of the
// worker applies again, and an absent field keeps what was there.
type ReclaimLimitsPatch struct {
	ReclaimLimits
	// Clear names the fields that were null.
	Clear []string `json:"-"`
}

// field returns where the value of a JSON field goes and a function that
// removes it, or nil for a name that is no field.
func (l *ReclaimLimits) field(name string) (into any, remove func()) {
	switch name {
	case "enabled":
		return &l.Enabled, func() { l.Enabled = nil }
	case "max_size":
		return &l.MaxSize, func() { l.MaxSize = nil }
	case "min_free":
		return &l.MinFree, func() { l.MinFree = nil }
	case "ttl":
		return &l.TTL, func() { l.TTL = nil }
	}
	return nil, nil
}

// UnmarshalJSON refuses a name that is no field: a misspelled one must not
// pass for a change that did nothing, or that removed something.
func (p *ReclaimLimitsPatch) UnmarshalJSON(data []byte) error {
	var raw map[string]json.RawMessage
	if err := json.Unmarshal(data, &raw); err != nil {
		return err
	}
	*p = ReclaimLimitsPatch{}
	for name, value := range raw {
		into, _ := p.field(name)
		if into == nil {
			return fmt.Errorf("unknown field %q: use enabled, max_size, min_free or ttl", name)
		}
		if string(bytes.TrimSpace(value)) == "null" {
			p.Clear = append(p.Clear, name)
			continue
		}
		if err := json.Unmarshal(value, into); err != nil {
			return fmt.Errorf("field %q: %w", name, err)
		}
	}
	return nil
}

// MarshalJSON writes the removed fields as null.
func (p ReclaimLimitsPatch) MarshalJSON() ([]byte, error) {
	data, err := json.Marshal(p.ReclaimLimits)
	if err != nil || len(p.Clear) == 0 {
		return data, err
	}
	out := map[string]any{}
	if err := json.Unmarshal(data, &out); err != nil {
		return nil, err
	}
	for _, name := range p.Clear {
		out[name] = nil
	}
	return json.Marshal(out)
}

// IsEmpty reports a patch that names no field.
func (p *ReclaimLimitsPatch) IsEmpty() bool {
	return p.ReclaimLimits == (ReclaimLimits{}) && len(p.Clear) == 0
}

// Merge returns the override of a category with the patch applied. current may
// be nil, and so is the result when no field is left.
func (p *ReclaimLimitsPatch) Merge(current *ReclaimLimits) *ReclaimLimits {
	var out ReclaimLimits
	if current != nil {
		out = *current
	}
	if p.Enabled != nil {
		out.Enabled = p.Enabled
	}
	if p.MaxSize != nil {
		out.MaxSize = p.MaxSize
	}
	if p.MinFree != nil {
		out.MinFree = p.MinFree
	}
	if p.TTL != nil {
		out.TTL = p.TTL
	}
	for _, name := range p.Clear {
		if _, remove := out.field(name); remove != nil {
			remove()
		}
	}
	if out == (ReclaimLimits{}) {
		return nil
	}
	return &out
}

// MaxLowFreeMiB bounds a low mark: 1 PiB.
const MaxLowFreeMiB = 1 << 30

// PromptCacheOverridePatch changes the override of the disk prompt cache of a
// worker. In JSON a number sets the low mark, null removes it, and an absent
// field keeps what was there.
type PromptCacheOverridePatch struct {
	LowFreeMiB *int `json:"low_free_mib,omitempty"`
	// ClearLowFree is true when the field was null.
	ClearLowFree bool `json:"-"`
}

// UnmarshalJSON refuses a name that is no field.
func (p *PromptCacheOverridePatch) UnmarshalJSON(data []byte) error {
	var raw map[string]json.RawMessage
	if err := json.Unmarshal(data, &raw); err != nil {
		return err
	}
	*p = PromptCacheOverridePatch{}
	for name, value := range raw {
		if name != "low_free_mib" {
			return fmt.Errorf("unknown field %q: use low_free_mib", name)
		}
		if string(bytes.TrimSpace(value)) == "null" {
			p.ClearLowFree = true
			continue
		}
		if err := json.Unmarshal(value, &p.LowFreeMiB); err != nil {
			return fmt.Errorf("field %q: %w", name, err)
		}
	}
	return nil
}

// MarshalJSON writes a removed field as null.
func (p PromptCacheOverridePatch) MarshalJSON() ([]byte, error) {
	if p.ClearLowFree {
		return []byte(`{"low_free_mib":null}`), nil
	}
	type plain PromptCacheOverridePatch
	return json.Marshal(plain(p))
}

// Validate refuses a patch that names no field or a mark out of range.
func (p *PromptCacheOverridePatch) Validate() error {
	if p.LowFreeMiB == nil && !p.ClearLowFree {
		return fmt.Errorf("the prompt_cache settings name no field: give low_free_mib")
	}
	if v := p.LowFreeMiB; v != nil && (*v < 1 || *v > MaxLowFreeMiB) {
		return fmt.Errorf("low_free_mib must be between 1 and %d; null removes the override", MaxLowFreeMiB)
	}
	return nil
}

// Merge returns the override with the patch applied; nil when no field is
// left.
func (p *PromptCacheOverridePatch) Merge(current *PromptCacheOverride) *PromptCacheOverride {
	var out PromptCacheOverride
	if current != nil {
		out = *current
	}
	if p.LowFreeMiB != nil {
		out.LowFreeMiB = p.LowFreeMiB
	}
	if p.ClearLowFree {
		out.LowFreeMiB = nil
	}
	if out == (PromptCacheOverride{}) {
		return nil
	}
	return &out
}
