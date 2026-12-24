// SPDX-License-Identifier: MIT
package hostops

import (
	"context"
	"encoding/json"
	"net/http"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/mudler/LocalAI/core/services/addons/delegations"
	"github.com/mudler/LocalAI/core/services/notify"
	"github.com/mudler/LocalAI/core/services/studio/connectors"
	"github.com/mudler/LocalAI/pkg/addons/contract"
)

var _ = Describe("connections by purpose and agents by role", func() {
	var (
		f     *delegatedFixture
		inbox *notify.Service
		fr    *fakeRunner
	)
	ctx := context.Background()
	BeforeEach(func() {
		f = newDelegatedFixture()
		st, err := notify.NewJSON("")
		Expect(err).NotTo(HaveOccurred())
		inbox = notify.NewService(notify.Options{Store: st})
		f.host.Inbox = inbox
		f.host.MayUse = func(context.Context, string, string) error { return nil }
		f.host.Addon = func(_ context.Context, addonID string) (AddonFacts, bool, error) {
			return AddonFacts{Name: "Helper", Purposes: []string{"questions", "results", "summary"}, Roles: []string{"worker", "checker"}}, addonID == "notes", nil
		}
		fr = &fakeRunner{states: map[string]fakeState{}}
		f.host.Agents = fr
	})
	// choose stores the connections of ann for the add-on, the first one as
	// the binding, and the agents with their roles.
	choose := func(conns []delegations.Connection, agents []delegations.DelegatedAgent, opts ...delegations.SetOption) string {
		first := ""
		if len(conns) > 0 {
			first = conns[0].Binding
		}
		d, err := f.store.Put(ctx, "ann", "notes", first, "", time.Now())
		Expect(err).NotTo(HaveOccurred())
		_, err = f.store.SetAgents(ctx, "ann", "notes", agents, time.Now(), append(opts, delegations.WithConnections(conns))...)
		Expect(err).NotTo(HaveOccurred())
		return d.ID
	}
	notifyResult := func(code int, out contract.HostResponse) contract.NotifyResult {
		ExpectWithOffset(1, code).To(Equal(http.StatusOK), "%+v", out)
		var r contract.NotifyResult
		ExpectWithOffset(1, json.Unmarshal(out.Result, &r)).To(Succeed())
		return r
	}
	rows := func() []notify.Notification {
		list, err := inbox.List(ctx, "ann", false, 0)
		Expect(err).NotTo(HaveOccurred())
		return list
	}

	It("sends a message to every connection of its purpose, as one message with one answer", func() {
		id := choose([]delegations.Connection{
			{Binding: "b-ann", Purposes: []string{"questions"}},
			{Binding: "b-sms", Purposes: []string{"questions", "results"}},
		}, nil)
		r := notifyResult(f.call("notes", "bg", contract.ConnectorNotifyOp, map[string]any{"delegation": id, "text": "Publish?", "purpose": "questions",
			"actions": []map[string]string{{"id": "yes", "label": "Publish"}}}))
		Expect(r.Connections).To(Equal(2))
		Expect(r.Inbox).To(BeFalse())
		Expect(f.posts).To(HaveLen(2))
		Expect(f.posts[0].Notification).To(Equal(f.posts[1].Notification))
		Expect(f.posts[0].Code).To(BeEmpty(), "the bot shows buttons")
		Expect(f.posts[1].Code).NotTo(BeEmpty(), "the phone gets the words to reply with")

		f.posts = nil
		r = notifyResult(f.call("notes", "bg", contract.ConnectorNotifyOp, map[string]any{"delegation": id, "text": "Done", "purpose": "results"}))
		Expect(r.Connections).To(Equal(1))
		Expect(f.posts).To(HaveLen(1))
		Expect(f.posts[0].Binding.ID).To(Equal("b-sms"))
		Expect(rows()).To(BeEmpty())
	})

	It("counts each connection that gets a copy against the hourly limit", func() {
		id := choose([]delegations.Connection{
			{Binding: "b-ann", Purposes: []string{"questions"}},
			{Binding: "b-sms", Purposes: []string{"questions"}},
		}, nil)
		for range NotifyPerHour / 2 {
			notifyResult(f.call("notes", "bg", contract.ConnectorNotifyOp, map[string]any{"delegation": id, "text": "Publish?", "purpose": "questions"}))
		}
		code, _ := f.call("notes", "bg", contract.ConnectorNotifyOp, map[string]any{"delegation": id, "text": "Publish?", "purpose": "questions"})
		Expect(code).NotTo(Equal(http.StatusOK))
		Expect(f.posts).To(HaveLen(NotifyPerHour - NotifyPerHour%2))
	})

	It("sends a message without a purpose to the first connection only, as before purposes", func() {
		id := choose([]delegations.Connection{{Binding: "b-ann", Purposes: []string{"questions"}}, {Binding: "b-sms", Purposes: []string{"results"}}}, nil)
		r := notifyResult(f.call("notes", "bg", contract.ConnectorNotifyOp, map[string]any{"delegation": id, "text": "hi"}))
		Expect(r.Connections).To(BeZero(), "an older add-on reads the result it knew")
		Expect(f.posts).To(HaveLen(1))
		Expect(f.posts[0].Binding.ID).To(Equal("b-ann"))
	})

	It("carries every purpose on a connection chosen before purposes existed", func() {
		id := f.delegate("ann", "notes", "b-ann", "")
		notifyResult(f.call("notes", "bg", contract.ConnectorNotifyOp, map[string]any{"delegation": id, "text": "hi", "purpose": "summary"}))
		Expect(f.posts).To(HaveLen(1))
	})

	It("refuses a purpose the add-on does not declare", func() {
		id := choose([]delegations.Connection{{Binding: "b-ann", Purposes: []string{"questions"}}}, nil, delegations.AllowInbox())
		code, out := f.call("notes", "bg", contract.ConnectorNotifyOp, map[string]any{"delegation": id, "text": "hi", "purpose": "marketing"})
		refusedWith(code, out, http.StatusBadRequest, contract.HostBadRequest)
		Expect(f.posts).To(BeEmpty())
		Expect(rows()).To(BeEmpty())
	})

	It("puts a message that no connection carries in the inbox, only when the person allowed it", func() {
		id := choose([]delegations.Connection{{Binding: "b-ann", Purposes: []string{"questions"}}}, nil)
		code, out := f.call("notes", "bg", contract.ConnectorNotifyOp, map[string]any{"delegation": id, "text": "Daily summary", "purpose": "summary"})
		refusedWith(code, out, http.StatusConflict, contract.HostConflict)
		Expect(rows()).To(BeEmpty())

		id = choose([]delegations.Connection{{Binding: "b-ann", Purposes: []string{"questions"}}}, nil, delegations.AllowInbox())
		r := notifyResult(f.call("notes", "bg", contract.ConnectorNotifyOp, map[string]any{"delegation": id, "text": "Daily summary\n3 tasks done", "purpose": "summary",
			"actions": []map[string]string{{"id": "ok", "label": "OK"}}}))
		Expect(r.Inbox).To(BeTrue())
		Expect(f.posts).To(BeEmpty())
		got := rows()
		Expect(got).To(HaveLen(1))
		Expect(got[0].Title).To(Equal("Daily summary"))
		Expect(got[0].Body).To(Equal("3 tasks done"))
		Expect(got[0].Origin).To(Equal("notes"))
	})

	It("puts the message in the inbox while its only connection is off", func() {
		id := choose([]delegations.Connection{{Binding: "b-off", Purposes: []string{"questions"}}}, nil, delegations.AllowInbox())
		r := notifyResult(f.call("notes", "bg", contract.ConnectorNotifyOp, map[string]any{"delegation": id, "text": "Still there?", "purpose": "questions"}))
		Expect(r.Inbox).To(BeTrue())
		Expect(rows()).To(HaveLen(1))
	})

	It("keeps a message of another person's connection out of every place", func() {
		id := choose([]delegations.Connection{{Binding: "b-bob", Purposes: []string{"questions"}}}, nil)
		code, out := f.call("notes", "bg", contract.ConnectorNotifyOp, map[string]any{"delegation": id, "text": "hi", "purpose": "questions"})
		refusedWith(code, out, http.StatusForbidden, contract.HostScope)
		Expect(f.posts).To(BeEmpty())
	})

	It("tells the add-on the connections with their declared purposes, and the roles of its agents", func() {
		choose([]delegations.Connection{{Binding: "b-ann", Purposes: []string{"questions", "retired"}}, {Binding: "b-gone", Purposes: []string{"results"}}}, []delegations.DelegatedAgent{
			{Agent: "ag1", Roles: []string{"worker", "retired"}}, {Agent: "ag2"},
		})
		f.live("notes", "g", "ann")
		code, out := f.call("notes", "g", contract.DelegationGetOp, map[string]any{})
		Expect(code).To(Equal(http.StatusOK), "%+v", out)
		var view contract.DelegationView
		Expect(json.Unmarshal(out.Result, &view)).To(Succeed())
		Expect(view.SupportsPurposes()).To(BeTrue())
		Expect(view.Connections).To(HaveLen(1))
		Expect(view.NotificationDestinations).To(BeTrue())
		Expect(view.Connections[0]).To(Equal(contract.DelegationConnection{
			Default: new(true), DefaultDestinationID: defaultDestinationID(delegations.Delegation{ID: view.Delegation}, f.bindings["b-ann"]),
			ConnectionID: notifyConnectionID(delegations.Delegation{ID: view.Delegation}, "b-ann"),
			Kind:         "telegram", Name: "Ann's bot", Buttons: true, Purposes: []string{"questions"},
		}))
		Expect(view.Agents[0].Roles).To(Equal([]string{"worker"}))
		Expect(view.Agents[1].Roles).To(BeEmpty())
	})

	It("lists an agent that holds a role before one that holds none, and names it first", func() {
		choose(nil, []delegations.DelegatedAgent{
			{Agent: "ag1", Roles: []string{"retired"}}, {Agent: "ag2", Roles: []string{"checker"}},
		})
		f.live("notes", "g", "ann")
		code, out := f.call("notes", "g", contract.DelegationGetOp, map[string]any{})
		Expect(code).To(Equal(http.StatusOK), "%+v", out)
		var view contract.DelegationView
		Expect(json.Unmarshal(out.Result, &view)).To(Succeed())
		Expect(view.Agents).To(Equal([]contract.DelegationAgentRef{
			{ID: "ag2", Name: "Writer", Roles: []string{"checker"}},
			{ID: "ag1", Name: "Researcher"},
		}))
		Expect(view.Agent.Name).To(Equal("Writer"))
	})

	Describe("one explicit connection", func() {
		var id, selector string
		var choices []delegations.Connection
		read := func(op string) []contract.DelegationConnection {
			GinkgoHelper()
			f.live("notes", op, "ann")
			code, out := f.call("notes", op, contract.DelegationGetOp, map[string]any{})
			Expect(code).To(Equal(http.StatusOK))
			var view contract.DelegationView
			Expect(json.Unmarshal(out.Result, &view)).To(Succeed())
			return view.Connections
		}
		BeforeEach(func() {
			choices = []delegations.Connection{
				{Binding: "b-ann", Purposes: []string{"questions", "results"}},
				{Binding: "b-sms", Purposes: []string{"questions"}},
			}
			id = choose(choices, nil, delegations.AllowInbox())
			conns := read("list")
			Expect(conns).To(HaveLen(2))
			selector = conns[1].ConnectionID
			Expect(selector).To(MatchRegexp("^[0-9a-f]{32}$"))
			Expect(selector).NotTo(Equal(conns[0].ConnectionID))
		})
		send := func(target any, purpose string) (int, contract.HostResponse) {
			return f.call("notes", "bg", contract.ConnectorNotifyOp, map[string]any{
				"delegation": id, "connectionId": target, "purpose": purpose, "text": "Hi",
			})
		}
		It("routes an arbitrary purpose on a connector without a primary chat and rechecks every copy", func() {
			f.host.Addon = func(context.Context, string) (AddonFacts, bool, error) {
				return AddonFacts{Purposes: []string{"inventory"}, FeatureLevel: 38}, true, nil
			}
			b := NotifyBinding{ID: "relay", Kind: "relay", Name: "Warehouse", Owner: "ann", Enabled: true, Channels: []connectors.Channel{
				{ID: "secret-a", Label: "Stock", Approved: true}, {ID: "secret-b", Label: "Dispatch", Approved: true}, {ID: "secret-c", Approved: true}, {ID: "secret-d"},
			}}
			f.bindings[b.ID] = b
			grants := []delegations.Connection{{Binding: "relay", Default: new(false), Purposes: []string{"inventory"}, Channels: []string{"secret-a", "secret-b", "secret-d"}}, {Binding: "b-ann", Purposes: []string{"inventory"}}}
			choose(grants, nil, delegations.AllowInbox())
			conns := read("relay-list")
			Expect(conns[0].Default).To(HaveValue(BeFalse()))
			Expect(conns[0].Destinations).To(HaveLen(2))
			Expect(conns[0].Destinations[0].Name).To(Equal("#Stock"))
			raw, _ := json.Marshal(conns)
			Expect(string(raw)).NotTo(ContainSubstring("secret-"))
			req := contract.NotifyRequest{Delegation: id, Text: "Restock?", Purpose: "inventory", ConnectionID: conns[0].ConnectionID, Actions: []contract.MessageAction{{ID: "ok", Label: "OK"}}}
			for i, dest := range conns[0].Destinations {
				req.DestinationID = dest.DestinationID
				notifyResult(f.call("notes", "bg", contract.ConnectorNotifyOp, req))
				Expect(f.posts[i].Binding.NotifyChat).To(Equal(b.Channels[i].ID))
				Expect(f.posts[i].Check(ctx)).To(BeTrue())
			}
			Expect(f.bindings[b.ID].NotifyChat).To(BeEmpty())
			req.ConnectionID = conns[1].ConnectionID
			status, _ := f.call("notes", "bg", contract.ConnectorNotifyOp, req)
			Expect(status).To(Equal(http.StatusConflict))
			req.ConnectionID = conns[0].ConnectionID
			grants[0].Channels = []string{"secret-a"}
			choose(grants, nil, delegations.AllowInbox())
			Expect(f.posts[0].Check(ctx)).To(BeTrue())
			Expect(f.posts[1].Check(ctx)).To(BeFalse())
			status, _ = f.call("notes", "bg", contract.ConnectorNotifyOp, req)
			Expect(status).To(Equal(http.StatusConflict))
			b.Channels[0].Approved = false
			Expect(f.posts[0].Check(ctx)).To(BeFalse())
			Expect(f.posts).To(HaveLen(2))
			Expect(rows()).To(BeEmpty())
		})
		It("restricts automatic sends to pinned defaults, including the empty set", func() {
			choices[1].Default = new(false)
			choose(choices, nil, delegations.AllowInbox())
			conns := read("default-list")
			req := contract.NotifyRequest{Delegation: id, Text: "Hi", Purpose: "questions"}
			notifyResult(f.call("notes", "bg", contract.ConnectorNotifyOp, req))
			Expect(f.posts).To(HaveLen(1))
			Expect(f.posts[0].Binding.ID).To(Equal("b-ann"))
			req.DefaultDestinationIDs = &[]string{conns[0].DefaultDestinationID}
			choices[1].Default = new(true)
			choose(choices, nil, delegations.AllowInbox())
			notifyResult(f.call("notes", "bg", contract.ConnectorNotifyOp, req))
			Expect(f.posts).To(HaveLen(2))
			Expect(f.posts[1].Binding.ID).To(Equal("b-ann"))
			choices[0].Default = new(false)
			choose(choices, nil, delegations.AllowInbox())
			Expect(f.posts[1].Check(ctx)).To(BeFalse())
			code, _ := f.call("notes", "bg", contract.ConnectorNotifyOp, req)
			Expect(code).To(Equal(http.StatusConflict))
			Expect(rows()).To(BeEmpty())
			req.DefaultDestinationIDs = &[]string{}
			Expect(notifyResult(f.call("notes", "bg", contract.ConnectorNotifyOp, req)).Inbox).To(BeTrue())
			Expect(f.posts).To(HaveLen(2))
		})
		It("rejects malformed or empty selectors without fallback", func() {
			for _, args := range []map[string]any{{"destinationId": nil}, {"destinationId": ""}, {"destinationId": selector}, {"defaultDestinationIds": nil}, {"defaultDestinationIds": []string{"bad"}}} {
				args["delegation"], args["text"] = id, "Hi"
				code, _ := f.call("notes", "bg", contract.ConnectorNotifyOp, args)
				Expect(code).To(Equal(http.StatusBadRequest))
			}
			Expect(f.posts).To(BeEmpty())
			Expect(rows()).To(BeEmpty())
		})
		It("selects just the second connection and keeps its ID across reordering", func() {
			Expect(notifyResult(send(selector, "questions")).Connections).To(Equal(1))
			Expect(f.posts).To(HaveLen(1))
			Expect(f.posts[0].Binding.ID).To(Equal("b-sms"))
			choose([]delegations.Connection{choices[1], choices[0]}, nil)
			Expect(read("again")[0].ConnectionID).To(Equal(selector))
		})
		It("checks the target again after a queue delay", func() {
			notifyResult(send(selector, "questions"))
			check := f.posts[0].Check
			Expect(check).NotTo(BeNil())
			Expect(check(ctx)).To(BeTrue())
			b := f.bindings["b-sms"]
			changed := b
			changed.NotifyChat = "elsewhere"
			f.bindings["b-sms"] = changed
			Expect(check(ctx)).To(BeFalse())
			f.bindings["b-sms"] = b
			choose(choices[:1], nil)
			Expect(check(ctx)).To(BeFalse())
			Expect(f.store.Delete(ctx, "ann", "notes")).To(Succeed())
			choose(choices, nil)
			Expect(check(ctx)).To(BeFalse())
		})
		It("refuses a deleted agent instead of treating it as unrestricted", func() {
			b := f.bindings["b-sms"]
			b.AgentID = "deleted"
			f.bindings["b-sms"] = b
			f.host.Agents = scopingRunner{fr, nil}
			req := contract.NotifyRequest{Delegation: id, ConnectionID: selector, Purpose: "questions", Text: "Hi", ResourceID: "r1"}
			code, out := f.call("notes", "bg", contract.ConnectorNotifyOp, req)
			refusedWith(code, out, http.StatusConflict, contract.HostConflict)
			Expect(f.posts).To(BeEmpty())
			Expect(rows()).To(BeEmpty())
			b.AgentID = "ag1"
			f.bindings["b-sms"] = b
			notifyResult(f.call("notes", "bg", contract.ConnectorNotifyOp, req))
			Expect(f.posts).To(HaveLen(1))
		})
		It("rejects a selector from a revoked delegation even when the person chooses the same binding", func() {
			Expect(f.store.Delete(ctx, "ann", "notes")).To(Succeed())
			id = choose(choices, nil, delegations.AllowInbox())
			Expect(read("replaced")[1].ConnectionID).NotTo(Equal(selector))
			code, out := send(selector, "questions")
			refusedWith(code, out, http.StatusConflict, contract.HostConflict)
			Expect(f.posts).To(BeEmpty())
			Expect(rows()).To(BeEmpty())
		})
		It("never redirects a missing, invalid, stale or unauthorized target to another connection or the inbox", func() {
			for _, bad := range []any{nil, "", 1, "b-sms"} {
				code, out := send(bad, "questions")
				refusedWith(code, out, http.StatusBadRequest, contract.HostBadRequest)
			}
			for _, purpose := range []string{"results", ""} {
				code, out := send(selector, purpose)
				refusedWith(code, out, http.StatusConflict, contract.HostConflict)
			}
			b := f.bindings["b-sms"]
			for _, change := range []func(*NotifyBinding){
				func(b *NotifyBinding) { b.Enabled = false },
				func(b *NotifyBinding) { b.NotifyChat = "" },
				func(b *NotifyBinding) { b.Owner = "bob" },
			} {
				copy := b
				change(&copy)
				f.bindings["b-sms"] = copy
				code, _ := send(selector, "questions")
				Expect(code).NotTo(Equal(http.StatusOK))
			}
			f.bindings["b-sms"] = b
			f.denied["ann"] = true
			code, out := send(selector, "questions")
			refusedWith(code, out, http.StatusForbidden, contract.HostScope)
			f.denied["ann"] = false
			choose(choices[:1], nil, delegations.AllowInbox())
			code, out = send(selector, "questions")
			refusedWith(code, out, http.StatusConflict, contract.HostConflict)
			Expect(f.posts).To(BeEmpty())
			Expect(rows()).To(BeEmpty())
		})
		It("checks the selected agent's resource limit and refuses a failed lookup", func() {
			b := f.bindings["b-sms"]
			b.AgentID = "ag"
			f.bindings["b-sms"] = b
			req := contract.NotifyRequest{Delegation: id, ConnectionID: selector, Purpose: "questions", Text: "Hi", ResourceID: "r1"}
			sc := scopingRunner{fr, map[string]map[string]*contract.AgentLimit{"ag": {"notes": limitOf("r2", "read")}}}
			f.host.Agents = sc
			code, out := f.call("notes", "bg", contract.ConnectorNotifyOp, req)
			refusedWith(code, out, http.StatusConflict, contract.HostConflict)
			f.host.Agents = failingScoper{sc}
			code, out = f.call("notes", "bg", contract.ConnectorNotifyOp, req)
			refusedWith(code, out, http.StatusConflict, contract.HostConflict)
			Expect(f.posts).To(BeEmpty())
			Expect(rows()).To(BeEmpty())
			f.host.Agents = sc
			req.ResourceID = "r2"
			notifyResult(f.call("notes", "bg", contract.ConnectorNotifyOp, req))
			Expect(f.posts).To(HaveLen(1))
			Expect(f.posts[0].Binding.ID).To(Equal("b-sms"))
		})
	})

	Describe("agent.run by role", func() {
		var id string
		BeforeEach(func() {
			id = choose(nil, []delegations.DelegatedAgent{{Agent: "ag1", Roles: []string{"worker"}}, {Agent: "ag2", Roles: []string{"checker"}}})
		})
		run := func(args map[string]any) (int, contract.HostResponse) {
			args["delegation"], args["input"] = id, "x"
			return f.call("notes", "bg", contract.AgentRunOp, args)
		}

		It("runs the agent that the person gave the role", func() {
			code, out := run(map[string]any{"agentRole": "checker"})
			Expect(code).To(Equal(http.StatusOK), "%+v", out)
			Expect(fr.starts).To(HaveLen(1))
			Expect(fr.starts[0].AgentID).To(Equal("ag2"))
		})

		It("runs an agent without a role only when the add-on names it", func() {
			_, err := f.store.SetAgents(ctx, "ann", "notes", []delegations.DelegatedAgent{{Agent: "ag1", Roles: []string{"worker"}}, {Agent: "ag2"}}, time.Now())
			Expect(err).NotTo(HaveOccurred())
			code, out := run(map[string]any{"agentId": "ag2"})
			Expect(code).To(Equal(http.StatusOK), "%+v", out)
			Expect(fr.starts).To(HaveLen(1))
			Expect(fr.starts[0].AgentID).To(Equal("ag2"))
			code, out = run(map[string]any{"agentRole": "checker"})
			refusedWith(code, out, http.StatusConflict, contract.HostConflict)
			Expect(fr.starts).To(HaveLen(1))
		})

		It("refuses a role the add-on does not declare, a role nobody fills, and a role with an agent ID", func() {
			code, out := run(map[string]any{"agentRole": "boss"})
			refusedWith(code, out, http.StatusBadRequest, contract.HostBadRequest)
			_, err := f.store.SetAgents(ctx, "ann", "notes", []delegations.DelegatedAgent{{Agent: "ag1", Roles: []string{"worker"}}}, time.Now())
			Expect(err).NotTo(HaveOccurred())
			code, out = run(map[string]any{"agentRole": "checker"})
			refusedWith(code, out, http.StatusConflict, contract.HostConflict)
			code, out = run(map[string]any{"agentRole": "worker", "agentId": "ag1"})
			refusedWith(code, out, http.StatusBadRequest, contract.HostBadRequest)
			Expect(fr.starts).To(BeEmpty())
		})
	})
})
