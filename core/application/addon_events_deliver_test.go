package application

import (
	"encoding/json"
	"fmt"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/mudler/LocalAI/core/services/addons/hostops"
	"github.com/mudler/LocalAI/pkg/addons/contract"
)

var _ = Describe("delivered add-on events", func() {
	// The same change, delivered again, has the same ID, so the subscriber
	// drops the repeat; the event is valid for a subscriber of its type.
	It("are stable for one change", func() {
		c := hostops.EmitCall{AddonID: "calendar", OwnerID: "u1", ChatID: "chat1", Type: "calendar.event.created", DedupeKey: "42",
			Payload: json.RawMessage(`{"event":{"id":"42"}}`)}
		a := deliveredEvent(c, time.Unix(1, 0))
		b := deliveredEvent(c, time.Unix(2, 0))
		Expect(b.ID).To(Equal(a.ID))
		Expect(a.Trace).To(Equal(a.ID))
		Expect(a.Hops).To(BeZero())
		Expect(a.ReplyTo).To(Equal("chat1"))
		Expect(a.Source).To(Equal("calendar"))
		c.DedupeKey = "43"
		Expect(deliveredEvent(c, time.Unix(1, 0)).ID).NotTo(Equal(a.ID), "two changes share an ID")
		m := contract.Manifest{ID: "notes", Capabilities: contract.Capabilities{Subscribes: []contract.EventSubscription{{Type: c.Type}}}}
		Expect((contract.EventsRequest{Op: contract.EventsDeliverOp, Type: a.Type, Event: &a}).ValidateDelivery(m)).To(Succeed())
	})

	// An event emitted in a call that an event caused continues its chain, and
	// a loop of two add-ons that react to one another ends at the hop cap: each
	// delivery runs at the next hop (as the runtime client records it), and an
	// event at the cap is not delivered.
	It("end a loop at the cap", func() {
		c := hostops.EmitCall{AddonID: "a", OwnerID: "u1", Type: "a.thing.created", DedupeKey: "1", Payload: json.RawMessage(`{"id":"1"}`)}
		ev := deliveredEvent(c, time.Unix(1, 0))
		first := ev.Trace
		deliveries := 0
		for ev.Hops < contract.MaxDeliveryHops {
			deliveries++
			Expect(deliveries).To(BeNumerically("<=", 100), "the loop does not end")
			// The subscriber reacts under the operation of the delivery.
			chain := contract.EventChain{Trace: ev.Trace, Hops: ev.Hops}.Next()
			if c.AddonID == "a" {
				c.AddonID, c.Type = "b", "b.thing.created"
			} else {
				c.AddonID, c.Type = "a", "a.thing.created"
			}
			c.DedupeKey = fmt.Sprint(deliveries)
			c.Chain = chain
			ev = deliveredEvent(c, time.Unix(1, 0))
			Expect(ev.Trace).To(Equal(first), "the chain lost its trace")
		}
		Expect(deliveries).To(BeNumerically("==", contract.MaxDeliveryHops))
	})

	// A forged or broken chain on an emit starts no chain and cannot lower the
	// hops of a real one.
	It("ignore an invalid chain", func() {
		c := hostops.EmitCall{AddonID: "a", OwnerID: "u1", Type: "a.thing.created", DedupeKey: "1", Payload: json.RawMessage(`{"id":"1"}`),
			Chain: contract.EventChain{Trace: "x", Hops: -3}}
		ev := deliveredEvent(c, time.Unix(1, 0))
		Expect(ev.Hops).To(BeZero())
		Expect(ev.Trace).To(Equal(ev.ID))
	})

	// The bound on the deliveries to one subscriber holds whatever the chain.
	It("are bounded per subscriber", func() {
		var l deliveryLimiter
		now := time.Unix(100, 0)
		for i := range deliveryRateMax {
			Expect(l.allow("u1", "b", now)).To(BeTrue(), "delivery %d refused", i)
		}
		Expect(l.allow("u1", "b", now.Add(time.Second))).To(BeFalse(), "the bound did not hold")
		Expect(l.allow("u1", "c", now)).To(BeTrue(), "another subscriber was bounded")
		Expect(l.allow("u2", "b", now)).To(BeTrue(), "another owner was bounded")
		Expect(l.allow("u1", "b", now.Add(deliveryRateWindow))).To(BeTrue(), "the window did not end")
	})
})
