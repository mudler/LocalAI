package triggers

import (
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/mudler/LocalAI/core/services/studio/workflows/fields"
	"github.com/mudler/LocalAI/pkg/addons/contract"
)

// SourceWebhook is the source of a trigger that takes any call to its hook,
// whoever the sender says it is.
const SourceWebhook = "webhook"

// Limits of what the owner defines on an event trigger.
const (
	MaxConditions     = 16
	MaxConditionValue = fields.MaxPattern
	MaxDataFields     = 64
	// MinEventSecret is the shortest secret an owner may paste.
	MinEventSecret = 16
	// CaptureWindow is how long a trigger waits for a test request, and how
	// long the request it got is shown.
	CaptureWindow = 10 * time.Minute
)

// DataField is a field that the owner says a call sends. A required one that
// is missing makes the call start nothing.
type DataField struct {
	fields.Field
	Required bool `json:"required,omitempty"`
}

// Capture is a test request: while Until is ahead and At is zero, the next
// call to the hook is kept here and starts no run.
type Capture struct {
	Until       time.Time `json:",omitzero"`
	At          time.Time `json:",omitzero"`
	ContentType string    `json:",omitempty"`
	Body        string    `json:",omitempty"`
}

// Waiting says whether the next call is to be captured.
func (c *Capture) Waiting(now time.Time) bool {
	return c != nil && c.At.IsZero() && now.Before(c.Until)
}

// ConditionsHold tells whether the event passes "Only when…": every condition
// holds on the one object that the event delivers, and every required field is
// there. A condition that no longer compiles holds for nothing.
func (t Trigger) ConditionsHold(ev Event) bool {
	if len(t.Conditions) == 0 && !slices.ContainsFunc(t.Fields, func(f DataField) bool { return f.Required }) {
		return true
	}
	doc := fields.Object(ev.ContentType, ev.Payload)
	for _, f := range t.Fields {
		if !f.Required {
			continue
		}
		if v, _, ok := fields.Lookup(doc, f.Path); !ok || v == nil {
			return false
		}
	}
	now := time.Now()
	for _, c := range t.Conditions {
		k, err := fields.Compile(c)
		if err != nil || !k.Holds(doc, now) {
			return false
		}
	}
	return true
}

// validateStart checks the conditions and the fields of an event trigger.
func (t Trigger) validateStart() error {
	if len(t.Setup) > contract.MaxEventSetup {
		return fmt.Errorf("at most %d setup choices", contract.MaxEventSetup)
	}
	for k, v := range t.Setup {
		if k == "" || len(k) > MaxEventField || len(v) > contract.MaxEventSetupValue || hasControl(k, false) || hasControl(v, false) {
			return errors.New("a setup choice is one short line")
		}
	}
	if len(t.Conditions) > MaxConditions {
		return fmt.Errorf("at most %d conditions", MaxConditions)
	}
	for _, c := range t.Conditions {
		if len(c.Path) > MaxEventField || hasControl(c.Path, false) {
			return fmt.Errorf("a condition path is one line of at most %d bytes", MaxEventField)
		}
		if len(c.Value) > MaxConditionValue {
			return fmt.Errorf("a condition value is at most %d bytes", MaxConditionValue)
		}
		if _, err := fields.Compile(c); err != nil {
			return fmt.Errorf("condition on %s: %w", c.Path, err)
		}
	}
	if len(t.Fields) > MaxDataFields {
		return fmt.Errorf("at most %d fields", MaxDataFields)
	}
	if len(t.Fields) > 0 && t.Watch != nil {
		return errors.New("a watch takes its fields from the add-on")
	}
	plain := make([]fields.Field, len(t.Fields))
	for i, f := range t.Fields {
		if len(f.Path) > MaxEventField || hasControl(f.Path, false) {
			return fmt.Errorf("a field path is one line of at most %d bytes", MaxEventField)
		}
		plain[i] = f.Field
	}
	return fields.CheckFields(plain)
}
