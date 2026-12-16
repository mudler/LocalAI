// SPDX-License-Identifier: MIT
package runtime

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"

	"github.com/mudler/LocalAI/core/services/addons/hostops"
	"github.com/mudler/LocalAI/pkg/addons/contract"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

var _ = Describe("Idempotency key of an add-on call", func() {
	// recording is a client whose add-on records the idempotencyKey of each
	// request it gets, by route, and answers as an outage.
	recording := func(level uint64) (*Client, func(path string) (string, bool)) {
		var mu sync.Mutex
		got := map[string]*string{}
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			b, _ := io.ReadAll(r.Body)
			var wire struct {
				Request  map[string]json.RawMessage `json:"request"`
				Envelope struct {
					Request map[string]json.RawMessage `json:"request"`
				} `json:"envelope"`
			}
			_ = json.Unmarshal(b, &wire)
			req := wire.Request
			if req == nil {
				req = wire.Envelope.Request
			}
			mu.Lock()
			if raw, ok := req["idempotencyKey"]; ok {
				var k string
				_ = json.Unmarshal(raw, &k)
				got[r.URL.Path] = &k
			} else {
				got[r.URL.Path] = nil
			}
			mu.Unlock()
			http.Error(w, "unavailable", http.StatusServiceUnavailable)
		}))
		DeferCleanup(srv.Close)
		c, e := newClient(Registration{AddonID: "sample", Generation: 1, Endpoint: srv.URL}, strings.Repeat("a", 64), contract.DefaultLimits())
		Expect(e).NotTo(HaveOccurred())
		c.accept = true
		c.featureLevel = level
		return c, func(path string) (string, bool) {
			mu.Lock()
			defer mu.Unlock()
			k, ok := got[path]
			if !ok || k == nil {
				return "", false
			}
			return *k, true
		}
	}

	It("sends the key of the call to an add-on of feature level 21, and to no older one", func() {
		ctx := contract.WithIdempotencyKey(context.Background(), "wf:r1:s1:0")
		c, keyOf := recording(contract.ActionsFeatureLevel)
		_, _ = c.Read(ctx, envelope("read"))
		_, _ = c.Apply(ctx, envelope("apply"), contract.Revision{Schema: 1})
		for _, path := range []string{"/read", "/apply"} {
			got, sent := keyOf(path)
			Expect(sent).To(BeTrue(), path)
			Expect(got).To(Equal("wf:r1:s1:0"), path)
		}
		old, oldKeyOf := recording(contract.ActionsFeatureLevel - 1)
		_, _ = old.Read(ctx, envelope("read"))
		_, sent := oldKeyOf("/read")
		Expect(sent).To(BeFalse(), "the strict reader of an older SDK would refuse the field")
	})

	It("replaces a key that the caller put in the request", func() {
		c, keyOf := recording(contract.ActionsFeatureLevel)
		forged := envelope("read")
		forged.Request.IdempotencyKey = "forged"
		_, _ = c.Read(context.Background(), forged)
		_, sent := keyOf("/read")
		Expect(sent).To(BeFalse())
	})
})

