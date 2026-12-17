// SPDX-License-Identifier: MIT
package hostops

import (
	"context"
	"encoding/json"
	"net/http"
	"time"

	"github.com/mudler/LocalAI/core/services/addons/delegations"
	"github.com/mudler/LocalAI/core/services/notify"
	"github.com/mudler/LocalAI/core/services/studio/connectors"
	"github.com/mudler/LocalAI/pkg/addons/contract"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

var _ = Describe("granted places of a delegation", func() {
	ctx := context.Background()
	var f *delegatedFixture
	var inbox *notify.Service
	posted := func() []notify.Notification {
		list, err := inbox.List(ctx, "ann", false, 0)
		Expect(err).NotTo(HaveOccurred())
		return list
	}
	BeforeEach(func() {
		f = newDelegatedFixture()
		st, err := notify.NewJSON("")
		Expect(err).NotTo(HaveOccurred())
		inbox = notify.NewService(notify.Options{Store: st})
		f.host.Inbox = inbox
		f.host.MayUse = func(context.Context, string, string) error { return nil }
		f.host.Addon = func(context.Context, string) (AddonFacts, bool, error) {
			return AddonFacts{Name: "Notes", Purposes: []string{"reports", "alerts"}}, true, nil
		}
		b := f.bindings["b-ann"]
		b.Channels = []connectors.Channel{{ID: "C1", Label: "Stock", Approved: true}}
		f.bindings["b-ann"] = b
	})

	grant := func(user, addon, binding string, places ...delegations.GrantedPlace) delegations.Delegation {
		d, err := f.store.ChangePlaces(ctx, user, addon, time.Now(), func(list []delegations.Connection) ([]delegations.Connection, error) {
			return append(list, delegations.Connection{Binding: binding, Places: places}), nil
		})
		Expect(err).NotTo(HaveOccurred())
		return d
	}
	revoke := func(user, addon string) {
		_, err := f.store.ChangePlaces(ctx, user, addon, time.Now(), func([]delegations.Connection) ([]delegations.Connection, error) { return nil, nil })
		Expect(err).NotTo(HaveOccurred())
	}
	view := func(user, op string) contract.DelegationView {
		f.live("notes", op, user)
		code, out := f.call("notes", op, contract.DelegationGetOp, map[string]any{})
		Expect(code).To(Equal(http.StatusOK), "%+v", out)
		var v contract.DelegationView
		Expect(json.Unmarshal(out.Result, &v)).To(Succeed())
		return v
	}
	send := func(addon, delegation, connection, destination string, extra ...string) (int, contract.HostResponse) {
		args := map[string]any{"delegation": delegation, "text": "report", "connectionId": connection}
		if destination != "" {
			args["destinationId"] = destination
		}
		if len(extra) > 0 {
			args["purpose"] = extra[0]
		}
		return f.call(addon, "bg", contract.ConnectorNotifyOp, args)
	}
	ops := delegations.GrantedPlace{Chat: "C9", Label: "#ops"}

	It("lists a place with stable IDs, no default chat and no chat ID", func() {
		d := grant("ann", "notes", "b-ann", ops, delegations.GrantedPlace{Chat: "C8", Label: "C8"})
		v := view("ann", "op1")
		Expect(v.Connections).To(HaveLen(1))
		got := v.Connections[0]
		connection, destination := d.PlaceSelectors("b-ann", d.Places()[0].Places[0])
		Expect(got.ConnectionID).To(Equal(connection))
		Expect(got.ConnectionID).NotTo(Equal(notifyConnectionID(d, "b-ann")))
		Expect(*got.Default).To(BeFalse())
		Expect(got.DefaultDestinationID).To(BeEmpty())
		Expect(got.Purposes).To(Equal([]string{"reports", "alerts"}))
		Expect(got.Destinations).To(HaveLen(2))
		Expect(got.Destinations[0]).To(Equal(contract.NotificationDestination{DestinationID: destination, Name: "#ops"}))
		Expect(got.Destinations[1].Name).To(Equal("Place 2"))
		Expect(view("ann", "op2").Connections[0].Destinations).To(Equal(got.Destinations))
	})

	It("posts to the place only, never to the notification chat or automatically", func() {
		d := grant("ann", "notes", "b-ann", ops)
		connection, destination := d.PlaceSelectors("b-ann", d.Places()[0].Places[0])
		code, out := send("notes", d.ID, connection, destination, "alerts")
		Expect(code).To(Equal(http.StatusOK), "%+v", out)
		Expect(f.posts).To(HaveLen(1))
		Expect(f.posts[0].Binding.NotifyChat).To(Equal("C9"))
		Expect(f.posts[0].Binding.Place).To(BeTrue())
		Expect(f.posts[0].Check(ctx)).To(BeTrue())

		for _, id := range []string{connection, notifyConnectionID(d, "b-ann")} {
			code, _ = send("notes", d.ID, id, "")
			Expect(code).NotTo(Equal(http.StatusOK))
		}
		code, _ = send("notes", d.ID, connection, defaultDestinationID(d, f.bindings["b-ann"]))
		Expect(code).NotTo(Equal(http.StatusOK))
		code, _ = f.call("notes", "bg", contract.ConnectorNotifyOp, map[string]any{"delegation": d.ID, "text": "auto"})
		Expect(code).NotTo(Equal(http.StatusOK))
		Expect(f.posts).To(HaveLen(1))
		Expect(posted()).To(BeEmpty())
	})

	DescribeTable("never redirects a place that cannot take the message",
		func(breakIt func()) {
			d := grant("ann", "notes", "b-ann", ops)
			connection, destination := d.PlaceSelectors("b-ann", d.Places()[0].Places[0])
			code, out := send("notes", d.ID, connection, destination)
			Expect(code).To(Equal(http.StatusOK), "%+v", out)
			queued := f.posts[0].Check
			// Another way out is open: automatic delivery and the inbox.
			_, err := f.store.SetAgents(ctx, "ann", "notes", nil, time.Now(), delegations.AllowInbox())
			Expect(err).NotTo(HaveOccurred())
			breakIt()
			Expect(queued(ctx)).To(BeFalse())
			code, _ = send("notes", d.ID, connection, destination)
			Expect(code).NotTo(Equal(http.StatusOK))
			Expect(f.posts).To(HaveLen(1))
			Expect(posted()).To(BeEmpty())
		},
		Entry("removed bot", func() { delete(f.bindings, "b-ann") }),
		Entry("connection off", func() {
			b := f.bindings["b-ann"]
			b.Enabled = false
			f.bindings["b-ann"] = b
		}),
		Entry("lost feature", func() { f.denied["ann"] = true }),
		Entry("removed place", func() { revoke("ann", "notes") }),
	)

	It("leaves the old buttons and queued copies dead when a place is granted again", func() {
		d := grant("ann", "notes", "b-ann", ops)
		old := view("ann", "op1").Connections[0]
		code, out := send("notes", d.ID, old.ConnectionID, old.Destinations[0].DestinationID)
		Expect(code).To(Equal(http.StatusOK), "%+v", out)
		queued := f.posts[0].Check
		revoke("ann", "notes")
		grant("ann", "notes", "b-ann", ops)
		Expect(queued(ctx)).To(BeFalse())
		now := view("ann", "op2").Connections[0]
		Expect(now.ConnectionID).To(Equal(old.ConnectionID))
		Expect(now.Destinations[0].DestinationID).NotTo(Equal(old.Destinations[0].DestinationID))
		code, _ = send("notes", d.ID, old.ConnectionID, old.Destinations[0].DestinationID)
		Expect(code).NotTo(Equal(http.StatusOK))
	})

	It("keeps the traffic of a place when the agent of the bot changes", func() {
		b := f.bindings["b-ann"]
		b.AgentID = "a1"
		f.bindings["b-ann"] = b
		d := grant("ann", "notes", "b-ann", ops)
		c := view("ann", "op1").Connections[0]
		code, out := send("notes", d.ID, c.ConnectionID, c.Destinations[0].DestinationID)
		Expect(code).To(Equal(http.StatusOK), "%+v", out)
		b.AgentID = "a2"
		f.bindings["b-ann"] = b
		Expect(f.posts[0].Check(ctx)).To(BeTrue())
	})

	It("says that the inbox place dropped the actions of a question", func() {
		d := grant("ann", "notes", delegations.InboxPlace, delegations.GrantedPlace{Chat: delegations.InboxPlace})
		c := view("ann", "op1").Connections[0]
		args := map[string]any{"delegation": d.ID, "text": "Publish?", "connectionId": c.ConnectionID, "destinationId": c.Destinations[0].DestinationID}
		code, out := f.call("notes", "bg1", contract.ConnectorNotifyOp, args)
		Expect(code).To(Equal(http.StatusOK), "%+v", out)
		Expect(string(out.Result)).NotTo(ContainSubstring("actionsDropped"))
		args["actions"] = []any{map[string]string{"id": "ok", "label": "OK"}}
		code, out = f.call("notes", "bg2", contract.ConnectorNotifyOp, args)
		Expect(code).To(Equal(http.StatusOK), "%+v", out)
		Expect(string(out.Result)).To(ContainSubstring(`"actionsDropped":true`))
	})

	It("keeps old grants: an approved channel delivers, an unapproved one stays paused", func() {
		_, err := f.store.Put(ctx, "ann", "notes", "b-ann", "", time.Now())
		Expect(err).NotTo(HaveOccurred())
		d, err := f.store.SetAgents(ctx, "ann", "notes", nil, time.Now(), delegations.WithConnections(
			[]delegations.Connection{{Binding: "b-ann", Channels: []string{"C1", "C2"}}}))
		Expect(err).NotTo(HaveOccurred())
		v := view("ann", "op1")
		Expect(v.Connections).To(HaveLen(1))
		Expect(v.Connections[0].Destinations).To(HaveLen(1))
		connection := notifyConnectionID(d, "b-ann")
		code, out := send("notes", d.ID, connection, channelID(d, f.bindings["b-ann"], "C1"))
		Expect(code).To(Equal(http.StatusOK), "%+v", out)
		Expect(f.posts[0].Binding.Place).To(BeFalse())
		code, _ = send("notes", d.ID, connection, channelID(d, f.bindings["b-ann"], "C2"))
		Expect(code).NotTo(Equal(http.StatusOK))

		// Confirming it again is a place, beside the old grant.
		d = grant("ann", "notes", "b-ann", delegations.GrantedPlace{Chat: "C2"})
		cid, dst := d.PlaceSelectors("b-ann", d.Places()[0].Places[0])
		code, out = send("notes", d.ID, cid, dst)
		Expect(code).To(Equal(http.StatusOK), "%+v", out)
		Expect(view("ann", "op2").Connections).To(HaveLen(2))
	})

	It("isolates two people and two add-ons", func() {
		mine := grant("ann", "notes", "b-ann", ops)
		theirs := grant("bob", "notes", "b-bob", delegations.GrantedPlace{Chat: "C7"})
		other := grant("ann", "other", "b-ann", delegations.GrantedPlace{Chat: "C6"})
		connection, destination := mine.PlaceSelectors("b-ann", mine.Places()[0].Places[0])

		v := view("bob", "op-bob")
		Expect(v.Connections).To(HaveLen(1))
		Expect(v.Connections[0].Name).To(Equal("Bob's bot"))
		code, _ := send("notes", theirs.ID, connection, destination)
		Expect(code).NotTo(Equal(http.StatusOK))
		// The second add-on, with the first one's selectors, on either delegation.
		for _, id := range []string{mine.ID, other.ID} {
			code, _ = send("other", id, connection, destination)
			Expect(code).NotTo(Equal(http.StatusOK))
		}
		// A place of another person's connection is no grant.
		stolen := grant("bob", "other", "b-ann", ops)
		c, dst := stolen.PlaceSelectors("b-ann", stolen.Places()[0].Places[0])
		code, _ = send("other", stolen.ID, c, dst)
		Expect(code).NotTo(Equal(http.StatusOK))
		Expect(f.posts).To(BeEmpty())
	})

	It("holds the inbox as a place without the inbox consent", func() {
		d := grant("ann", "notes", delegations.InboxPlace, delegations.GrantedPlace{Chat: delegations.InboxPlace})
		v := view("ann", "op1")
		Expect(*v.Inbox).To(BeFalse())
		Expect(v.Connections).To(HaveLen(1))
		Expect(v.Connections[0].Destinations).To(HaveLen(1))
		Expect(v.Connections[0].Destinations[0].Name).To(Equal("LocalAI notifications"))
		connection, destination := d.PlaceSelectors(delegations.InboxPlace, d.Places()[0].Places[0])
		code, _ := send("notes", d.ID, connection, "")
		Expect(code).NotTo(Equal(http.StatusOK))
		code, out := send("notes", d.ID, connection, destination)
		Expect(code).To(Equal(http.StatusOK), "%+v", out)
		Expect(posted()).To(HaveLen(1))
		Expect(f.posts).To(BeEmpty())
		revoke("ann", "notes")
		code, _ = send("notes", d.ID, connection, destination)
		Expect(code).NotTo(Equal(http.StatusOK))
		Expect(posted()).To(HaveLen(1))
	})

	It("keeps the last delivery of a place: what the sender reports, or why nothing went", func() {
		d := grant("ann", "notes", "b-ann", ops)
		connection, destination := d.PlaceSelectors("b-ann", d.Places()[0].Places[0])
		last := func() delegations.Delivery {
			got, err := f.store.Deliveries(ctx, "ann", "notes")
			Expect(err).NotTo(HaveOccurred())
			return got[destination]
		}
		code, out := send("notes", d.ID, connection, destination)
		Expect(code).To(Equal(http.StatusOK), "%+v", out)
		Expect(last().At).To(BeZero(), "a queued message has no result yet")
		f.posts[0].Report(delegations.Delivery{At: time.Now(), OK: true})
		Expect(last().OK).To(BeTrue())
		f.posts[0].Report(delegations.Delivery{At: time.Now(), Reason: "channel_not_found", Error: "no such channel"})
		Expect(last().Reason).To(Equal("channel_not_found"))
		Expect(last().Error).To(Equal("no such channel"))

		b := f.bindings["b-ann"]
		b.Enabled = false
		f.bindings["b-ann"] = b
		code, _ = send("notes", d.ID, connection, destination)
		Expect(code).NotTo(Equal(http.StatusOK))
		Expect(last().OK).To(BeFalse())
		Expect(last().Reason).To(Equal("unavailable"))
		Expect(last().Error).To(ContainSubstring("turned off"))

		delete(f.bindings, "b-ann")
		code, _ = send("notes", d.ID, connection, destination)
		Expect(code).NotTo(Equal(http.StatusOK))
		Expect(last().Reason).To(Equal("removed"))
	})

	It("keeps the last delivery to the inbox place", func() {
		d := grant("ann", "notes", delegations.InboxPlace, delegations.GrantedPlace{Chat: delegations.InboxPlace})
		connection, destination := d.PlaceSelectors(delegations.InboxPlace, d.Places()[0].Places[0])
		code, out := send("notes", d.ID, connection, destination)
		Expect(code).To(Equal(http.StatusOK), "%+v", out)
		got, err := f.store.Deliveries(ctx, "ann", "notes")
		Expect(err).NotTo(HaveOccurred())
		Expect(got[destination].OK).To(BeTrue())
	})
})
