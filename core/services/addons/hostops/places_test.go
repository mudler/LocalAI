// SPDX-License-Identifier: MIT
package hostops

import (
	"context"
	"encoding/json"
	"maps"
	"net/http"
	"strconv"
	"strings"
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
		Expect(v.Connections).To(HaveLen(2))
		got := v.Connections[0]
		connection, destination := d.PlaceSelectors("b-ann", d.Places()[0].Places[0])
		Expect(got.ConnectionID).To(Equal(connection))
		Expect(got.ConnectionID).NotTo(Equal(notifyConnectionID(d, "b-ann")))
		Expect(*got.Default).To(BeFalse())
		Expect(got.DefaultDestinationID).To(BeEmpty())
		Expect(got.Purposes).To(Equal([]string{"reports", "alerts"}))
		Expect(got.Destinations).To(Equal([]contract.NotificationDestination{{DestinationID: destination, Name: "#ops"}}))
		Expect(v.Connections[1].Destinations[0].Name).To(Equal("Place 2"))
		Expect(v.Connections[1].ConnectionID).NotTo(Equal(got.ConnectionID))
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

		// Confirming it again makes it a place under the IDs it had.
		d = grant("ann", "notes", "b-ann", delegations.GrantedPlace{Chat: "C2"})
		cid, dst := d.PlaceSelectors("b-ann", d.Places()[0].Places[0])
		Expect(cid).To(Equal(connection))
		Expect(dst).To(Equal(channelID(d, f.bindings["b-ann"], "C2")))
		code, out = send("notes", d.ID, cid, dst)
		Expect(code).To(Equal(http.StatusOK), "%+v", out)
		Expect(view("ann", "op2").Connections).To(HaveLen(1))
		Expect(view("ann", "op3").Connections[0].Destinations).To(HaveLen(2))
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

var _ = Describe("places that the person added themselves", func() {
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
	})
	grant := func(binding string, p delegations.GrantedPlace) delegations.Delegation {
		d, err := f.store.ChangePlaces(ctx, "ann", "notes", time.Now(), func(list []delegations.Connection) ([]delegations.Connection, error) {
			for i := range list {
				if list[i].Binding == binding {
					list[i].Places = append(list[i].Places, p)
					return list, nil
				}
			}
			return append(list, delegations.Connection{Binding: binding, Places: []delegations.GrantedPlace{p}}), nil
		})
		Expect(err).NotTo(HaveOccurred())
		return d
	}
	ops := delegations.GrantedPlace{Chat: "C9", Label: "#ops", Receives: true}
	send := func(args map[string]any) (int, contract.HostResponse) {
		return f.call("notes", "bg", contract.ConnectorNotifyOp, args)
	}
	chats := func() []string {
		var out []string
		for _, p := range f.posts {
			out = append(out, p.Binding.ID+"/"+p.Binding.NotifyChat)
		}
		return out
	}
	view := func() contract.DelegationView {
		f.live("notes", "view", "ann")
		code, out := f.call("notes", "view", contract.DelegationGetOp, map[string]any{})
		Expect(code).To(Equal(http.StatusOK), "%+v", out)
		var v contract.DelegationView
		Expect(json.Unmarshal(out.Result, &v)).To(Succeed())
		return v
	}
	defaultIDs := func(v contract.DelegationView) []string {
		out := []string{}
		for _, c := range v.Connections {
			if (c.Default == nil || *c.Default) && c.DefaultDestinationID != "" {
				out = append(out, c.DefaultDestinationID)
			}
		}
		return out
	}

	It("gets the messages that name no destination, with no other connection", func() {
		d := grant("b-ann", ops)
		code, out := send(map[string]any{"delegation": d.ID, "text": "report", "purpose": "alerts"})
		Expect(code).To(Equal(http.StatusOK), "%+v", out)
		Expect(chats()).To(Equal([]string{"b-ann/C9"}))
		_, destination := d.PlaceSelectors("b-ann", d.Places()[0].Places[0])
		Eventually(func() bool { return f.posts[0].Report != nil }).Should(BeTrue())
		f.posts[0].Report(delegations.Delivery{At: time.Now(), OK: true})
		last, err := f.store.Deliveries(ctx, "ann", "notes")
		Expect(err).NotTo(HaveOccurred())
		Expect(last).To(HaveKey(destination))
	})

	It("is added to the default connection, which is not redirected", func() {
		f.delegate("ann", "notes", "b-ann", "")
		d := grant("b-ann", ops)
		code, out := send(map[string]any{"delegation": d.ID, "text": "report"})
		Expect(code).To(Equal(http.StatusOK), "%+v", out)
		Expect(chats()).To(ConsistOf("b-ann/100", "b-ann/C9"))
	})

	It("is not added when the add-on asked for the place", func() {
		f.delegate("ann", "notes", "b-ann", "")
		d := grant("b-ann", delegations.GrantedPlace{Chat: "C9"})
		code, _ := send(map[string]any{"delegation": d.ID, "text": "report"})
		Expect(code).To(Equal(http.StatusOK))
		Expect(chats()).To(Equal([]string{"b-ann/100"}))
		Expect(*view().Connections[1].Default).To(BeFalse())
		Expect(view().Connections[1].DefaultDestinationID).To(BeEmpty())
	})

	It("is shown to the add-on as a default, one entry per place, and takes its captured ID", func() {
		f.delegate("ann", "notes", "b-ann", "")
		grant("b-ann", delegations.GrantedPlace{Chat: "C8", Label: "#quiet"})
		d := grant("b-ann", ops)
		v := view()
		Expect(v.Connections).To(HaveLen(3))
		// An add-on of a level without destinations names the entry alone.
		code, out := send(map[string]any{"delegation": d.ID, "text": "report", "connectionId": v.Connections[2].ConnectionID})
		Expect(code).To(Equal(http.StatusOK), "%+v", out)
		Expect(chats()).To(Equal([]string{"b-ann/C9"}))
		f.posts = nil
		ids := map[string]bool{}
		for _, c := range v.Connections {
			ids[c.ConnectionID] = true
		}
		Expect(ids).To(HaveLen(3))
		_, destination := d.PlaceSelectors("b-ann", d.Places()[0].Places[1])
		place := v.Connections[2]
		Expect(*place.Default).To(BeTrue())
		Expect(place.DefaultDestinationID).To(Equal(destination))
		Expect(place.DefaultDestinationName).To(Equal("#ops"))
		code, out = send(map[string]any{"delegation": d.ID, "text": "report", "defaultDestinationIds": defaultIDs(v)})
		Expect(code).To(Equal(http.StatusOK), "%+v", out)
		Expect(chats()).To(ConsistOf("b-ann/100", "b-ann/C9"))
		f.posts = nil
		code, out = send(map[string]any{"delegation": d.ID, "text": "report", "defaultDestinationIds": []string{destination}})
		Expect(code).To(Equal(http.StatusOK), "%+v", out)
		Expect(chats()).To(Equal([]string{"b-ann/C9"}))
	})

	It("takes more captured IDs than the connections alone could give", func() {
		var d delegations.Delegation
		for i := range 10 {
			d = grant("b-ann", delegations.GrantedPlace{Chat: "C" + strconv.Itoa(i), Receives: true})
		}
		code, out := send(map[string]any{"delegation": d.ID, "text": "report", "defaultDestinationIds": defaultIDs(view())})
		Expect(code).To(Equal(http.StatusOK), "%+v", out)
		Expect(f.posts).To(HaveLen(10))
	})

	It("gets one copy when it is also the chat of a default connection", func() {
		f.delegate("ann", "notes", "b-ann", "")
		d := grant("b-ann", delegations.GrantedPlace{Chat: "100", Receives: true})
		for _, extra := range []map[string]any{{}, {"defaultDestinationIds": defaultIDs(view())}} {
			f.posts = nil
			args := map[string]any{"delegation": d.ID, "text": "report"}
			maps.Copy(args, extra)
			code, out := send(args)
			Expect(code).To(Equal(http.StatusOK), "%+v", out)
			Expect(chats()).To(Equal([]string{"b-ann/100"}))
		}
		Expect(f.posts[0].Report).NotTo(BeNil(), "the place keeps its last delivery")
	})

	It("is not left out when a resource narrows the default connections", func() {
		f.delegate("ann", "notes", "b-ann", "")
		d := grant("b-ann", ops)
		f.host.Agents = &scoped{limits: map[string]*contract.AgentLimit{"a1": {Resources: []contract.AgentLimitEntry{{ResourceID: "r1", Mode: "read"}}}}}
		f.host.ResourceAllowed = func(string, string, string) bool { return true }
		f.host.Addon = func(context.Context, string) (AddonFacts, bool, error) {
			return AddonFacts{Name: "Notes", FeatureLevel: contract.AgentScopeFeatureLevel}, true, nil
		}
		b := f.bindings["b-ann"]
		b.AgentID = "a1"
		f.bindings["b-ann"] = b
		v := view()
		Expect(v.Connections[1].DefaultResources).To(Equal([]string{"r1"}))
		code, out := send(map[string]any{"delegation": d.ID, "text": "report", "resourceId": "r1"})
		Expect(code).To(Equal(http.StatusOK), "%+v", out)
		Expect(chats()).To(ConsistOf("b-ann/100", "b-ann/C9"))
	})

	It("keeps a question answerable there, and drops the queued copy once removed", func() {
		d := grant("b-ann", ops)
		code, out := send(map[string]any{"delegation": d.ID, "text": "Ready?", "actions": []any{map[string]string{"id": "ok", "label": "OK"}}})
		Expect(code).To(Equal(http.StatusOK), "%+v", out)
		post := f.posts[0]
		Expect(post.Check(ctx)).To(BeTrue())
		a, ok, err := f.store.ActionByToken(ctx, strings.TrimPrefix(post.Actions[0].ID, contract.DelegatedActionsPrefix))
		Expect(err).NotTo(HaveOccurred())
		Expect(ok).To(BeTrue())
		Expect(a.Route.Place).To(BeTrue())
		_, p, found := d.Place(a.Route.DestinationID)
		Expect(found).To(BeTrue(), "the answer level of the place applies to the answer")
		Expect(p.Chat).To(Equal("C9"))
		Expect(f.host.NotificationAllowed(ctx, a)).To(BeTrue())
		_, err = f.store.ChangePlaces(ctx, "ann", "notes", time.Now(), func([]delegations.Connection) ([]delegations.Connection, error) { return nil, nil })
		Expect(err).NotTo(HaveOccurred())
		Expect(post.Check(ctx)).To(BeFalse())
		Expect(f.host.NotificationAllowed(ctx, a)).To(BeFalse())
	})

	It("says why a place that cannot take the message got none", func() {
		f.delegate("ann", "notes", "b-ann", "")
		d := grant("b-off", ops)
		code, out := send(map[string]any{"delegation": d.ID, "text": "report"})
		Expect(code).To(Equal(http.StatusOK), "%+v", out)
		Expect(chats()).To(Equal([]string{"b-ann/100"}))
		_, destination := d.PlaceSelectors("b-off", d.Places()[0].Places[0])
		last, err := f.store.Deliveries(ctx, "ann", "notes")
		Expect(err).NotTo(HaveOccurred())
		Expect(last).To(HaveKey(destination))
		Expect(last[destination].OK).To(BeFalse())
	})

	It("posts to the inbox place too", func() {
		f.delegate("ann", "notes", "b-ann", "")
		d := grant(delegations.InboxPlace, delegations.GrantedPlace{Chat: delegations.InboxPlace, Receives: true})
		ids := defaultIDs(view())
		Expect(ids).To(HaveLen(2))
		code, out := send(map[string]any{"delegation": d.ID, "text": "report", "defaultDestinationIds": ids})
		Expect(code).To(Equal(http.StatusOK), "%+v", out)
		Expect(chats()).To(Equal([]string{"b-ann/100"}))
		Expect(posted()).To(HaveLen(1))
		f.posts = nil
		code, out = send(map[string]any{"delegation": d.ID, "text": "again", "defaultDestinationIds": ids[1:]})
		Expect(code).To(Equal(http.StatusOK), "%+v", out)
		Expect(f.posts).To(BeEmpty())
		Expect(posted()).To(HaveLen(2))
	})

	It("sends no unnamed message to a paused channel that the person only confirms", func() {
		now := time.Now()
		_, err := f.store.Put(ctx, "ann", "notes", "b-ann", "", now)
		Expect(err).NotTo(HaveOccurred())
		_, err = f.store.SetAgents(ctx, "ann", "notes", nil, now, delegations.WithConnections([]delegations.Connection{{Binding: "b-ann", Channels: []string{"C9"}}}))
		Expect(err).NotTo(HaveOccurred())
		b := f.bindings["b-ann"]
		b.Channels = []connectors.Channel{{ID: "C9", Label: "ops", Approved: true}}
		f.bindings["b-ann"] = b
		old := view().Connections[0]
		b.Channels = nil
		f.bindings["b-ann"] = b
		confirmed := ops
		confirmed.Receives = false
		d := grant("b-ann", confirmed)

		code, out := send(map[string]any{"delegation": d.ID, "text": "report", "connectionId": old.ConnectionID, "destinationId": old.Destinations[0].DestinationID})
		Expect(code).To(Equal(http.StatusOK), "%+v", out)
		Expect(chats()).To(Equal([]string{"b-ann/C9"}))
		f.posts = nil
		code, out = send(map[string]any{"delegation": d.ID, "text": "unnamed"})
		Expect(code).To(Equal(http.StatusOK), "%+v", out)
		Expect(chats()).To(Equal([]string{"b-ann/100"}))
	})

	It("keeps the IDs of a saved channel that the person confirms", func() {
		now := time.Now()
		_, err := f.store.Put(ctx, "ann", "notes", "b-ann", "", now)
		Expect(err).NotTo(HaveOccurred())
		_, err = f.store.SetAgents(ctx, "ann", "notes", nil, now, delegations.WithConnections([]delegations.Connection{{Binding: "b-ann", Channels: []string{"C9"}}}))
		Expect(err).NotTo(HaveOccurred())
		b := f.bindings["b-ann"]
		b.Channels = []connectors.Channel{{ID: "C9", Label: "ops", Approved: true}}
		f.bindings["b-ann"] = b
		old := view().Connections[0]
		Expect(old.Destinations).To(HaveLen(1))
		b.Channels = nil
		f.bindings["b-ann"] = b
		Expect(view().Connections[0].Destinations).To(BeEmpty())
		d := grant("b-ann", ops)

		v := view()
		Expect(v.Connections[0].Destinations).To(HaveLen(1))
		Expect(v.Connections[0].Destinations[0].DestinationID).To(Equal(old.Destinations[0].DestinationID))
		args := map[string]any{"delegation": d.ID, "text": "report", "connectionId": old.ConnectionID, "destinationId": old.Destinations[0].DestinationID}
		code, out := send(args)
		Expect(code).To(Equal(http.StatusOK), "%+v", out)
		Expect(chats()).To(Equal([]string{"b-ann/C9"}))
		f.posts = nil
		code, out = send(map[string]any{"delegation": d.ID, "text": "unnamed"})
		Expect(code).To(Equal(http.StatusOK), "%+v", out)
		Expect(chats()).To(ConsistOf("b-ann/100", "b-ann/C9"))

		// Remove takes the saved channel too, also from a connection that
		// lists it again.
		_, err = f.store.ChangePlaces(ctx, "ann", "notes", time.Now(), func([]delegations.Connection) ([]delegations.Connection, error) { return nil, nil })
		Expect(err).NotTo(HaveOccurred())
		b.Channels = []connectors.Channel{{ID: "C9", Label: "ops", Approved: true}}
		f.bindings["b-ann"] = b
		f.posts = nil
		code, _ = send(args)
		Expect(code).NotTo(Equal(http.StatusOK))
		Expect(f.posts).To(BeEmpty())
	})
})

type scoped struct {
	AgentRunner
	limits map[string]*contract.AgentLimit
}

func (s *scoped) AgentLimit(_ context.Context, _, agent, _ string) (*contract.AgentLimit, error) {
	return s.limits[agent], nil
}
func (s *scoped) AgentName(context.Context, string, string) (string, bool, error) {
	return "Agent", true, nil
}
