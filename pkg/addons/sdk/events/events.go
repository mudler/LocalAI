// SPDX-License-Identifier: MIT

// Package events is the add-on side of typed events (manifest feature level
// 16). An Emitter reports a change the add-on made with the events.emit host
// operation. A Watcher serves the /events route: it describes dynamic fields
// and setup choices, and answers the host's polls for changes made outside
// LocalAI. Both check every payload against the manifest's declaration before
// it leaves the add-on, so a mistake shows in the add-on's own tests.
package events

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/mudler/LocalAI/pkg/addons/contract"
	"github.com/mudler/LocalAI/pkg/addons/sdk/protocol"
)

// ErrUndeclared says that the manifest declares no event of the type.
var ErrUndeclared = errors.New("the manifest declares no such event type")

// HostOps calls a host operation for a live call. *hostclient.Client is one.
type HostOps interface {
	Do(ctx context.Context, operationID, op string, args, out any) error
}

// Emitter reports the events an add-on emits itself (DetectEmit).
type Emitter struct {
	decls []contract.EventDeclaration
	host  HostOps
}

// NewEmitter returns an Emitter for the declarations of the manifest. A nil
// host checks the payloads and sends nothing, which suits a test.
func NewEmitter(decls []contract.EventDeclaration, host HostOps) *Emitter {
	return &Emitter{decls: decls, host: host}
}

// Check marshals payload and checks it against the declaration of typ. It is
// what Emit checks before it sends.
func (e *Emitter) Check(typ string, payload any) (json.RawMessage, error) {
	d, ok := contract.Capabilities{Events: e.decls}.FindEvent(typ)
	if !ok {
		return nil, fmt.Errorf("%w: %s", ErrUndeclared, typ)
	}
	raw, err := json.Marshal(payload)
	if err != nil {
		return nil, err
	}
	if err := contract.ValidateEventPayload(d, raw); err != nil {
		return nil, err
	}
	return raw, nil
}

// Emit reports one event for the live call operationID. dedupe is stable for
// one change: the host drops a repeat. The host refuses an event outside a
// live call, so an add-on emits from the tool that made the change.
func (e *Emitter) Emit(ctx context.Context, operationID, typ string, payload any, dedupe string) error {
	_, err := e.Report(ctx, operationID, typ, payload, dedupe, false)
	return err
}

// Report is Emit for a reminder source (manifest feature level 30). state
// reports a thing as it is now: the host updates its reminder records and
// starts nothing. The result says in Reminders what happened to those records:
// empty when stored or not a reminder source, contract.RemindersSkipped to
// report the thing again later, or contract.RemindersFull, which a retry does
// not change.
func (e *Emitter) Report(ctx context.Context, operationID, typ string, payload any, dedupe string, state bool) (contract.EventsEmitResult, error) {
	var out contract.EventsEmitResult
	raw, err := e.Check(typ, payload)
	if err != nil || e.host == nil {
		return out, err
	}
	args := contract.EventsEmitRequest{Type: typ, Payload: raw, DedupeKey: dedupe, State: state}
	err = e.host.Do(ctx, operationID, contract.EventsEmitOp, args, &out)
	return out, err
}

// Event is one change a source found.
type Event struct {
	// Payload is marshalled to the JSON object of the event.
	Payload any
	// DedupeKey is stable for one change of the source.
	DedupeKey string
	// Cursor is the cursor just after this event. The Watcher needs it only
	// when a poll finds more than contract.MaxPollEvents events: it returns
	// the oldest ones and the cursor after the last of them, and the next
	// poll goes on from there.
	Cursor string
}

// Batch is what one poll of a source found, oldest first.
type Batch struct {
	Events []Event
	// Cursor is the cursor after the last event, or the request's cursor
	// when nothing changed. Empty means unchanged.
	Cursor string
	// RetryAfter asks the host to wait this many seconds before the next
	// poll.
	RetryAfter int
	// Reset says that the cursor was no longer valid: Cursor is the current
	// one, there are no events, and changes may have been missed.
	Reset bool
}

// Source finds the events of one watched type, or describes one type.
type Source struct {
	// Current returns the cursor of the source now, without events. The
	// Watcher calls it for the first poll of a start, so switching a start
	// on never replays what happened before.
	Current func(ctx context.Context, req contract.EventsRequest) (string, error)
	// Poll returns the events after cursor.
	Poll func(ctx context.Context, req contract.EventsRequest, cursor string) (Batch, error)
	// Describe returns the dynamic fields and the values of the setup
	// choices that take them from describe.
	Describe func(ctx context.Context, req contract.EventsRequest) (contract.EventsResponse, error)
}

// Watcher serves the /events route. An add-on runtime embeds it, so that it
// implements contract.EventsRuntime.
type Watcher struct {
	decls   []contract.EventDeclaration
	sources map[string]Source
	// The subscriptions of the add-on (feature level 21), set by OnDeliver.
	self    contract.Manifest
	deliver func(ctx context.Context, e contract.DeliveredEvent) error
}

// OnDeliver sets the handler of the events of other add-ons that the
// manifest subscribes to (capabilities.subscribes). addonID is the add-on's
// own ID. The host delivers at least once: the handler drops an event whose
// ID it has seen. An error asks the host to deliver the event again later.
func (w *Watcher) OnDeliver(addonID string, subs []contract.EventSubscription, f func(ctx context.Context, e contract.DeliveredEvent) error) {
	w.self = contract.Manifest{ID: addonID, Capabilities: contract.Capabilities{Subscribes: subs}}
	w.deliver = f
}