var _ = Describe("Delivery of an event to a subscribed add-on", func() {
	client := func(level uint64, hits *int) *Client {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == "/events" {
				*hits++
			}
			_, _ = w.Write([]byte(`{}`))
		}))
		DeferCleanup(srv.Close)
		reg := Registration{AddonID: "sample", Generation: 1, Endpoint: srv.URL,
			Capabilities: contract.Capabilities{Service: true, Subscribes: []contract.EventSubscription{{Type: "calendar.event.created"}}}}
		c, e := newClient(reg, strings.Repeat("a", 64), contract.DefaultLimits())
		Expect(e).NotTo(HaveOccurred())
		c.accept = true
		c.featureLevel = level
		return c
	}
	req := func(typ, source string) contract.EventsRequest {
		ev := &contract.DeliveredEvent{ID: "e1", Type: typ, Source: source, Owner: "u1", Payload: json.RawMessage(`{"a":1}`), Trace: "e1"}
		return contract.EventsRequest{Op: contract.EventsDeliverOp, Type: typ, Event: ev}
	}

	It("sends a subscribed type to an add-on of feature level 21 only", func() {
		hits := 0
		_, err := client(contract.ActionsFeatureLevel, &hits).Events(context.Background(), req("calendar.event.created", "calendar"))
		Expect(err).NotTo(HaveOccurred())
		Expect(hits).To(Equal(1))
		_, err = client(contract.ActionsFeatureLevel-1, &hits).Events(context.Background(), req("calendar.event.created", "calendar"))
		Expect(err).To(MatchError(ErrNotSent))
		Expect(hits).To(Equal(1))
	})

	It("never sends a type the add-on does not subscribe to, or its own event", func() {
		hits := 0
		c := client(contract.ActionsFeatureLevel, &hits)
		_, err := c.Events(context.Background(), req("calendar.event.deleted", "calendar"))
		Expect(err).To(MatchError(ErrNotSent))
		_, err = c.Events(context.Background(), req("calendar.event.created", "sample"))
		Expect(err).To(MatchError(ErrNotSent))
		Expect(hits).To(BeZero())
	})

	It("gives each attempt an operation of the host, where what the add-on reports is one hop further", func() {
		inflight := hostops.NewInFlight()
		var c *Client
		type seen struct {
			op   string
			live hostops.Live
			ok   bool
		}
		var got []seen
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			var v contract.EventsRequest
			_ = json.NewDecoder(r.Body).Decode(&v)
			l, ok := inflight.LookupChain("sample", v.Event.OperationID)
			got = append(got, seen{op: v.Event.OperationID, live: l, ok: ok})
			_, _ = w.Write([]byte(`{}`))
		}))
		DeferCleanup(srv.Close)
		reg := Registration{AddonID: "sample", Generation: 1, Incarnation: "inc-1", Endpoint: srv.URL,
			Capabilities: contract.Capabilities{Service: true, Subscribes: []contract.EventSubscription{{Type: "calendar.event.created"}}}}
		c, e := newClient(reg, strings.Repeat("a", 64), contract.DefaultLimits())
		Expect(e).NotTo(HaveOccurred())
		c.accept, c.featureLevel, c.inflight = true, contract.ActionsFeatureLevel, inflight
		owner := contract.Actor{UserID: "u1", CredentialID: "c1", Mode: "named-user"}
		ctx := hostops.WithDeliveryActor(context.Background(), owner)
		r := req("calendar.event.created", "calendar")
		r.Event.Trace, r.Event.Hops, r.Event.OperationID = "ev-first", 3, "forged"
		for range 2 {
			_, err := c.Events(ctx, r)
			Expect(err).NotTo(HaveOccurred())
		}
		Expect(got).To(HaveLen(2))
		for _, s := range got {
			Expect(s.ok).To(BeTrue())
			Expect(s.op).To(HavePrefix("deliver-"))
			Expect(s.live.Delivery).To(BeTrue())
			Expect(s.live.Chain).To(Equal(contract.EventChain{Trace: "ev-first", Hops: 4}))
			Expect(s.live.Env.Authority.Actor).To(Equal(owner))
			_, still := inflight.LookupChain("sample", s.op)
			Expect(still).To(BeFalse(), "the operation ends with the delivery")
		}
		Expect(got[0].op).NotTo(Equal(got[1].op))
		Expect(r.Event.OperationID).To(Equal("forged"), "the caller's event is not changed")

		// Without the actor of the emit, the add-on gets no operation.
		got = nil
		_, err := c.Events(context.Background(), r)
		Expect(err).NotTo(HaveOccurred())
		Expect(got).To(HaveLen(1))
		Expect(got[0].op).To(BeEmpty())
	})

	It("records the chain of reactions of an ordinary call", func() {
		inflight := hostops.NewInFlight()
		var live hostops.Live
		var ok bool
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			live, ok = inflight.LookupChain("sample", "op-read")
			http.Error(w, "unavailable", http.StatusServiceUnavailable)
		}))
		DeferCleanup(srv.Close)
		c, e := newClient(Registration{AddonID: "sample", Generation: 1, Incarnation: "inc-1", Endpoint: srv.URL}, strings.Repeat("a", 64), contract.DefaultLimits())
		Expect(e).NotTo(HaveOccurred())
		c.accept, c.featureLevel, c.inflight = true, contract.ActionsFeatureLevel, inflight
		env := envelope("read")
		env.Request.OperationID = "op-read"
		chain := contract.EventChain{Trace: "run-1", Hops: 2}
		_, _ = c.Read(contract.WithEventChain(context.Background(), chain), env)
		Expect(ok).To(BeTrue())
		Expect(live.Chain).To(Equal(chain))
		Expect(live.Delivery).To(BeFalse())
	})
})
