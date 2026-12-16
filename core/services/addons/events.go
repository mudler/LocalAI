// SPDX-License-Identifier: MIT
package addons

import (
	"context"
	"errors"
	"iter"
	"slices"
	"strings"

	addonruntime "github.com/mudler/LocalAI/core/services/addons/runtime"
	"github.com/mudler/LocalAI/pkg/addons/contract"
)

// EventSource is an installed add-on that declares events, as the watches
// need it: its ID, its title and the declarations of its current package.
type EventSource struct {
	AddonID string
	Title   contract.Localized
	Events  []contract.EventDeclaration
}

// enabledAddons yields the installed, enabled add-ons by ID, each with the
// manifest of its current package, in no order. A package the host would not
// admit is left out, as everywhere else.
func (m *Manager) enabledAddons(ctx context.Context) (iter.Seq2[string, contract.Manifest], error) {
	v, e := m.readStateLive(ctx)
	if e != nil {
		return nil, e
	}
	return func(yield func(string, contract.Manifest) bool) {
		for id, st := range v.addons {
			if !st.Installed || !st.DesiredEnabled {
				continue
			}
			r, ok := currentReceipt(st)
			if !ok || m.admit(r) != nil {
				continue
			}
			if !yield(id, r.Manifest) {
				return
			}
		}
	}, nil
}

// titleOf is the title of the add-on id: the one of its page, else the ID.
func titleOf(id string, c contract.Capabilities) contract.Localized {
	if u := c.UI; u != nil && u.Title != nil && u.Title.Default() != "" {
		return *u.Title
	}
	return contract.Localized{Text: id}
}

// EventSources lists the installed, enabled add-ons whose current package
// declares events, sorted by ID.
func (m *Manager) EventSources(ctx context.Context) ([]EventSource, error) {
	enabled, e := m.enabledAddons(ctx)
	if e != nil {
		return nil, e
	}
	var out []EventSource
	for id, mf := range enabled {
		if c := mf.Capabilities; len(c.Events) > 0 {
			out = append(out, EventSource{AddonID: id, Title: titleOf(id, c), Events: slices.Clone(c.Events)})
		}
	}
	slices.SortFunc(out, func(a, b EventSource) int { return strings.Compare(a.AddonID, b.AddonID) })
	return out, nil
}

// AutomationSource is an installed add-on as the automations catalog needs
// it: its events and the tools a step may call.
type AutomationSource struct {
	AddonID string
	Title   contract.Localized
	Events  []contract.EventDeclaration
	// Tools are the tool definitions a person or an agent may call: tools
	// only the add-on's page calls, and host-only preparation actions, are
	// left out.
	Tools []contract.ToolDefinition
}

// AutomationSources lists the installed, enabled add-ons that declare events
// or tools, sorted by ID.
func (m *Manager) AutomationSources(ctx context.Context) ([]AutomationSource, error) {
	enabled, e := m.enabledAddons(ctx)
	if e != nil {
		return nil, e
	}
	var out []AutomationSource
	for id, mf := range enabled {
		c := mf.Capabilities
		src := AutomationSource{AddonID: id, Title: titleOf(id, c), Events: slices.Clone(c.Events)}
		for _, d := range c.ToolDefinitions {
			if !d.UIOnly && d.Preparation == nil {
				src.Tools = append(src.Tools, d)
			}
		}
		if len(src.Events) == 0 && len(src.Tools) == 0 {
			continue
		}
		out = append(out, src)
	}
	slices.SortFunc(out, func(a, b AutomationSource) int { return strings.Compare(a.AddonID, b.AddonID) })
	return out, nil
}

