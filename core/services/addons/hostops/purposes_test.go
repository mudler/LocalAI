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
		Expect(view.Connections).To(Equal([]contract.DelegationConnection{{Kind: "telegram", Name: "Ann's bot", Buttons: true, Purposes: []string{"questions"}}}))
		Expect(view.Agents[0].Roles).To(Equal([]string{"worker"}))
		Expect(view.Agents[1].Roles).To(BeEmpty())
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
