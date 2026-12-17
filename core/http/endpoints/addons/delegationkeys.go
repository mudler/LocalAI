// SPDX-License-Identifier: MIT
package addons

import (
	"fmt"
	"maps"
	"slices"

	"github.com/mudler/LocalAI/core/services/addons/delegations"
	"github.com/mudler/LocalAI/core/services/studio/connectors"
	"github.com/mudler/LocalAI/pkg/addons/contract"
)

// The connections of the messages of an add-on with their purposes, and the
// roles of its agents (capabilities.delegation, feature level 27).

// MaxDelegationConnections is the most connections a delegation sends to.
const MaxDelegationConnections = 8

// DelegationKeyView is one role or purpose that the add-on declares, as the
// person reads it. Title and Description are the add-on's words in English
// (or its default language); Titles and Descriptions are the translations by
// language tag, when it gives them. They are plain text.
type DelegationKeyView struct {
	ID           string            `json:"id" example:"questions"`
	Title        string            `json:"title" example:"Questions that need you"`
	Titles       map[string]string `json:"titles,omitempty"`
	Description  string            `json:"description,omitempty"`
	Descriptions map[string]string `json:"descriptions,omitempty"`
	// Required, on a role, says that the add-on cannot work until an agent
	// has the role.
	Required bool `json:"required,omitempty"`
}

// DelegationConnection is one connection that the add-on's messages go to,
// with the purposes it carries. No purpose means every purpose: a choice made
// before purposes, or for an add-on that declares none.
type DelegationConnection struct {
	Default  *bool    `json:"default"`
	Channels []string `json:"channels"`
	Binding  string   `json:"binding" example:"b-7f3a"`
	Purposes []string `json:"purposes"`
	// Retired is true in an answer when every purpose of the connection was
	// dropped by the add-on: it takes nothing until the person chooses again.
	// Without it, a connection without purposes takes every one.
	Retired bool `json:"retired,omitempty"`
}

// DelegationNounView is the add-on's word for its resources, such as board
// (capabilities.resources). Noun and NounPlural are its own words in English;
// Nouns are the translations of the manifest by language tag. Plain text.
type DelegationNounView struct {
	Noun       string                           `json:"noun" example:"board"`
	NounPlural string                           `json:"nounPlural" example:"boards"`
	Nouns      map[string]contract.ResourceText `json:"nouns,omitempty"`
}

// nounView is the word of a manifest for its resources, or nil when it
// declares none.
func nounView(r *contract.ResourceTools, texts map[string]contract.ResourceText) *DelegationNounView {
	if r == nil || r.Noun == "" {
		return nil
	}
	_, plural := contract.ResolveResourceNouns(r.Noun, r.NounPlural, nil, "")
	return &DelegationNounView{Noun: r.Noun, NounPlural: plural, Nouns: maps.Clone(texts)}
}

func keyView(id string, title, desc *contract.Localized) DelegationKeyView {
	v := DelegationKeyView{ID: id}
	if title != nil {
		v.Title, v.Titles = title.Default(), maps.Clone(title.ByLanguage)
	}
	if desc != nil {
		v.Description, v.Descriptions = desc.Default(), maps.Clone(desc.ByLanguage)
	}
	return v
}

// purposeViews are the purposes the add-on declares.
func purposeViews(d *contract.DelegationCapability) []DelegationKeyView {
	out := []DelegationKeyView{}
	if d == nil {
		return out
	}
	for _, p := range d.NotifyPurposes {
		out = append(out, keyView(p.ID, p.Title, p.Description))
	}
	return out
}

// roleViews are the agent roles the add-on declares.
func roleViews(d *contract.DelegationCapability) []DelegationKeyView {
	out := []DelegationKeyView{}
	if d == nil {
		return out
	}
	for _, r := range d.AgentRoles {
		v := keyView(r.ID, r.Title, r.Description)
		v.Required = r.Required
		out = append(out, v)
	}
	return out
}

// connectionViews are the stored connections as they work now: with only the
// purposes that the add-on still declares (see keptConnections).
func connectionViews(d delegations.Delegation, declared []string) []DelegationConnection {
	stored := d.Connections()
	out := keptConnections(stored, declared)
	for i := range out {
		if out[i].Default == nil {
			yes := true
			out[i].Default = &yes
		}
		if out[i].Channels == nil {
			out[i].Channels = []string{}
		}
	}
	// Only the first can be kept with nothing (see keptConnections).
	if len(declared) > 0 && len(out) > 0 && len(out[0].Purposes) == 0 && len(stored[0].Purposes) > 0 {
		out[0].Retired = true
	}
	return out
}