// DeclaredEvent returns the declaration of an event type of an installed,
// enabled add-on, and false when the add-on does not declare it now.
func (m *Manager) DeclaredEvent(ctx context.Context, addonID, typ string) (contract.EventDeclaration, bool, error) {
	srcs, err := m.EventSources(ctx)
	if err != nil {
		return contract.EventDeclaration{}, false, err
	}
	for _, s := range srcs {
		if s.AddonID == addonID {
			d, ok := contract.Capabilities{Events: s.Events}.FindEvent(typ)
			return d, ok, nil
		}
	}
	return contract.EventDeclaration{}, false, nil
}

// HasReminderSources reports whether an event of the add-on's current package
// names the people to remind.
func (m *Manager) HasReminderSources(ctx context.Context, addonID string) (bool, error) {
	srcs, err := m.EventSources(ctx)
	if err != nil {
		return false, err
	}
	return slices.ContainsFunc(srcs, func(s EventSource) bool {
		return s.AddonID == addonID && contract.Capabilities{Events: s.Events}.HasReminderSources()
	}), nil
}

// ReminderSources says whether the add-on is installed and whether its
// current package declares a reminder source, enabled or not: a disabled
// add-on keeps its reminders.
func (m *Manager) ReminderSources(ctx context.Context, addonID string) (installed, declares bool, err error) {
	v, err := m.readStateLive(ctx)
	if err != nil {
		return false, false, err
	}
	st, ok := v.addons[addonID]
	if !ok || !st.Installed {
		return false, false, nil
	}
	r, ok := currentReceipt(st)
	if !ok {
		return false, false, nil
	}
	return true, r.Manifest.Capabilities.HasReminderSources(), nil
}

// Events calls the /events route of a running add-on for one of the event
// types its current package declares: events.describe for an event that
// describes its fields or setup choices, events.poll for a watched one. The
// runtime checks the request and the answer against the declaration.
func (m *Manager) Events(ctx context.Context, addonID string, req contract.EventsRequest) (contract.EventsResponse, error) {
	if _, ok, err := m.DeclaredEvent(ctx, addonID, req.Type); err != nil {
		return contract.EventsResponse{}, err
	} else if !ok {
		return contract.EventsResponse{}, ErrEventNotDeclared
	}
	instance, e := m.Runtime(ctx, addonID)
	if e != nil {
		return contract.EventsResponse{}, e
	}
	er, ok := instance.Client.(contract.EventsRuntime)
	if !ok {
		return contract.EventsResponse{}, addonruntime.ErrRuntime
	}
	return er.Events(ctx, req)
}

// ErrEventNotDeclared is the refusal of an event type that the installed,
// enabled add-on does not declare now.
var ErrEventNotDeclared = errors.New("the add-on does not declare this event type")

// Subscribers lists the installed, enabled add-ons that subscribe to the
// event type typ of the add-on source and hold the grant "React to events"
// (contract.EventsSubscribeOp), sorted by ID. The source itself is never one
// of them: an add-on is not woken by its own event.
func (m *Manager) Subscribers(ctx context.Context, source, typ string) ([]string, error) {
	enabled, e := m.enabledAddons(ctx)
	if e != nil {
		return nil, e
	}
	var out []string
	for id, mf := range enabled {
		if id == source || !mf.SubscribesTo(typ) {
			continue
		}
		if ok, _ := m.hostAuthority().Allows(id, contract.EventsSubscribeOp); !ok {
			continue
		}
		out = append(out, id)
	}
	slices.Sort(out)
	return out, nil
}

// Deliver hands one event to a running add-on that subscribes to its type
// (contract.EventsDeliverOp). The runtime checks the request against the
// manifest of the add-on.
func (m *Manager) Deliver(ctx context.Context, addonID string, ev contract.DeliveredEvent) error {
	instance, e := m.Runtime(ctx, addonID)
	if e != nil {
		return e
	}
	er, ok := instance.Client.(contract.EventsRuntime)
	if !ok {
		return addonruntime.ErrRuntime
	}
	_, err := er.Events(ctx, contract.EventsRequest{Op: contract.EventsDeliverOp, Type: ev.Type, Event: &ev})
	return err
}
