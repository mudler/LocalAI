// SPDX-License-Identifier: MIT
package hostops

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"

	"github.com/mudler/LocalAI/core/privacy"
	"github.com/mudler/LocalAI/pkg/addons/contract"
)

// EmitCall is one events.emit call as the host knows it. Who caused the
// change comes from the host's record of the live call (the actor, the chat
// and the credential), never from the arguments.
type EmitCall struct {
	AddonID string
	// OwnerID is the user whose data changed: the actor of the live call.
	OwnerID string
	// ChatID is the chat the live call was made for, "" for a call of the
	// add-on's page.
	ChatID string
	// CredentialID is the credential of the live call; a paired client's
	// starts with contract.ClientCredentialPrefix.
	CredentialID string
	// Mode is the mode of the actor of the live call.
	Mode      string
	Type      string
	DedupeKey string
	Payload   json.RawMessage
	// Chain is where the live call stands in a chain of reactions (see
	// contract.EventChain): the event carries its trace and hops. It comes
	// from the host's record of the call, never from the arguments.
	Chain contract.EventChain
	// Privacy is the privacy level of the live call (Call.Privacy).
	Privacy privacy.Level
}

// EventHost takes the events of add-ons. ErrBadRequest from it is a refusal
// the add-on can fix (an undeclared type, a payload the declaration cannot
// read); any other error is an outage.
type EventHost interface {
	Emit(ctx context.Context, c EmitCall) error
}

// RegisterEvents registers events.emit. It runs under any envelope of a live
// call, because an add-on reports a change from whichever tool made it, a page
// tool of the read class included.
func RegisterEvents(b *Broker, h EventHost) error {
	if h == nil {
		return nil
	}
	return b.Register(Spec{Op: contract.EventsEmitOp, Scope: "read", Feature: featureChats, Handler: func(ctx context.Context, c Call) (json.RawMessage, error) {
		if c.Actor.UserID == "" {
			return nil, fmt.Errorf("%w: no owner", ErrForbidden)
		}
		var a struct {
			Type      string          `json:"type"`
			Payload   json.RawMessage `json:"payload"`
			DedupeKey string          `json:"dedupe_key"`
		}
		dec := json.NewDecoder(bytes.NewReader(c.Arguments))
		dec.DisallowUnknownFields()
		if err := dec.Decode(&a); err != nil {
			return nil, fmt.Errorf("%w: arguments", ErrBadRequest)
		}
		p := bytes.TrimSpace(a.Payload)
		switch {
		case a.Type == "" || len(a.Type) > contract.MaxEventTypeLen:
			return nil, fmt.Errorf("%w: type", ErrBadRequest)
		case len(p) == 0 || p[0] != '{' || !json.Valid(p):
			return nil, fmt.Errorf("%w: payload must be a JSON object", ErrBadRequest)
		case len(p) > contract.MaxEventPayload:
			return nil, fmt.Errorf("%w: payload is larger than %d bytes", ErrBadRequest, contract.MaxEventPayload)
		case !contract.ValidEventDedupe(a.DedupeKey):
			return nil, fmt.Errorf("%w: dedupe_key", ErrBadRequest)
		}
		err := h.Emit(ctx, EmitCall{AddonID: c.AddonID, OwnerID: c.Actor.UserID, ChatID: c.ChatID, CredentialID: c.Actor.CredentialID,
			Mode: c.Actor.Mode, Type: a.Type, DedupeKey: a.DedupeKey, Payload: p, Chain: c.Chain, Privacy: c.Privacy})
		if err != nil {
			return nil, err
		}
		return json.RawMessage(`{"ok":true}`), nil
	}})
}
