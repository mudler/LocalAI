// SPDX-License-Identifier: MIT
package contract

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"time"
)

// An add-on can react to the events of other add-ons: it lists the types in
// Capabilities.Subscribes (feature level 21), and the host calls its /events
// route with the op events.deliver for each event of those types that the
// owner's data produces. The install grant "React to events" is the host
// operation EventsSubscribeOp; without it nothing is delivered.
const (
	// EventsDeliverOp is the op of the /events route that hands an event to
	// an add-on that subscribes to its type.
	EventsDeliverOp = "events.deliver"
	// EventsSubscribeOp is the name of the install grant that lets the host
	// deliver events to the add-on. An add-on with Subscribes lists it in
	// hostOperations.
	EventsSubscribeOp = "events.subscribe"
)

// Limits of the subscriptions and the deliveries.
const (
	// MaxSubscriptions is the most event types one add-on subscribes to.
	MaxSubscriptions = 32
	// MaxDeliveryHops is the most deliveries in a row that one first event
	// may cause: an event emitted while an add-on handles a delivery has one
	// hop more than the delivered one, and the host does not deliver an
	// event past this cap.
	MaxDeliveryHops = 8
	// MaxEventID bounds the ID of a delivered event and its trace.
	MaxEventID = 200
	// DeliverTimeout is how long one delivery may run.
	DeliverTimeout = 30 * time.Second
)

// EventSubscription is one event type an add-on reacts to.
type EventSubscription struct {
	// Type is the event type of another add-on, such as
	// calendar.event.created.
	Type string `json:"type"`
}

// DeliveredEvent is one event that the host hands to a subscribed add-on.
// The host sets every field. The delivery is at least once: an add-on uses ID
// to drop a repeat.
type DeliveredEvent struct {
	// ID names this event; the same event delivered again has the same ID.
	ID string `json:"id"`
	// Type is the event type, Source the add-on that reported it.
	Type   string `json:"type"`
	Source string `json:"source"`
	// Owner is the user whose data the event is about.
	Owner string `json:"owner"`
	// Occurred is when the host took the event.
	Occurred time.Time `json:"occurred"`
	// Payload is the payload of the event, checked against the declaration
	// of the source.
	Payload json.RawMessage `json:"payload" swaggertype:"object"`
	// ReplyTo is the chat the change was made from, empty when there is
	// none. An add-on may name it in a later call of the host.
	ReplyTo string `json:"reply_to,omitempty"`
	// Trace is the ID of the first event of a chain of deliveries, and Hops
	// how many deliveries came before this one in the chain.
	Trace string `json:"trace"`
	Hops  int    `json:"hops"`
	// OperationID is the operation under which the add-on may call
	// events.emit while it handles this delivery, and nothing else. The host
	// sets it for each attempt: an event emitted under it is one hop further
	// in the chain, so the host can stop a loop of add-ons that react to one
	// another.
	OperationID string `json:"operation_id,omitempty"`
}

// EventChain is where a call of an add-on stands in a chain of reactions:
// Trace is the ID of the first event, and Hops the hops that an event emitted
// in the call has. The zero value is a call that no event caused, such as a
// person's own call.
type EventChain struct {
	Trace string `json:"trace"`
	Hops  int    `json:"hops"`
}

// Caused reports whether an event caused the call.
func (c EventChain) Caused() bool { return c.Trace != "" }

// Valid reports whether the chain is the zero value or a short trace with
// a count of hops the host could have made.
func (c EventChain) Valid() bool {
	if !c.Caused() {
		return c.Hops == 0
	}
	return validEventID(c.Trace) && c.Hops > 0 && c.Hops <= MaxChainHops
}

// MaxChainHops bounds the hops a chain may record. It is above both caps
// (MaxDeliveryHops for deliveries, the cap of the automations), so a chain
// past a cap still says so.
const MaxChainHops = 64

// Next is the chain of a call that the event of chain c (with hops c.Hops)
// caused: its events are one hop further.
func (c EventChain) Next() EventChain {
	return EventChain{Trace: c.Trace, Hops: min(c.Hops+1, MaxChainHops)}
}

type eventChainKey struct{}

