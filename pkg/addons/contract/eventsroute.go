// SPDX-License-Identifier: MIT
package contract

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"
)

// The ops of the add-on route "/events". The host calls the route with no
// user behind the call, as it calls "/connector": the bearer credential of
// the incarnation is its authority, and the host sets every field of the
// request. Only an add-on that implements EventsRuntime has the route.
const (
	// EventsDescribeOp asks for the fields a person defined in the add-on
	// (EventDeclaration.DynamicFields) and the values of the setup choices
	// that take them from describe.
	EventsDescribeOp = "events.describe"
	// EventsPollOp asks for the events of a watched declaration
	// (DetectWatch) that happened after Cursor.
	EventsPollOp = "events.poll"
)

// Limits of the /events route.
const (
	// MaxPollEvents is the most events one poll returns. An add-on that has
	// more returns the oldest ones and a cursor after the last of them.
	MaxPollEvents = 50
	// MaxEventCursor bounds the cursor, in bytes.
	MaxEventCursor = 1024
	// MaxEventDedupe bounds the dedupe key of an event, emitted or polled.
	MaxEventDedupe = 200
	// MaxEventRetryAfter bounds RetryAfter: a day.
	MaxEventRetryAfter = 86400
	// MaxEventSetupValue bounds one value of a request's setup.
	MaxEventSetupValue = 500
)

// EventsTimeout is how long one call of the /events route may run.
const EventsTimeout = 30 * time.Second

// EventsRequest is the body of the host's call to the add-on route "/events".
type EventsRequest struct {
	// Op is EventsDescribeOp, EventsPollOp or EventsDeliverOp.
	Op string `json:"op"`
	// Type is a declared event type of the add-on.
	Type string `json:"type"`
	// Binding is the connection a start chose for a setup item of type
	// SetupConnection, empty when the event needs none.
	Binding string `json:"binding,omitempty"`
	// Setup holds the values a start chose, by setup name.
	Setup map[string]string `json:"setup,omitempty"`
	// Cursor is the cursor of the last poll, empty for the first poll of a
	// start. The add-on must answer the first poll with its current cursor
	// and no events, so that switching a start on never replays a backlog.
	Cursor string `json:"cursor,omitempty"`
	// Credential is the secret of Binding, set by the host alone. An add-on
	// never stores or logs it.
	Credential string `json:"credential,omitempty"`
	// Language is the language of the labels a describe returns, a BCP 47
	// tag; empty is English. An add-on may return every language instead.
	Language string `json:"language,omitempty"`
	// Resources are the resources the connection of Binding lists, set by the
	// host alone: an add-on that holds its tools to such a list holds the
	// setup of an event to it too.
	Resources []string `json:"resources,omitempty"`
	// Event is the event of a delivery (EventsDeliverOp), set by the host
	// alone. Feature level 21.
	Event *DeliveredEvent `json:"event,omitempty"`
}

// PolledEvent is one event a poll returns. DedupeKey is stable for one
// change of the source: the host drops a repeat of it.
type PolledEvent struct {
	Payload   json.RawMessage `json:"payload" swaggertype:"object"`
	DedupeKey string          `json:"dedupe_key"`
}

// EventsResponse is the answer of the add-on route "/events".
type EventsResponse struct {
	// describe: the dynamic fields, and the values of each setup choice that
	// takes them from describe, by setup name.
	Fields  []EventField             `json:"fields,omitempty"`
	Choices map[string][]EventChoice `json:"choices,omitempty"`
	// poll: the events after the request's cursor, oldest first, and the
	// cursor after the last of them (the same cursor when nothing changed).
	Events []PolledEvent `json:"events,omitempty"`
	Cursor string        `json:"cursor,omitempty"`
	// RetryAfter asks the host to wait this many seconds before the next
	// poll, such as when the service's quota is spent.
	RetryAfter int `json:"retry_after,omitempty"`
	// Reset says that the source lost its place (the cursor is no longer
	// valid), so changes may have been missed: Cursor is the current one and
	// there are no events. The host tells the owner.
	Reset bool `json:"reset,omitempty"`
}

// EventsRuntime is a runtime that serves the /events route. An add-on that
// declares an event with DetectWatch or a describe implements it.
type EventsRuntime interface {
	Events(ctx context.Context, req EventsRequest) (EventsResponse, error)
}

