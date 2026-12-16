// SPDX-License-Identifier: MIT
package contract

import (
	"encoding/json"
	"strings"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

var _ = Describe("Subscriptions (feature level 21)", func() {
	subscriber := func(types ...string) Manifest {
		m, err := ParseManifest(fixture())
		Expect(err).NotTo(HaveOccurred())
		m.FeatureLevel = ActionsFeatureLevel
		m.Capabilities.HostOperations = &HostOperations{Optional: []string{EventsSubscribeOp}}
		for _, t := range types {
			m.Capabilities.Subscribes = append(m.Capabilities.Subscribes, EventSubscription{Type: t})
		}
		return m
	}

	It("accepts the event types of other add-ons", func() {
		m := subscriber("calendar.event.created", "contacts.contact.updated")
		Expect(ValidateManifest(m, compatible())).To(Succeed())
		Expect(m.SubscribesTo("calendar.event.created")).To(BeTrue())
		Expect(m.SubscribesTo("calendar.event.deleted")).To(BeFalse())
	})

	It("refuses its own events, a repeat, a bad type, no service, no grant and a low level", func() {
		Expect(ValidateManifest(subscriber("sample.thing.created"), compatible())).To(MatchError(ContainSubstring("its own events")))
		Expect(ValidateManifest(subscriber("calendar.event.created", "calendar.event.created"), compatible())).To(MatchError(ContainSubstring("twice")))
		Expect(ValidateManifest(subscriber("Calendar"), compatible())).To(MatchError(ContainSubstring("lower-case")))
		m := subscriber("calendar.event.created")
		m.Capabilities.Service = false
		Expect(ValidateManifest(m, compatible())).NotTo(Succeed())
		m = subscriber("calendar.event.created")
		m.Capabilities.HostOperations = nil
		Expect(ValidateManifest(m, compatible())).To(MatchError(ContainSubstring(EventsSubscribeOp)))
		m = subscriber("calendar.event.created")
		m.FeatureLevel = ActionsFeatureLevel - 1
		Expect(ValidateManifest(m, compatible())).To(MatchError(ContainSubstring("must declare featureLevel 21")))
	})

	It("checks a delivery against the manifest it goes to", func() {
		m := subscriber("calendar.event.created")
		ev := &DeliveredEvent{ID: "e1", Type: "calendar.event.created", Source: "calendar", Owner: "u1", Occurred: time.Now(),
			Payload: json.RawMessage(`{"event":{"id":"1"}}`), Trace: "e1"}
		req := EventsRequest{Op: EventsDeliverOp, Type: ev.Type, Event: ev}
		Expect(req.ValidateDelivery(m)).To(Succeed())

		other := *ev
		other.Type = "calendar.event.deleted"
		Expect(EventsRequest{Op: EventsDeliverOp, Type: other.Type, Event: &other}.ValidateDelivery(m)).To(MatchError(ContainSubstring("does not subscribe")))
		self := *ev
		self.Source = m.ID
		Expect(EventsRequest{Op: EventsDeliverOp, Type: ev.Type, Event: &self}.ValidateDelivery(m)).To(MatchError(ContainSubstring("own event")))
		deep := *ev
		deep.Hops = MaxDeliveryHops
		Expect(EventsRequest{Op: EventsDeliverOp, Type: ev.Type, Event: &deep}.ValidateDelivery(m)).To(MatchError(ContainSubstring("deliveries")))
		noID := *ev
		noID.ID = strings.Repeat("x", MaxEventID+1)
		Expect(EventsRequest{Op: EventsDeliverOp, Type: ev.Type, Event: &noID}.ValidateDelivery(m)).NotTo(Succeed())
		withCred := req
		withCred.Credential = "secret"
		Expect(withCred.ValidateDelivery(m)).NotTo(Succeed())

		Expect(EventsResponse{}.Validate(req, EventDeclaration{})).To(Succeed())
		Expect(EventsResponse{Cursor: "c"}.Validate(req, EventDeclaration{})).NotTo(Succeed())
	})
})