// WithEventChain returns a context whose add-on calls stand at chain c: the
// events they emit carry its trace and hops. Only host code sets it.
func WithEventChain(ctx context.Context, c EventChain) context.Context {
	return context.WithValue(ctx, eventChainKey{}, c)
}

// EventChainFrom returns the chain in ctx, or the zero chain.
func EventChainFrom(ctx context.Context) EventChain {
	c, _ := ctx.Value(eventChainKey{}).(EventChain)
	if !c.Valid() {
		return EventChain{}
	}
	return c
}

// SubscribesTo reports whether the manifest subscribes to the event type.
func (m Manifest) SubscribesTo(typ string) bool {
	return slices.ContainsFunc(m.Capabilities.Subscribes, func(s EventSubscription) bool { return s.Type == typ })
}

// GrantsSubscribe reports whether the manifest asks for the install grant of
// the subscriptions.
func (m Manifest) GrantsSubscribe() bool {
	h := m.Capabilities.HostOperations
	return h != nil && (slices.Contains(h.Required, EventsSubscribeOp) || slices.Contains(h.Optional, EventsSubscribeOp))
}

// validateSubscriptions checks Capabilities.Subscribes of the add-on id: the
// types are well formed, unique, of another add-on (an add-on never wakes
// itself), the add-on has a service to receive them and it asks for the
// grant.
func validateSubscriptions(id string, c Capabilities, m Manifest) error {
	if len(c.Subscribes) == 0 {
		return nil
	}
	if len(c.Subscribes) > MaxSubscriptions {
		return fmt.Errorf("an add-on subscribes to at most %d event types", MaxSubscriptions)
	}
	if !c.Service {
		return fmt.Errorf("subscribes needs the service capability: the host delivers events to the add-on's /events route")
	}
	if !m.GrantsSubscribe() {
		return fmt.Errorf("subscribes needs the host operation %s in hostOperations", EventsSubscribeOp)
	}
	seen := map[string]bool{}
	for _, s := range c.Subscribes {
		if len(s.Type) > MaxEventTypeLen || !eventTypeRE.MatchString(s.Type) {
			return fmt.Errorf("subscription %q: the type must be dot-separated lower-case words", s.Type)
		}
		if strings.HasPrefix(s.Type, id+".") {
			return fmt.Errorf("subscription %q: an add-on does not subscribe to its own events", s.Type)
		}
		if seen[s.Type] {
			return fmt.Errorf("subscription %q: the type is listed twice", s.Type)
		}
		seen[s.Type] = true
	}
	return nil
}

// ValidateDelivery checks a request of the op EventsDeliverOp against the
// manifest of the add-on it goes to.
func (r EventsRequest) ValidateDelivery(m Manifest) error {
	if r.Op != EventsDeliverOp {
		return fmt.Errorf("not a delivery")
	}
	e := r.Event
	if e == nil {
		return fmt.Errorf("a delivery carries an event")
	}
	if r.Type != e.Type || !m.SubscribesTo(e.Type) {
		return fmt.Errorf("the add-on does not subscribe to %s", e.Type)
	}
	if e.Source == m.ID {
		return fmt.Errorf("an add-on is never woken by its own event")
	}
	if !validEventID(e.ID) || !validEventID(e.Trace) {
		return fmt.Errorf("the event needs a short id and trace")
	}
	if e.Hops < 0 || e.Hops >= MaxDeliveryHops {
		return fmt.Errorf("the event went through %d deliveries, the most is %d", e.Hops, MaxDeliveryHops)
	}
	if e.OperationID != "" && !validEventID(e.OperationID) {
		return fmt.Errorf("the operation of the delivery is not valid")
	}
	p := bytes.TrimSpace(e.Payload)
	if len(p) == 0 || p[0] != '{' || len(p) > MaxEventPayload || !json.Valid(p) {
		return fmt.Errorf("the payload must be a JSON object of at most %d bytes", MaxEventPayload)
	}
	if r.Binding != "" || r.Cursor != "" || r.Credential != "" || len(r.Setup) > 0 {
		return fmt.Errorf("a delivery carries no binding, setup, cursor or credential")
	}
	return nil
}

func validEventID(s string) bool {
	return s != "" && len(s) <= MaxEventID && !hasControl(s)
}
