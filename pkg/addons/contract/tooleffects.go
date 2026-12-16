// SPDX-License-Identifier: MIT
package contract

import (
	"context"
	"fmt"
	"slices"
	"unicode/utf8"
)

// ActionsFeatureLevel is the feature level of the declarations of what a tool
// does (ToolDefinition.Effects, Output and Idempotent), of the subscriptions
// of an add-on (Capabilities.Subscribes and the events.deliver op) and of the
// idempotency key of a call (Request.IdempotencyKey).
const ActionsFeatureLevel uint64 = 21

// The effects a tool declares. A tool that acts (any kind but read) lists
// what it does outside LocalAI; a read tool may say whether what it returns
// was written by other people.
const (
	// EffectSends: the call sends a message, shares data or otherwise
	// reaches people outside LocalAI.
	EffectSends = "sends"
	// EffectDeletes: the call removes data, or overwrites it so that the old
	// value is gone.
	EffectDeletes = "deletes"
	// EffectChanges: the call adds or changes data and neither sends nor
	// deletes.
	EffectChanges = "changes"
	// EffectReadsOutside: what the call returns can hold text that other
	// people wrote, such as mail, messages or invitations. An agent that
	// reads it can be steered by that text.
	EffectReadsOutside = "reads_outside"
	// EffectReadsOwn: a read tool that returns only what the owner keeps in
	// the add-on.
	EffectReadsOwn = "reads_own"
)

// Limits of the declarations of a tool.
const (
	// MaxToolEffects bounds Effects.
	MaxToolEffects = 4
	// MaxIdempotencyKey bounds Request.IdempotencyKey, in bytes.
	MaxIdempotencyKey = 200
)

// validateEffects checks the effects, output and idempotent of a tool.
//
// A read tool declares at most one of EffectReadsOutside and EffectReadsOwn.
// A tool that acts declares at least one of EffectSends, EffectDeletes and
// EffectChanges, and may add EffectReadsOutside. Idempotent is for a tool
// that acts: a read is always safe to repeat.
func (d ToolDefinition) validateEffects() error {
	if len(d.Effects) > MaxToolEffects {
		return fmt.Errorf("tool %s: at most %d effects", d.Name, MaxToolEffects)
	}
	seen := map[string]bool{}
	writes := false
	for _, e := range d.Effects {
		if seen[e] {
			return fmt.Errorf("tool %s: the effect %q is repeated", d.Name, e)
		}
		seen[e] = true
		switch e {
		case EffectSends, EffectDeletes, EffectChanges:
			if d.Kind == ToolKindRead {
				return fmt.Errorf("tool %s: a read tool cannot declare %q", d.Name, e)
			}
			writes = true
		case EffectReadsOutside:
		case EffectReadsOwn:
			if d.Kind != ToolKindRead {
				return fmt.Errorf("tool %s: only a read tool declares %q", d.Name, e)
			}
		default:
			return fmt.Errorf("tool %s: unknown effect %q", d.Name, e)
		}
	}
	if seen[EffectReadsOutside] && seen[EffectReadsOwn] {
		return fmt.Errorf("tool %s: a tool reads outside content or its own, not both", d.Name)
	}
	if len(d.Effects) > 0 && d.Kind != ToolKindRead && !writes {
		return fmt.Errorf("tool %s: a tool that acts declares at least one of %s, %s and %s", d.Name, EffectSends, EffectDeletes, EffectChanges)
	}
	if d.Idempotent && d.Kind == ToolKindRead {
		return fmt.Errorf("tool %s: idempotent is for a tool that acts", d.Name)
	}
	if len(d.Output) > 0 {
		if err := ValidateEventFields(d.Output); err != nil {
			return fmt.Errorf("tool %s: output: %w", d.Name, err)
		}
	}
	return nil
}

// usesActionDeclarations reports whether a tool declares effects, output or
// idempotent (ActionsFeatureLevel).
func (d ToolDefinition) usesActionDeclarations() bool {
	return len(d.Effects) > 0 || len(d.Output) > 0 || d.Idempotent
}

// DeclaresEffects reports whether the tool says what it does.
func (d ToolDefinition) DeclaresEffects() bool { return len(d.Effects) > 0 }

// SendsOrDeletes reports whether a call of the tool can send or delete, and so
// needs a person's approval when nobody watches the run. A read tool never
// does. A tool that acts and declares no effects counts as one that does: the
// check fails closed.
func (d ToolDefinition) SendsOrDeletes() bool {
	return EffectsSendOrDelete(d.Kind, d.Effects)
}

// EffectsSendOrDelete is SendsOrDeletes for a kind and declared effects.
func EffectsSendOrDelete(kind string, effects []string) bool {
	if kind == ToolKindRead {
		return false
	}
	if len(effects) == 0 {
		return true
	}
	return slices.Contains(effects, EffectSends) || slices.Contains(effects, EffectDeletes)
}

// ReadsOutside reports whether what the tool returns can hold text that
// other people wrote. A tool that does not say counts as one that can.
func (d ToolDefinition) ReadsOutside() bool {
	return EffectsReadOutside(d.Kind, d.Effects)
}

// EffectsReadOutside is ReadsOutside for a kind and declared effects. A tool
// that acts and declares effects reads outside content only when it says so.
func EffectsReadOutside(kind string, effects []string) bool {
	if len(effects) == 0 {
		return true
	}
	if slices.Contains(effects, EffectReadsOutside) {
		return true
	}
	return false
}

// ValidIdempotencyKey checks the idempotency key of a request: short printable
// text.
func ValidIdempotencyKey(k string) bool {
	if len(k) > MaxIdempotencyKey || !utf8.ValidString(k) {
		return false
	}
	for _, r := range k {
		if r < 0x20 || r == 0x7f {
			return false
		}
	}
	return true
}

type idempotencyKey struct{}

// WithIdempotencyKey returns a context that carries the idempotency key of a
// call to the host's client of the add-on, which puts it in the request.
func WithIdempotencyKey(ctx context.Context, key string) context.Context {
	return context.WithValue(ctx, idempotencyKey{}, key)
}

// IdempotencyKeyFrom returns the idempotency key in ctx, or "".
func IdempotencyKeyFrom(ctx context.Context) string {
	k, _ := ctx.Value(idempotencyKey{}).(string)
	return k
}
