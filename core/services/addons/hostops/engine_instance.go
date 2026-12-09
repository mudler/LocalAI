// SPDX-License-Identifier: MIT
package hostops

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
)

// The automatic update operations. They reach these two switches and no other
// setting.
const (
	OpUpdateSettingsGet = "settings.updates.get"
	OpUpdateSettingsSet = "settings.updates.set"
)

// UpdateSettings are the automatic upgrade switches. Locked says that the
// deployment decides the backend switch, so it cannot be changed here.
type UpdateSettings struct {
	AutoUpgradeBackends       bool `json:"autoUpgradeBackends"`
	AutoUpgradeAddons         bool `json:"autoUpgradeAddons"`
	AutoUpgradeBackendsLocked bool `json:"autoUpgradeBackendsLocked"`
}

// UpdateSettingsPatch changes the switches that are not nil.
type UpdateSettingsPatch struct {
	AutoUpgradeBackends *bool `json:"autoUpgradeBackends"`
	AutoUpgradeAddons   *bool `json:"autoUpgradeAddons"`
}

// UpdateSettingsHost reads and persists the switches. SetUpdateSettings
// refuses (Refuse) a switch it cannot change before it changes any.
type UpdateSettingsHost interface {
	UpdateSettings(ctx context.Context) (UpdateSettings, error)
	SetUpdateSettings(ctx context.Context, patch UpdateSettingsPatch) (UpdateSettings, error)
}

// RegisterUpdateSettings registers settings.updates.get and set. A nil host
// answers unavailable.
func RegisterUpdateSettings(b *Broker, host UpdateSettingsHost, audit InstanceAudit) error {
	get := func(ctx context.Context, call Call) (json.RawMessage, error) {
		if err := decodeArguments(call.Arguments, &struct{}{}); err != nil {
			return nil, err
		}
		if host == nil {
			return nil, errInstanceUnavailable
		}
		out, err := host.UpdateSettings(ctx)
		if err != nil {
			return nil, hostFailure("Could not read the update settings for an add-on", err)
		}
		return json.Marshal(out)
	}
	set := func(ctx context.Context, call Call) (json.RawMessage, error) {
		var p UpdateSettingsPatch
		if err := decodeArguments(call.Arguments, &p); err != nil {
			return nil, err
		}
		var names []string
		for _, s := range []struct {
			name  string
			value *bool
		}{{"autoUpgradeBackends", p.AutoUpgradeBackends}, {"autoUpgradeAddons", p.AutoUpgradeAddons}} {
			if s.value != nil {
				names = append(names, fmt.Sprintf("%s=%t", s.name, *s.value))
			}
		}
		if len(names) == 0 {
			return nil, fmt.Errorf("%w: arguments", ErrBadRequest)
		}
		if host == nil {
			return nil, errInstanceUnavailable
		}
		if call.Uncommitted {
			return nil, errNotCommitted
		}
		var out UpdateSettings
		if err := change(audit, OpUpdateSettingsSet, call, strings.Join(names, " "), func() (err error) {
			out, err = host.SetUpdateSettings(ctx, p)
			return err
		}); err != nil {
			return nil, err
		}
		return json.Marshal(out)
	}
	return registerAll(b,
		Spec{Op: OpUpdateSettingsGet, Scope: "read", System: true, NodeBound: true, Handler: get},
		Spec{Op: OpUpdateSettingsSet, Scope: "apply", System: true, NodeBound: true, Handler: set},
	)
}
