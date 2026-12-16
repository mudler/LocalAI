// SPDX-License-Identifier: MIT
package hostops

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/mudler/LocalAI/core/services/addons/brandlayer"
	"github.com/mudler/LocalAI/pkg/addons/contract"
)

// The branding operations.
const (
	OpBrandingSet   = contract.OpBrandingSet
	OpBrandingClear = "branding.clear"
)

// BrandingStore is the add-on branding layer; see brandlayer.Manager.
type BrandingStore interface {
	Set(addonID, key string, l brandlayer.Layer) error
	Clear(addonID string) error
}

// RegisterBranding registers branding.set and branding.clear. Both are System
// operations. set replaces the whole layer; its arguments are untrusted and
// are checked before anything is recorded or written. Neither is idempotent,
// so the broker keeps no argument of them. A nil store answers unavailable.
func RegisterBranding(b *Broker, store BrandingStore, audit InstanceAudit) error {
	set := func(_ context.Context, call Call) (json.RawMessage, error) {
		var l brandlayer.Layer
		if err := decodeArguments(call.Arguments, &l); err != nil {
			return nil, err
		}
		if err := l.Check(); err != nil {
			// The text names the field and holds no value.
			return nil, fmt.Errorf("%w: %w", ErrBadRequest, err)
		}
		if store == nil {
			return nil, errInstanceUnavailable
		}
		if call.Uncommitted {
			return nil, errNotCommitted
		}
		if err := change(audit, OpBrandingSet, call, layerFields(l), func() error {
			// The layer is bound to the package that sets it.
			if call.Credential.Key == "" {
				return errNotAllowed
			}
			return brandingError(store.Set(call.AddonID, call.Credential.Key, l))
		}); err != nil {
			return nil, err
		}
		return json.Marshal(map[string]bool{"present": true})
	}
	remove := func(_ context.Context, call Call) (json.RawMessage, error) {
		if err := decodeArguments(call.Arguments, &struct{}{}); err != nil {
			return nil, err
		}
		if store == nil {
			return nil, errInstanceUnavailable
		}
		if call.Uncommitted {
			return nil, errNotCommitted
		}
		if err := change(audit, OpBrandingClear, call, "", func() error {
			return brandingError(store.Clear(call.AddonID))
		}); err != nil {
			return nil, err
		}
		return json.Marshal(map[string]bool{"present": false})
	}
	return registerAll(b,
		Spec{Op: OpBrandingSet, Scope: "apply", System: true, Handler: set},
		Spec{Op: OpBrandingClear, Scope: "apply", System: true, Handler: remove},
	)
}

func brandingError(err error) error {
	switch {
	case errors.Is(err, brandlayer.ErrHeld):
		return Refuse("another add-on holds the branding")
	case errors.Is(err, brandlayer.ErrForbidden):
		return errNotAllowed
	}
	return err
}

// layerFields names what a set holds, for the audit: never a value.
func layerFields(l brandlayer.Layer) string {
	var out []string
	for _, f := range []struct{ name, value string }{
		{"name", l.Name}, {"tagline", l.Tagline}, {"accentLight", l.AccentLight}, {"accentDark", l.AccentDark},
	} {
		if f.value != "" {
			out = append(out, f.name)
		}
	}
	for _, kind := range []string{"logo", "logo_horizontal", "favicon"} {
		if _, ok := l.Assets[kind]; ok {
			out = append(out, kind)
		}
	}
	return strings.Join(out, " ")
}