// NewWatcher returns a Watcher for the declarations of the manifest.
func NewWatcher(decls []contract.EventDeclaration) *Watcher {
	return &Watcher{decls: decls, sources: map[string]Source{}}
}

// Handle sets the source of a declared type. A watched type needs Current
// and Poll, a type that describes needs Describe.
func (w *Watcher) Handle(typ string, s Source) error {
	d, ok := contract.Capabilities{Events: w.decls}.FindEvent(typ)
	if !ok {
		return fmt.Errorf("%w: %s", ErrUndeclared, typ)
	}
	if d.Detection() == contract.DetectWatch && (s.Current == nil || s.Poll == nil) {
		return fmt.Errorf("the watched event %s needs Current and Poll", typ)
	}
	if d.Describes() && s.Describe == nil {
		return fmt.Errorf("the event %s needs Describe", typ)
	}
	w.sources[typ] = s
	return nil
}

var _ contract.EventsRuntime = (*Watcher)(nil)

// Events answers one call of the /events route. A request the declaration
// does not allow is a bad request; an answer that breaks the contract is an
// error of the add-on, never sent.
func (w *Watcher) Events(ctx context.Context, req contract.EventsRequest) (contract.EventsResponse, error) {
	if req.Op == contract.EventsDeliverOp {
		if w.deliver == nil {
			return contract.EventsResponse{}, protocol.ErrNotFound
		}
		if err := req.ValidateDelivery(w.self); err != nil {
			return contract.EventsResponse{}, fmt.Errorf("%w: %v", protocol.ErrBadRequest, err)
		}
		return contract.EventsResponse{}, w.deliver(ctx, *req.Event)
	}
	d, ok := contract.Capabilities{Events: w.decls}.FindEvent(req.Type)
	if !ok {
		return contract.EventsResponse{}, fmt.Errorf("%w: %s", protocol.ErrBadRequest, ErrUndeclared)
	}
	if err := req.Validate(d); err != nil {
		return contract.EventsResponse{}, fmt.Errorf("%w: %v", protocol.ErrBadRequest, err)
	}
	s, ok := w.sources[req.Type]
	if !ok {
		return contract.EventsResponse{}, protocol.ErrNotFound
	}
	var out contract.EventsResponse
	switch req.Op {
	case contract.EventsDescribeOp:
		r, err := s.Describe(ctx, req)
		if err != nil {
			return contract.EventsResponse{}, err
		}
		out = contract.EventsResponse{Fields: r.Fields, Choices: r.Choices, RetryAfter: r.RetryAfter}
	case contract.EventsPollOp:
		r, err := w.poll(ctx, s, req)
		if err != nil {
			return contract.EventsResponse{}, err
		}
		out = r
	}
	if err := out.Validate(req, d); err != nil {
		return contract.EventsResponse{}, fmt.Errorf("events: the answer breaks the contract: %w", err)
	}
	return out, nil
}

func (w *Watcher) poll(ctx context.Context, s Source, req contract.EventsRequest) (contract.EventsResponse, error) {
	if req.Cursor == "" {
		c, err := s.Current(ctx, req)
		if err != nil {
			return contract.EventsResponse{}, err
		}
		return contract.EventsResponse{Cursor: c}, nil
	}
	b, err := s.Poll(ctx, req, req.Cursor)
	if err != nil {
		return contract.EventsResponse{}, err
	}
	out := contract.EventsResponse{Cursor: b.Cursor, RetryAfter: b.RetryAfter, Reset: b.Reset}
	if out.Cursor == "" {
		out.Cursor = req.Cursor
	}
	evs := b.Events
	if len(evs) > contract.MaxPollEvents {
		evs = evs[:contract.MaxPollEvents]
		out.Cursor = evs[len(evs)-1].Cursor
		if out.Cursor == "" {
			return contract.EventsResponse{}, fmt.Errorf("events: a poll found more than %d events, and the last one returned has no cursor", contract.MaxPollEvents)
		}
	}
	for _, ev := range evs {
		raw, err := json.Marshal(ev.Payload)
		if err != nil {
			return contract.EventsResponse{}, err
		}
		out.Events = append(out.Events, contract.PolledEvent{Payload: raw, DedupeKey: ev.DedupeKey})
	}
	return out, nil
}

// EncodeCursor turns v into an opaque cursor: JSON in unpadded URL-safe
// base64. The cursor must fit contract.MaxEventCursor.
func EncodeCursor(v any) (string, error) {
	raw, err := json.Marshal(v)
	if err != nil {
		return "", err
	}
	c := base64.RawURLEncoding.EncodeToString(raw)
	if len(c) > contract.MaxEventCursor {
		return "", fmt.Errorf("events: the cursor is larger than %d bytes", contract.MaxEventCursor)
	}
	return c, nil
}

// DecodeCursor reads a cursor that EncodeCursor made into v.
func DecodeCursor(c string, v any) error {
	if len(c) > contract.MaxEventCursor {
		return fmt.Errorf("%w: the cursor is too large", protocol.ErrBadRequest)
	}
	raw, err := base64.RawURLEncoding.DecodeString(c)
	if err != nil {
		return fmt.Errorf("%w: the cursor is not valid", protocol.ErrBadRequest)
	}
	if err := json.Unmarshal(raw, v); err != nil {
		return fmt.Errorf("%w: the cursor is not valid", protocol.ErrBadRequest)
	}
	return nil
}