// keptConnections are the stored connections for a save that leaves them
// out, with only the purposes the add-on still declares. A connection left
// with none of them is dropped, never shown or kept as one for every purpose;
// the first stays, as it is the binding that gets the messages without a
// purpose, and checkConnections refuses a save that keeps it with nothing, so
// the person chooses again.
//
// An add-on that declares no purposes (any more) sends to the first
// connection only, so that is the only one kept.
func keptConnections(stored []delegations.Connection, declared []string) []DelegationConnection {
	out := []DelegationConnection{}
	if len(declared) == 0 && len(stored) > 1 {
		stored = stored[:1]
	}
	for i, c := range stored {
		v := DelegationConnection{Default: c.Default, Channels: c.Channels, Binding: c.Binding, Purposes: []string{}}
		for _, p := range c.Purposes {
			if slices.Contains(declared, p) {
				v.Purposes = append(v.Purposes, p)
			}
		}
		if i > 0 && len(v.Purposes) == 0 {
			continue
		}
		out = append(out, v)
	}
	return out
}

// checkConnections checks the connections of a save: each one of the
// caller's (in list), once, and each with declared purposes when the add-on
// declares any. An add-on that declares none gets one connection. It returns
// the connections to store, or a refusal for the caller.
func checkConnections(want []DelegationConnection, declared []string, list []DelegationBindingOption) ([]delegations.Connection, string) {
	if len(want) > MaxDelegationConnections {
		return nil, fmt.Sprintf("At most %d connections", MaxDelegationConnections)
	}
	if len(declared) == 0 && len(want) > 1 {
		return nil, "This add-on sends its messages to one connection"
	}
	var out []delegations.Connection
	for _, w := range want {
		if slices.ContainsFunc(out, func(c delegations.Connection) bool { return c.Binding == w.Binding }) {
			return nil, "A connection is chosen twice"
		}
		if !slices.ContainsFunc(list, func(b DelegationBindingOption) bool { return b.ID == w.Binding }) {
			// Somebody else's connection and a missing one read the same.
			return nil, "That is not one of your connections"
		}
		if len(declared) == 0 {
			if len(w.Purposes) > 0 {
				return nil, "This add-on declares no purposes for its messages"
			}
			out = append(out, delegations.Connection{Default: w.Default, Channels: w.Channels, Binding: w.Binding})
			continue
		}
		if len(w.Purposes) == 0 {
			return nil, "Choose what each connection is for"
		}
		var purposes []string
		for _, p := range w.Purposes {
			if !slices.Contains(declared, p) {
				return nil, "That is not a purpose of this add-on"
			}
			if slices.Contains(purposes, p) {
				return nil, "A purpose is chosen twice for one connection"
			}
			purposes = append(purposes, p)
		}
		out = append(out, delegations.Connection{Default: w.Default, Channels: w.Channels, Binding: w.Binding, Purposes: purposes})
	}
	return out, ""
}

// checkRoles checks the roles given to the chosen agents: declared ones, each
// on one agent at most.
func checkRoles(wanted []DelegationAgentChoice, declared []string) string {
	held := map[string]bool{}
	for _, w := range wanted {
		mine := map[string]bool{}
		for _, r := range w.Roles {
			switch {
			case !slices.Contains(declared, r):
				return "That is not a role of this add-on"
			case mine[r]:
				return "A role is given twice to one agent"
			case held[r]:
				return "A role is given to one agent only"
			}
			mine[r], held[r] = true, true
		}
	}
	return ""
}

// Preserve fields that an older editor omits. A saved channel may have
// disappeared. Keep it for repair, but never accept it as a new grant.
func mergeDestinations(want []DelegationConnection, stored []delegations.Connection, list []DelegationBindingOption, defaults bool) string {
	for i := range want {
		w := &want[i]
		var old delegations.Connection
		for _, c := range stored {
			if c.Binding == w.Binding {
				old = c
				break
			}
		}
		if w.Default == nil {
			w.Default = old.Default
			if defaults && old.Binding == "" {
				w.Default = new(bool)
			}
		}
		if w.Channels == nil {
			w.Channels = old.Channels
		}
		j := slices.IndexFunc(list, func(b DelegationBindingOption) bool { return b.ID == w.Binding })
		if j < 0 {
			return "That is not one of your connections"
		}
		b := list[j]
		if b.Unavailable && old.Binding == "" {
			return "This connection cannot receive messages"
		}
		if len(w.Channels) > connectors.MaxChannels {
			return "Choose channels that the bot of this connection may post to"
		}
		for n, id := range w.Channels {
			if id == "" || slices.Contains(w.Channels[:n], id) {
				return "Choose each channel once"
			}
			if slices.Contains(old.Channels, id) {
				continue
			}
			if b.Unavailable || !b.Enabled || !slices.ContainsFunc(b.Channels, func(ch DelegationChannel) bool { return ch.ID == id }) {
				return "Choose channels that the bot of this connection may post to"
			}
		}
	}
	return ""
}