// Validate checks a request against the declaration of its type.
func (r EventsRequest) Validate(d EventDeclaration) error {
	switch r.Op {
	case EventsDescribeOp:
		if !d.Describes() {
			return fmt.Errorf("the event %s has nothing to describe", d.Type)
		}
	case EventsPollOp:
		if d.Detection() != DetectWatch {
			return fmt.Errorf("the event %s is not watched", d.Type)
		}
	default:
		return fmt.Errorf("unknown events op %q", r.Op)
	}
	if r.Type != d.Type {
		return fmt.Errorf("the request names another event type")
	}
	if len(r.Cursor) > MaxEventCursor {
		return fmt.Errorf("the cursor is larger than %d bytes", MaxEventCursor)
	}
	for k, v := range r.Setup {
		i := indexSetup(d.Setup, k)
		if i < 0 {
			return fmt.Errorf("the event has no setup %q", k)
		}
		if len(v) > MaxEventSetupValue || hasControl(v) {
			return fmt.Errorf("setup %q: the value is not valid", k)
		}
	}
	return nil
}

// ValidEventDedupe reports whether key can be the dedupe key of an event:
// at most MaxEventDedupe bytes and no control characters. The empty key, which
// an emitted event may have and a polled one may not, passes.
func ValidEventDedupe(key string) bool { return len(key) <= MaxEventDedupe && !hasControl(key) }

func hasControl(s string) bool {
	return strings.ContainsFunc(s, func(r rune) bool { return r < 0x20 || r == 0x7f })
}

func indexSetup(ss []EventSetup, name string) int {
	for i, s := range ss {
		if s.Name == name {
			return i
		}
	}
	return -1
}

// Validate checks the answer of the add-on to req, against the declaration of
// the event. A polled payload must match the declared fields like an emitted
// one.
func (r EventsResponse) Validate(req EventsRequest, d EventDeclaration) error {
	if r.RetryAfter < 0 || r.RetryAfter > MaxEventRetryAfter {
		return fmt.Errorf("retry_after must be 0 to %d", MaxEventRetryAfter)
	}
	switch req.Op {
	case EventsDescribeOp:
		if len(r.Events) > 0 || r.Cursor != "" {
			return fmt.Errorf("a describe returns no events")
		}
		if len(r.Fields) > 0 && !d.DynamicFields {
			return fmt.Errorf("the event declares no dynamic fields")
		}
		if err := ValidateEventFields(r.Fields); err != nil {
			return err
		}
		for _, f := range r.Fields {
			for _, g := range d.Fields {
				if f.Path == g.Path {
					return fmt.Errorf("field %q: a dynamic field must not repeat a declared one", f.Path)
				}
			}
		}
		for name, cs := range r.Choices {
			i := indexSetup(d.Setup, name)
			if i < 0 || d.Setup[i].From != SetupFromDescribe {
				return fmt.Errorf("setup %q does not take values from describe", name)
			}
			if err := ValidEventChoices(cs); err != nil {
				return fmt.Errorf("setup %q: %w", name, err)
			}
		}
	case EventsDeliverOp:
		if len(r.Fields) > 0 || len(r.Choices) > 0 || len(r.Events) > 0 || r.Cursor != "" {
			return fmt.Errorf("a delivery returns nothing but retry_after")
		}
	case EventsPollOp:
		if len(r.Fields) > 0 || len(r.Choices) > 0 {
			return fmt.Errorf("a poll returns no fields")
		}
		if r.Cursor == "" || len(r.Cursor) > MaxEventCursor {
			return fmt.Errorf("a poll returns a cursor of 1 to %d bytes", MaxEventCursor)
		}
		if req.Cursor == "" && len(r.Events) > 0 {
			return fmt.Errorf("the first poll must return no events")
		}
		if r.Reset && len(r.Events) > 0 {
			return fmt.Errorf("a reset returns no events")
		}
		if len(r.Events) > MaxPollEvents {
			return fmt.Errorf("a poll returns at most %d events", MaxPollEvents)
		}
		seen := map[string]bool{}
		for i, ev := range r.Events {
			k := ev.DedupeKey
			if k == "" || !ValidEventDedupe(k) || seen[k] {
				return fmt.Errorf("event %d: a polled event needs a short unique dedupe_key", i)
			}
			seen[k] = true
			p := bytes.TrimSpace(ev.Payload)
			if err := ValidateEventPayload(d, p); err != nil {
				return fmt.Errorf("event %d: %w", i, err)
			}
		}
	default:
		return fmt.Errorf("unknown events op %q", req.Op)
	}
	return nil
}
