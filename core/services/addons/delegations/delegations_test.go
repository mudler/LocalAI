// SPDX-License-Identifier: MIT
package delegations_test

import (
	"context"
	"github.com/mudler/LocalAI/core/services/addons/delegations"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

func TestDelegations(t *testing.T) {
	RegisterFailHandler(Fail)
	RunSpecs(t, "Add-on delegations suite")
}

// registerStoreContract runs the same specs against every store.
func registerStoreContract(open func() delegations.Store) {
	It("persists explicit grants and the route needed to recheck a reply, keeping the legacy automatic subset", func() {
		ctx, s, now := context.Background(), open(), time.Now()
		d, err := s.Put(ctx, "u1", "notes", "auto", "", now)
		Expect(err).NotTo(HaveOccurred())
		grants := []delegations.Connection{{Binding: "target", Default: new(false), Channels: []string{"one"}}, {Binding: "auto"}}
		_, err = s.SetAgents(ctx, "u1", "notes", nil, now, delegations.WithConnections(grants))
		Expect(err).NotTo(HaveOccurred())
		saved, ok, err := s.ByID(ctx, d.ID)
		Expect(err).NotTo(HaveOccurred())
		Expect(ok).To(BeTrue())
		Expect(saved.Binding).To(Equal("auto"))
		Expect(saved.More.Connections).To(Equal(grants[1:]))
		Expect(saved.Connections()).To(Equal(grants))
		a := delegations.Action{Token: "test", Notification: "n", Delegation: d.ID, UserID: "u1", AddonID: "notes", Binding: "target", Chat: "one", CreatedAt: now, ExpiresAt: now.Add(time.Hour), Route: &delegations.NotificationRoute{DestinationID: "opaque", ConnectionID: "another", ResourceID: "resource", Purpose: "inventory"}}
		Expect(s.AddActions(ctx, []delegations.Action{a})).To(Succeed())
		got, ok, err := s.ActionByToken(ctx, a.Token)
		Expect(err).NotTo(HaveOccurred())
		Expect(ok).To(BeTrue())
		Expect(got.Route).To(Equal(a.Route))
	})
	It("keeps the mode and the excluded tools of each agent, and reads an older record as a list", func() {
		ctx, s, now := context.Background(), open(), time.Now()
		d, err := s.Put(ctx, "u1", "notes", "", "", now)
		Expect(err).NotTo(HaveOccurred())
		_, err = s.SetAgents(ctx, "u1", "notes", []delegations.DelegatedAgent{
			{Agent: "a1", Mode: delegations.ModeInherit, Excluded: []delegations.ExcludedTool{{Name: "job"}, {Name: "bash"}, {Name: "job"}, {Name: ""}}},
			{Agent: "a2", Tools: []delegations.AgentTool{{Name: "x", Source: "host", Hash: "h"}}},
		}, now)
		Expect(err).NotTo(HaveOccurred())
		got, _, err := s.ByID(ctx, d.ID)
		Expect(err).NotTo(HaveOccurred())
		Expect(got.Agents()[0].Inherits()).To(BeTrue())
		Expect(got.Agents()[0].Excluded).To(Equal([]delegations.ExcludedTool{{Name: "bash"}, {Name: "job"}}))
		Expect(got.Agents()[1].Inherits()).To(BeFalse())
		// A rewrite that keeps the agents keeps the mode.
		kept, err := s.Put(ctx, "u1", "notes", "b1", "", now.Add(time.Second))
		Expect(err).NotTo(HaveOccurred())
		Expect(kept.Agents()[0].Inherits()).To(BeTrue())
		// A release that knows no mode rewrites the row without More.
		kept.UpdatedAt = now.Add(time.Hour)
		kept.Agent = "a1"
		Expect(kept.Agents()[0].Inherits()).To(BeFalse())
		Expect(kept.Agents()[0].Excluded).To(BeEmpty())
	})
	It("gives one handle for a conversation, and takes the handles back with the delegation", func() {
		ctx, s, now := context.Background(), open(), time.Now()
		d, err := s.Put(ctx, "u1", "notes", "b1", "", now)
		Expect(err).NotTo(HaveOccurred())
		other, err := s.Put(ctx, "u1", "other", "b1", "", now)
		Expect(err).NotTo(HaveOccurred())
		c, err := s.Conversation(ctx, d, "chat-1", now)
		Expect(err).NotTo(HaveOccurred())
		Expect(c.Handle).To(MatchRegexp(`^cnv_[a-z2-7]{20}$`))
		Expect(c).To(HaveField("Delegation", d.ID))
		again, err := s.Conversation(ctx, d, "chat-1", now.Add(time.Hour))
		Expect(err).NotTo(HaveOccurred())
		Expect(again.Handle).To(Equal(c.Handle))
		second, err := s.Conversation(ctx, d, "chat-2", now)
		Expect(err).NotTo(HaveOccurred())
		Expect(second.Handle).NotTo(Equal(c.Handle))
		theirs, err := s.Conversation(ctx, other, "chat-1", now)
		Expect(err).NotTo(HaveOccurred())
		Expect(theirs.Handle).NotTo(Equal(c.Handle), "each add-on has its own")

		got, ok, err := s.ConversationByHandle(ctx, c.Handle)
		Expect(err).NotTo(HaveOccurred())
		Expect(ok).To(BeTrue())
		Expect(got).To(And(HaveField("ChatID", "chat-1"), HaveField("UserID", "u1"), HaveField("AddonID", "notes")))

		Expect(s.DeleteConversation(ctx, second.Handle)).To(Succeed())
		_, ok, _ = s.ConversationByHandle(ctx, second.Handle)
		Expect(ok).To(BeFalse())
		Expect(s.DeleteConversations(ctx, d.ID)).To(Succeed())
		_, ok, _ = s.ConversationByHandle(ctx, c.Handle)
		Expect(ok).To(BeFalse())

		c, err = s.Conversation(ctx, d, "chat-1", now)
		Expect(err).NotTo(HaveOccurred())
		Expect(s.Delete(ctx, "u1", "notes")).To(Succeed())
		_, ok, _ = s.ConversationByHandle(ctx, c.Handle)
		Expect(ok).To(BeFalse(), "removed with the delegation")
		_, ok, _ = s.ConversationByHandle(ctx, theirs.Handle)
		Expect(ok).To(BeTrue())
		Expect(s.DeleteAddon(ctx, "other")).To(Succeed())
		_, ok, _ = s.ConversationByHandle(ctx, theirs.Handle)
		Expect(ok).To(BeFalse())
	})

	It("keeps the consents across a change of the connection, and without any agent", func() {
		ctx, s := context.Background(), open()
		_, err := s.SetAgents(ctx, "u1", "notes", nil, time.Now(), delegations.AllowConversations(), delegations.AllowToolCalls())
		Expect(err).NotTo(HaveOccurred())
		d, err := s.Put(ctx, "u1", "notes", "b1", "", time.Now())
		Expect(err).NotTo(HaveOccurred())
		got, _, err := s.ByID(ctx, d.ID)
		Expect(err).NotTo(HaveOccurred())
		Expect(got.ConversationsAllowed()).To(BeTrue())
		Expect(got.ToolCallsAllowed()).To(BeFalse(), "tool calls need an agent")
		_, err = s.SetAgents(ctx, "u1", "notes", nil, time.Now())
		Expect(err).NotTo(HaveOccurred())
		got, _, _ = s.ByID(ctx, d.ID)
		Expect(got.ConversationsAllowed()).To(BeFalse(), "a choice replaces the consents")
	})

	var (
		ctx context.Context
		s   delegations.Store
		now time.Time
	)
	BeforeEach(func() {
		ctx = context.Background()
		s = open()
		now = time.Date(2026, 12, 3, 10, 0, 0, 0, time.UTC)
	})

	message := func(notification, addon, binding, chat string, words ...string) []delegations.Action {
		var out []delegations.Action
		for _, w := range words {
			out = append(out, delegations.Action{Token: delegations.NewToken(), Notification: notification, AddonID: addon, Delegation: "dlg_x", UserID: "u1",
				Binding: binding, Chat: chat, Action: w, Label: w, Word: w, CreatedAt: now, ExpiresAt: now.Add(time.Hour)})
		}
		return out
	}

	It("keeps one delegation per person and add-on, and its ID across changes", func() {
		_, ok, err := s.Get(ctx, "u1", "notes")
		Expect(err).NotTo(HaveOccurred())
		Expect(ok).To(BeFalse())
		d, err := s.Put(ctx, "u1", "notes", "b1", "", now)
		Expect(err).NotTo(HaveOccurred())
		Expect(d.ID).To(MatchRegexp(`^dlg_[a-z2-7]{20}$`))
		d2, err := s.Put(ctx, "u1", "notes", "b2", "qwen", now)
		Expect(err).NotTo(HaveOccurred())
		Expect(d2.ID).To(Equal(d.ID))
		Expect(d2.Binding).To(Equal("b2"))
		Expect(d2.Model).To(Equal("qwen"))
		got, ok, err := s.ByID(ctx, d.ID)
		Expect(err).NotTo(HaveOccurred())
		Expect(ok).To(BeTrue())
		Expect(got.UserID).To(Equal("u1"))
		Expect(got.AddonID).To(Equal("notes"))

		other, err := s.Put(ctx, "u2", "notes", "b9", "", now)
		Expect(err).NotTo(HaveOccurred())
		Expect(other.ID).NotTo(Equal(d.ID))
	})

	It("keeps several agents, each with its own tools and grants", func() {
		ws, mail := delegations.AgentTool{Name: "web_search", Source: "host", Hash: "h1"}, delegations.AgentTool{Name: "mail_send", Source: "connector:c1", Hash: "h2"}
		two := []delegations.DelegatedAgent{
			{Agent: "agent-1", Tools: []delegations.AgentTool{ws, ws}, Acts: []string{"act.spend", "act.spend"}},
			{Agent: "agent-2", Tools: []delegations.AgentTool{mail}},
			{Agent: "agent-1", Tools: []delegations.AgentTool{mail}, Acts: []string{"act.files"}},
			{Agent: ""},
		}
		d, err := s.SetAgents(ctx, "u1", "notes", two, now)
		Expect(err).NotTo(HaveOccurred())
		want := []delegations.DelegatedAgent{
			{Agent: "agent-1", Tools: []delegations.AgentTool{ws}, Acts: []string{"act.spend"}},
			{Agent: "agent-2", Tools: []delegations.AgentTool{mail}, Acts: []string{}},
		}
		Expect(d.Agents()).To(Equal(want))
		Expect(d.Agent).To(Equal("agent-1"), "the first agent is where an older release reads it")

		// A change of the model, later, keeps them.
		_, err = s.Put(ctx, "u1", "notes", "b1", "m", now.Add(time.Minute+123*time.Nanosecond))
		Expect(err).NotTo(HaveOccurred())
		got, _, err := s.ByID(ctx, d.ID)
		Expect(err).NotTo(HaveOccurred())
		Expect(got.Agents()).To(Equal(want))
		second, ok := got.AgentByID("agent-2")
		Expect(ok).To(BeTrue())
		Expect(second).To(Equal(want[1]))
		_, ok = got.AgentByID("agent-3")
		Expect(ok).To(BeFalse())

		// Choosing one takes the others back.
		one, err := s.SetAgents(ctx, "u1", "notes", want[1:], now)
		Expect(err).NotTo(HaveOccurred())
		Expect(one.Agents()).To(Equal(want[1:]))
		none, err := s.SetAgents(ctx, "u1", "notes", nil, now)
		Expect(err).NotTo(HaveOccurred())
		Expect(none.Agents()).To(BeEmpty())
		Expect(none.Binding).To(Equal("b1"))
	})

	It("keeps several connections with their purposes and the roles of each agent, and reads an older choice as one connection", func() {
		// A choice made before purposes: one binding that carries everything.
		d, err := s.Put(ctx, "u1", "notes", "b1", "", now)
		Expect(err).NotTo(HaveOccurred())
		Expect(d.Connections()).To(Equal([]delegations.Connection{{Binding: "b1"}}))
		Expect(d.Connections()[0].Carries("questions")).To(BeTrue())

		conns := []delegations.Connection{{Binding: "b2", Purposes: []string{"questions"}}, {Binding: "b3", Purposes: []string{"questions", "results"}}}
		_, err = s.Put(ctx, "u1", "notes", "b2", "", now.Add(time.Second))
		Expect(err).NotTo(HaveOccurred())
		agents := []delegations.DelegatedAgent{{Agent: "agent-1", Roles: []string{"worker", "checker", "worker"}}, {Agent: "agent-2", Roles: []string{"lead"}}}
		d, err = s.SetAgents(ctx, "u1", "notes", agents, now.Add(2*time.Second), delegations.WithConnections(conns), delegations.AllowInbox())
		Expect(err).NotTo(HaveOccurred())
		Expect(d.Connections()).To(Equal(conns))
		Expect(d.Connections()[0].Carries("results")).To(BeFalse())
		Expect(d.InboxAllowed()).To(BeTrue())
		Expect(d.Agents()[0].Roles).To(Equal([]string{"checker", "worker"}))
		lead, ok := d.AgentWithRole("lead")
		Expect(ok).To(BeTrue())
		Expect(lead.Agent).To(Equal("agent-2"))
		_, ok = d.AgentWithRole("nobody")
		Expect(ok).To(BeFalse())

		// A change of the model keeps them; a read through ByID sees the same.
		_, err = s.Put(ctx, "u1", "notes", "b2", "m", now.Add(3*time.Second))
		Expect(err).NotTo(HaveOccurred())
		got, _, err := s.ByID(ctx, d.ID)
		Expect(err).NotTo(HaveOccurred())
		Expect(got.Connections()).To(Equal(conns))
		Expect(got.Agents()[1].Roles).To(Equal([]string{"lead"}))

		// Another first binding, written as an older release writes it, reads as
		// that binding alone: the list no longer belongs to the record.
		_, err = s.Put(ctx, "u1", "notes", "b9", "m", now.Add(4*time.Second))
		Expect(err).NotTo(HaveOccurred())
		got, _, _ = s.ByID(ctx, d.ID)
		Expect(got.Connections()).To(Equal([]delegations.Connection{{Binding: "b9"}}))

		// A choice without connections clears the list.
		_, err = s.Put(ctx, "u1", "notes", "b2", "", now.Add(5*time.Second))
		Expect(err).NotTo(HaveOccurred())
		got, err = s.SetAgents(ctx, "u1", "notes", nil, now.Add(6*time.Second))
		Expect(err).NotTo(HaveOccurred())
		Expect(got.Connections()).To(Equal([]delegations.Connection{{Binding: "b2"}}))
	})

	It("remembers that the person agreed to show the tool names, until the agents are chosen without it", func() {
		one := []delegations.DelegatedAgent{{Agent: "agent-1"}}
		d, err := s.SetAgents(ctx, "u1", "notes", one, now)
		Expect(err).NotTo(HaveOccurred())
		Expect(d.ToolNamesShown()).To(BeFalse())
		d, err = s.SetAgents(ctx, "u1", "notes", one, now, delegations.ShowToolNames())
		Expect(err).NotTo(HaveOccurred())
		Expect(d.ToolNamesShown()).To(BeTrue())
		_, err = s.Put(ctx, "u1", "notes", "b1", "", now.Add(time.Minute))
		Expect(err).NotTo(HaveOccurred())
		got, _, err := s.ByID(ctx, d.ID)
		Expect(err).NotTo(HaveOccurred())
		Expect(got.ToolNamesShown()).To(BeTrue(), "a change of the connection keeps it")
		Expect(got.Agents()).To(HaveLen(1))
		d, err = s.SetAgents(ctx, "u1", "notes", one, now)
		Expect(err).NotTo(HaveOccurred())
		Expect(d.ToolNamesShown()).To(BeFalse())
		d, err = s.SetAgents(ctx, "u1", "notes", nil, now, delegations.ShowToolNames())
		Expect(err).NotTo(HaveOccurred())
		Expect(d.ToolNamesShown()).To(BeFalse(), "no agent, nothing to show")
	})

	It("keeps the agent and its allowed tools beside the binding and the model", func() {
		ws, rf := delegations.AgentTool{Name: "web_search", Source: "host", Hash: "h1"}, delegations.AgentTool{Name: "read_file", Source: "host", Hash: "h2"}
		d, err := s.SetAgent(ctx, "u1", "notes", "agent-1", delegations.AgentChoice{Tools: []delegations.AgentTool{ws, rf, ws}, Acts: []string{"act.spend", "act.files", "act.spend"}}, now)
		Expect(err).NotTo(HaveOccurred())
		Expect(d.Agent).To(Equal("agent-1"))
		Expect(d.AgentTools).To(Equal([]delegations.AgentTool{rf, ws}))
		Expect(d.AgentActs).To(Equal([]string{"act.files", "act.spend"}))
		d2, err := s.Put(ctx, "u1", "notes", "b1", "m", now)
		Expect(err).NotTo(HaveOccurred())
		Expect(d2.ID).To(Equal(d.ID))
		got, ok, err := s.ByID(ctx, d.ID)
		Expect(err).NotTo(HaveOccurred())
		Expect(ok).To(BeTrue())
		Expect(got.Agent).To(Equal("agent-1"))
		Expect(got.AgentTools).To(Equal([]delegations.AgentTool{rf, ws}), "the source and the digest are kept")
		Expect(got.AgentActs).To(Equal([]string{"act.files", "act.spend"}))
		Expect(got.Binding).To(Equal("b1"))
		cleared, err := s.SetAgent(ctx, "u1", "notes", "", delegations.AgentChoice{Tools: []delegations.AgentTool{ws}, Acts: []string{"act.spend"}}, now)
		Expect(err).NotTo(HaveOccurred())
		Expect(cleared.Agent).To(BeEmpty())
		Expect(cleared.AgentTools).To(BeEmpty())
		Expect(cleared.AgentActs).To(BeEmpty())
		Expect(cleared.Binding).To(Equal("b1"))
	})

	It("gives a new ID after the person clears the choice", func() {
		d, _ := s.Put(ctx, "u1", "notes", "b1", "", now)
		Expect(s.Delete(ctx, "u1", "notes")).To(Succeed())
		_, ok, _ := s.ByID(ctx, d.ID)
		Expect(ok).To(BeFalse())
		again, _ := s.Put(ctx, "u1", "notes", "b1", "", now)
		Expect(again.ID).NotTo(Equal(d.ID))
		Expect(s.Delete(ctx, "u1", "missing")).To(Succeed())
	})

	It("consumes a message once, delivers the answer once, and keeps add-ons apart", func() {
		m := message("n1", "notes", "b1", "c1", "yes", "no")
		Expect(s.AddActions(ctx, m)).To(Succeed())
		Expect(s.AddActions(ctx, message("n2", "other", "b1", "c1", "go"))).To(Succeed())

		won, err := s.Consume(ctx, m[1].Token, delegations.Sender{ID: "42", Name: "Ann"}, "button", now)
		Expect(err).NotTo(HaveOccurred())
		Expect(won).To(BeTrue())
		won, err = s.Consume(ctx, m[0].Token, delegations.Sender{ID: "43"}, "button", now)
		Expect(err).NotTo(HaveOccurred())
		Expect(won).To(BeFalse(), "the second answer to the same message")

		Expect(s.Pending(ctx, "other", 10)).To(BeEmpty())
		got, err := s.Pending(ctx, "notes", 10)
		Expect(err).NotTo(HaveOccurred())
		Expect(got).To(HaveLen(1))
		Expect(got[0].Action).To(Equal("no"))
		Expect(got[0].SenderID).To(Equal("42"))
		Expect(got[0].Via).To(Equal("button"))
	})

	It("keeps an answer until the add-on acknowledges it, and only its own add-on can", func() {
		m := message("n1", "notes", "b1", "c1", "yes")
		Expect(s.AddActions(ctx, m)).To(Succeed())
		won, err := s.Consume(ctx, m[0].Token, delegations.Sender{ID: "42"}, "reply", now)
		Expect(err).NotTo(HaveOccurred())
		Expect(won).To(BeTrue())

		// A read that never reached the add-on loses nothing.
		Expect(s.Pending(ctx, "notes", 10)).To(HaveLen(1))
		Expect(s.Pending(ctx, "notes", 10)).To(HaveLen(1))
		Expect(s.Ack(ctx, "other", []string{"n1"}, now)).To(Succeed())
		Expect(s.Pending(ctx, "notes", 10)).To(HaveLen(1), "another add-on cannot acknowledge it")
		Expect(s.Ack(ctx, "notes", []string{"n1", "unknown"}, now)).To(Succeed())
		Expect(s.Pending(ctx, "notes", 10)).To(BeEmpty())
		Expect(s.Ack(ctx, "notes", nil, now)).To(Succeed())
	})

	It("keeps an answer that is not acknowledged past the expiry of its message", func() {
		m := message("n1", "notes", "b1", "c1", "yes", "no")
		Expect(s.AddActions(ctx, m)).To(Succeed())
		won, _ := s.Consume(ctx, m[0].Token, delegations.Sender{ID: "42"}, "button", now)
		Expect(won).To(BeTrue())
		Expect(s.Sweep(ctx, now.Add(3*24*time.Hour))).To(Succeed())
		Expect(s.Pending(ctx, "notes", 10)).To(HaveLen(1))
		_, ok, _ := s.ActionByToken(ctx, m[1].Token)
		Expect(ok).To(BeFalse(), "the action nobody chose goes")
		Expect(s.Ack(ctx, "notes", []string{"n1"}, now.Add(3*24*time.Hour))).To(Succeed())
		Expect(s.Sweep(ctx, now.Add(5*24*time.Hour))).To(Succeed())
		_, ok, _ = s.ActionByToken(ctx, m[0].Token)
		Expect(ok).To(BeFalse(), "an acknowledged answer goes after a day")
	})

	It("drops a message whose post failed", func() {
		Expect(s.AddActions(ctx, message("n1", "notes", "b1", "c1", "yes", "no"))).To(Succeed())
		keep := message("n2", "notes", "b1", "c1", "yes")
		Expect(s.AddActions(ctx, keep)).To(Succeed())
		Expect(s.DeleteNotification(ctx, "n1")).To(Succeed())
		_, ok, _ := s.LatestByWord(ctx, "b1", "c1", "no", now)
		Expect(ok).To(BeFalse())
		_, ok, _ = s.ActionByToken(ctx, keep[0].Token)
		Expect(ok).To(BeTrue())
	})

	It("drops one copy of a message, and the copy on another connection keeps its answer", func() {
		one := message("n1", "notes", "b1", "c1", "yes")
		two := message("n1", "notes", "b2", "c2", "yes")
		Expect(s.AddActions(ctx, append(one, two...))).To(Succeed())
		Expect(s.DeleteNotificationOn(ctx, "n1", "b1")).To(Succeed())
		_, ok, _ := s.ActionByToken(ctx, one[0].Token)
		Expect(ok).To(BeFalse())
		_, ok, _ = s.ActionByToken(ctx, two[0].Token)
		Expect(ok).To(BeTrue())
	})

	It("forgets an add-on: its delegations and its pending answers", func() {
		d, _ := s.Put(ctx, "u1", "notes", "b1", "m", now)
		other, _ := s.Put(ctx, "u1", "other", "b1", "m", now)
		m := message("n1", "notes", "b1", "c1", "yes")
		Expect(s.AddActions(ctx, m)).To(Succeed())
		Expect(s.AddActions(ctx, message("n2", "other", "b1", "c1", "go"))).To(Succeed())
		won, _ := s.Consume(ctx, m[0].Token, delegations.Sender{ID: "42"}, "button", now)
		Expect(won).To(BeTrue())
		ids, err := s.Addons(ctx)
		Expect(err).NotTo(HaveOccurred())
		Expect(ids).To(ConsistOf("notes", "other"))

		Expect(s.DeleteAddon(ctx, "notes")).To(Succeed())
		_, ok, _ := s.ByID(ctx, d.ID)
		Expect(ok).To(BeFalse())
		Expect(s.Pending(ctx, "notes", 10)).To(BeEmpty())
		_, ok, _ = s.ByID(ctx, other.ID)
		Expect(ok).To(BeTrue())
		ids, _ = s.Addons(ctx)
		Expect(ids).To(ConsistOf("other"))
	})

	It("does not consume an expired action", func() {
		m := message("n1", "notes", "b1", "c1", "yes")
		Expect(s.AddActions(ctx, m)).To(Succeed())
		won, err := s.Consume(ctx, m[0].Token, delegations.Sender{ID: "1"}, "button", now.Add(2*time.Hour))
		Expect(err).NotTo(HaveOccurred())
		Expect(won).To(BeFalse())
		won, _ = s.Consume(ctx, "missing", delegations.Sender{ID: "1"}, "button", now)
		Expect(won).To(BeFalse())
	})

	It("finds a reply word in the newest open message of that chat only", func() {
		older := message("n1", "notes", "b1", "c1", "approve")
		Expect(s.AddActions(ctx, older)).To(Succeed())
		newer := message("n2", "notes", "b1", "c1", "approve")
		newer[0].CreatedAt = now.Add(time.Minute)
		Expect(s.AddActions(ctx, newer)).To(Succeed())
		Expect(s.AddActions(ctx, message("n3", "notes", "b1", "c2", "deny"))).To(Succeed())

		a, ok, err := s.LatestByWord(ctx, "b1", "c1", "approve", now)
		Expect(err).NotTo(HaveOccurred())
		Expect(ok).To(BeTrue())
		Expect(a.Notification).To(Equal("n2"))
		_, ok, _ = s.LatestByWord(ctx, "b1", "c1", "deny", now)
		Expect(ok).To(BeFalse(), "a word of another chat")
		_, ok, _ = s.LatestByWord(ctx, "b2", "c1", "approve", now)
		Expect(ok).To(BeFalse(), "a word of another binding")
		_, ok, _ = s.LatestByWord(ctx, "b1", "c1", "approve", now.Add(2*time.Hour))
		Expect(ok).To(BeFalse(), "an expired word")
	})

	It("lets only one of many concurrent answers win", func() {
		m := message("n1", "notes", "b1", "c1", "a", "b", "c", "d")
		Expect(s.AddActions(ctx, m)).To(Succeed())
		var wins atomic.Int32
		var wg sync.WaitGroup
		for i := 0; i < 16; i++ {
			wg.Add(1)
			go func(i int) {
				defer wg.Done()
				defer GinkgoRecover()
				won, err := s.Consume(ctx, m[i%4].Token, delegations.Sender{ID: "x"}, "button", now)
				Expect(err).NotTo(HaveOccurred())
				if won {
					wins.Add(1)
				}
			}(i)
		}
		wg.Wait()
		Expect(wins.Load()).To(Equal(int32(1)))
	})

	It("sweeps old actions and read answers", func() {
		m := message("n1", "notes", "b1", "c1", "a")
		Expect(s.AddActions(ctx, m)).To(Succeed())
		Expect(s.Sweep(ctx, now.Add(25*time.Hour+time.Hour))).To(Succeed())
		_, ok, _ := s.ActionByToken(ctx, m[0].Token)
		Expect(ok).To(BeFalse())
	})
}

var _ = Describe("file store", func() {
	registerStoreContract(func() delegations.Store {
		s, err := delegations.NewFileStore(filepath.Join(GinkgoT().TempDir(), "d.json"))
		Expect(err).NotTo(HaveOccurred())
		return s
	})

	It("writes the file only when something changed", func() {
		path := filepath.Join(GinkgoT().TempDir(), "d.json")
		s, _ := delegations.NewFileStore(path)
		ctx := context.Background()
		now := time.Now()
		_, err := s.Put(ctx, "u1", "notes", "b1", "m", now)
		Expect(err).NotTo(HaveOccurred())
		before, err := os.Stat(path)
		Expect(err).NotTo(HaveOccurred())
		Expect(os.Chtimes(path, before.ModTime().Add(-time.Hour), before.ModTime().Add(-time.Hour))).To(Succeed())
		old, _ := os.Stat(path)
		for range 3 {
			Expect(s.Pending(ctx, "notes", 10)).To(BeEmpty())
			Expect(s.Ack(ctx, "notes", []string{"none"}, now)).To(Succeed())
			Expect(s.Sweep(ctx, now)).To(Succeed())
			Expect(s.Delete(ctx, "u9", "missing")).To(Succeed())
			Expect(s.DeleteNotification(ctx, "none")).To(Succeed())
		}
		after, _ := os.Stat(path)
		Expect(after.ModTime()).To(Equal(old.ModTime()), "a poll that changes nothing must not rewrite the file")
	})

	It("survives a restart", func() {
		path := filepath.Join(GinkgoT().TempDir(), "d.json")
		s, _ := delegations.NewFileStore(path)
		d, err := s.Put(context.Background(), "u1", "notes", "b1", "m", time.Now())
		Expect(err).NotTo(HaveOccurred())
		again, err := delegations.NewFileStore(path)
		Expect(err).NotTo(HaveOccurred())
		got, ok, _ := again.ByID(context.Background(), d.ID)
		Expect(ok).To(BeTrue())
		Expect(got.Model).To(Equal("m"))
	})
})

var _ = Describe("a delegations file of release 5.2.0", func() {
	It("reads and keeps working as it was", func() {
		path := filepath.Join(GinkgoT().TempDir(), "addon-delegations.json")
		Expect(os.WriteFile(path, []byte(`{"delegations":[{"id":"dlg_aaaaaaaaaaaaaaaaaaaa","userId":"u1","addonId":"notes","binding":"b1","model":"m",`+
			`"agent":"agent-1","agentTools":[{"name":"web_search","source":"host","hash":"h1"}],"agentActs":["act.spend"],"updatedAt":"2026-11-30T10:00:00.123456789Z"}],"actions":null}`), 0o600)).To(Succeed())
		s, err := delegations.NewFileStore(path)
		Expect(err).NotTo(HaveOccurred())
		d, ok, err := s.ByID(context.Background(), "dlg_aaaaaaaaaaaaaaaaaaaa")
		Expect(err).NotTo(HaveOccurred())
		Expect(ok).To(BeTrue())
		want := []delegations.DelegatedAgent{{Agent: "agent-1", Tools: []delegations.AgentTool{{Name: "web_search", Source: "host", Hash: "h1"}}, Acts: []string{"act.spend"}}}
		Expect(d.Agents()).To(Equal(want))
		d, err = s.Put(context.Background(), "u1", "notes", "b2", "m", time.Now())
		Expect(err).NotTo(HaveOccurred())
		Expect(d.ID).To(Equal("dlg_aaaaaaaaaaaaaaaaaaaa"))
		Expect(d.Agents()).To(Equal(want))
	})
})
