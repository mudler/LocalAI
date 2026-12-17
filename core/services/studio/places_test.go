// SPDX-License-Identifier: MIT
package studio_test

import (
	"context"
	"log/slog"
	"time"

	"github.com/mudler/LocalAI/core/services/addons/delegations"
	"github.com/mudler/LocalAI/core/services/studio"
	"github.com/mudler/LocalAI/core/services/studio/agents"
	"github.com/mudler/LocalAI/core/services/studio/connectors"
	"github.com/mudler/LocalAI/core/services/studio/resourcesets"
	"github.com/mudler/LocalAI/pkg/addons/contract"
	"github.com/mudler/LocalAI/tests/studiobot"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

// placeStore adds to the sender log entries as an earlier host wrote them.
type placeStore struct {
	connectors.Store
	old []connectors.Sender
}

func (s *placeStore) NoteSender(ctx context.Context, binding, sender string, n connectors.SenderNote) error {
	return s.Store.(connectors.SenderNoter).NoteSender(ctx, binding, sender, n)
}

func (s *placeStore) Senders(ctx context.Context, binding string, limit int) ([]connectors.Sender, error) {
	out, err := s.Store.Senders(ctx, binding, limit)
	return append(out, s.old...), err
}

var _ = Describe("places a message can go to", func() {
	ctx := context.Background()

	var (
		sh      *shared
		r       *trigRig
		store   connectors.Store
		grants  *delegations.FileStore
		conns   *studio.Connectors
		refused map[string]bool
	)
	now := func() time.Time { return sh.clock.Now() }

	BeforeEach(func() {
		sh = newShared()
		notes := addonTool("notes", "write")
		notes.ResourceScoped, notes.ResourceDefaultAll = true, true
		sh.addons.tools[alice] = append(sh.addons.tools[alice], notes)
		r = sh.rig(nil, studio.TriggerOptions{})
		store = &placeStore{Store: connStore()}
		var err error
		grants, err = delegations.NewFileStore("")
		Expect(err).NotTo(HaveOccurred())
		refused = map[string]bool{}
		// Made-up platforms: the list names no add-on and no kind.
		tr := studiobot.NewTransport(
			studiobot.Addon{ID: "pigeon", Kind: contract.ConnectorKind{ID: "pigeon", Title: "Pigeon", Delivery: contract.DeliveryPull}},
			studiobot.Addon{ID: "vault", Kind: contract.ConnectorKind{ID: "vault", Title: "Vault", ToolOnly: true}},
		)
		conns, err = studio.NewConnectors(r.svc, studio.ConnectorOptions{Store: store, Transport: tr, Clock: now,
			AddonActions: grants, Logger: slog.New(slog.DiscardHandler),
			Access: func(_ context.Context, _, addon string) error {
				if refused[addon] {
					return connectors.ErrForbidden
				}
				return nil
			}})
		Expect(err).NotTo(HaveOccurred())
		DeferCleanup(conns.Close)
	})

	put := func(b connectors.Binding) connectors.Binding {
		if b.Owner == "" {
			b.Owner = alice
		}
		if b.Kind == "" {
			b.Kind, b.AddonID = "pigeon", "pigeon"
		}
		if b.Name == "" {
			b.Name = b.ID
		}
		if b.AgentID == "" {
			b.AgentID = "agent-" + b.ID
		}
		b.Enabled = true
		Expect(store.PutBinding(ctx, b)).To(Succeed())
		return b
	}
	// wrote logs a message of a sender, as the manager does.
	wrote := func(binding, sender string, n connectors.SenderNote) {
		Expect(store.RecordSender(ctx, binding, sender, "Name of "+sender, true, now())).To(Succeed())
		Expect(store.(connectors.SenderNoter).NoteSender(ctx, binding, sender, n)).To(Succeed())
	}
	places := func(q studio.PlaceQuery) []studio.Place {
		out, err := conns.Places(ctx, alice, q)
		Expect(err).NotTo(HaveOccurred())
		return out
	}
	// chats are the places of connections, by chat.
	chats := func(q studio.PlaceQuery) map[string]studio.Place {
		out := map[string]studio.Place{}
		for _, p := range places(q) {
			if p.Type != studio.PlaceInbox {
				Expect(out).NotTo(HaveKey(p.Chat))
				out[p.Chat] = p
			}
		}
		return out
	}

	It("always offers the LocalAI inbox, last", func() {
		Expect(places(studio.PlaceQuery{})).To(Equal([]studio.Place{{ID: studio.PlaceInboxID, Type: studio.PlaceInbox, Name: "LocalAI notifications", State: studio.PlaceOK}}))
		put(connectors.Binding{ID: "b1", Channels: []connectors.Channel{{ID: "C1"}}})
		out := places(studio.PlaceQuery{})
		Expect(out).To(HaveLen(2))
		Expect(out[1].ID).To(Equal(studio.PlaceInboxID))
	})

	It("lists the channels of a connection, approved or not", func() {
		put(connectors.Binding{ID: "b1", Channels: []connectors.Channel{{ID: "C1", Label: "#ops", Approved: true}, {ID: "C2"}}})
		got := chats(studio.PlaceQuery{})
		Expect(got).To(HaveLen(2))
		Expect(got["C1"]).To(And(HaveField("Type", studio.PlaceChannel), HaveField("Name", "#ops"), HaveField("Binding", "b1"),
			HaveField("State", studio.PlaceOK), HaveField("Reason", ""), HaveField("Unverified", true)))
		// No name is known: the raw ID is not one.
		Expect(got["C2"].Name).To(BeEmpty())
		Expect(got["C1"].ID).NotTo(ContainSubstring("C1"))
		Expect(got["C1"].ID).NotTo(Equal(got["C2"].ID))
		Expect(chats(studio.PlaceQuery{})["C1"].ID).To(Equal(got["C1"].ID))
	})

	It("lists the notification chat and the owner's verified chat", func() {
		put(connectors.Binding{ID: "b1", NotifyChat: "N1", Paired: []connectors.PairedSender{
			{SenderID: "me", At: now(), Chat: "D-me", Me: true},
			{SenderID: "friend", At: now(), Chat: "D-friend"},
		}})
		got := chats(studio.PlaceQuery{})
		Expect(got).To(HaveLen(2))
		Expect(got["D-me"]).To(And(HaveField("Type", studio.PlaceOwn), HaveField("Unverified", false)))
		// Nothing says what N1 is.
		Expect(got["N1"]).To(And(HaveField("Type", studio.PlaceGroup), HaveField("Unverified", true)))
	})

	It("takes the chat that notices go to without a setting", func() {
		put(connectors.Binding{ID: "b1", Allow: []string{"u1"}})
		wrote("b1", "u1", connectors.SenderNote{Chat: "D1", Direct: true})
		Expect(chats(studio.PlaceQuery{})["D1"]).To(And(HaveField("Type", studio.PlaceOwn), HaveField("Unverified", true)))
	})

	It("lists the group chats and channels of the sender log", func() {
		put(connectors.Binding{ID: "b1"})
		wrote("b1", "u1", connectors.SenderNote{Chat: "G1", ChatName: "team"})
		// A later direct message keeps the group.
		wrote("b1", "u1", connectors.SenderNote{Chat: "D1", Direct: true})
		wrote("b1", "u2", connectors.SenderNote{Chat: "G2", Reason: connectors.ReasonNotAddressed})
		got := chats(studio.PlaceQuery{})
		Expect(got).To(HaveLen(2))
		Expect(got["G1"]).To(And(HaveField("Type", studio.PlaceGroup), HaveField("Name", "team"), HaveField("Unverified", true)))
		Expect(got).To(HaveKey("G2"))
	})

	It("never lists the direct chat of another person", func() {
		put(connectors.Binding{ID: "b1", Channels: []connectors.Channel{{ID: "D-other", Label: "Bob"}, {ID: "4242"}, {ID: "D-friend"}},
			Paired: []connectors.PairedSender{{SenderID: "friend", At: now(), Chat: "D-friend"}, {SenderID: "f2", At: now(), Chat: "D-f2"}}})
		wrote("b1", "bob", connectors.SenderNote{Chat: "D-other", Direct: true})
		// A platform whose private chat has the ID of the person.
		wrote("b1", "4242", connectors.SenderNote{Chat: "4242", Reason: connectors.ReasonNotListed})
		// A log entry from before the host kept direct chats says nothing.
		store.(*placeStore).old = []connectors.Sender{{Binding: "b1", ID: "old", Chat: "D-old"}}
		Expect(chats(studio.PlaceQuery{})).To(BeEmpty())
	})

	It("lists one place per connection and chat", func() {
		put(connectors.Binding{ID: "b1", NotifyChat: "C1", Channels: []connectors.Channel{{ID: "C1", Label: "#ops"}}})
		put(connectors.Binding{ID: "b2", Channels: []connectors.Channel{{ID: "C1", Label: "#ops"}}})
		wrote("b1", "u1", connectors.SenderNote{Chat: "C1", ChatName: "ops"})
		out := places(studio.PlaceQuery{})
		Expect(out).To(HaveLen(3))
		Expect([]string{out[0].Binding, out[1].Binding}).To(Equal([]string{"b1", "b2"}))
		Expect(out[0]).To(And(HaveField("Type", studio.PlaceChannel), HaveField("Name", "#ops")))
		Expect(out[0].ID).NotTo(Equal(out[1].ID))
	})

	It("leaves out the connections of another user", func() {
		put(connectors.Binding{ID: "b1", Owner: "bob", Channels: []connectors.Channel{{ID: "C1"}}})
		Expect(chats(studio.PlaceQuery{})).To(BeEmpty())
	})

	It("says why a place is unavailable", func() {
		off := put(connectors.Binding{ID: "off", Channels: []connectors.Channel{{ID: "C-off"}}})
		off.Enabled = false
		Expect(store.PutBinding(ctx, off)).To(Succeed())
		put(connectors.Binding{ID: "tool", Kind: "vault", AddonID: "vault", Channels: []connectors.Channel{{ID: "C-tool"}}})
		put(connectors.Binding{ID: "gone", Kind: "absent", AddonID: "absent", Channels: []connectors.Channel{{ID: "C-gone"}}})
		got := chats(studio.PlaceQuery{})
		for chat, reason := range map[string]string{"C-off": studio.DestinationOff, "C-tool": studio.DestinationToolOnly, "C-gone": studio.DestinationAddonOff} {
			Expect(got[chat]).To(And(HaveField("State", studio.PlaceUnavailable), HaveField("Reason", reason)), chat)
		}
		refused["pigeon"] = true
		Expect(chats(studio.PlaceQuery{})["C-off"].Reason).To(Equal(studio.DestinationAddonOff))
	})

	Describe("the suggestion", func() {
		agent := func(resources ...string) string {
			a := agents.Agent{Name: "A" + time.Now().String(), Model: "m", Addons: []string{"notes"}}
			if len(resources) > 0 {
				set := []resourcesets.Entry{}
				for _, id := range resources {
					set = append(set, resourcesets.Entry{ID: id, Mode: resourcesets.ModeWrite})
				}
				a.Resources = resourcesets.Sets{"notes": set}
			}
			saved, err := r.svc.SaveAgent(ctx, alice, a)
			Expect(err).NotTo(HaveOccurred())
			return saved.ID
		}
		delegate := func(ids ...string) {
			list := []delegations.DelegatedAgent{}
			for _, id := range ids {
				list = append(list, delegations.DelegatedAgent{Agent: id})
			}
			_, err := grants.SetAgents(ctx, alice, "notes", list, now())
			Expect(err).NotTo(HaveOccurred())
		}
		suggested := func(resource string) []string {
			var out []string
			for _, p := range places(studio.PlaceQuery{AddonID: "notes", ResourceID: resource}) {
				if p.Suggested {
					out = append(out, p.Binding+" "+p.Chat)
				}
			}
			return out
		}

		It("is one place of a connection whose agent works for the add-on", func() {
			mine, other := agent(), agent()
			put(connectors.Binding{ID: "b0", AgentID: other, Channels: []connectors.Channel{{ID: "C0"}}})
			put(connectors.Binding{ID: "b1", AgentID: mine, NotifyChat: "N1", Channels: []connectors.Channel{{ID: "C1"}}})
			put(connectors.Binding{ID: "b2", AgentID: mine, Channels: []connectors.Channel{{ID: "C2"}}})
			Expect(suggested("")).To(BeEmpty(), "no agent is delegated")
			delegate(mine)
			Expect(suggested("")).To(Equal([]string{"b1 N1"}))
			Expect(places(studio.PlaceQuery{})).To(HaveEach(HaveField("Suggested", false)), "no add-on is asked about")
		})

		It("takes only an agent that may use the resource, one that lists it first", func() {
			open, lists, without := agent(), agent("r1"), agent("r2")
			put(connectors.Binding{ID: "b1", AgentID: without, Channels: []connectors.Channel{{ID: "C1"}}})
			put(connectors.Binding{ID: "b3", AgentID: lists, Channels: []connectors.Channel{{ID: "C3"}}})
			delegate(without, open, lists)
			Expect(suggested("r1")).To(Equal([]string{"b3 C3"}))
			Expect(suggested("r9")).To(BeEmpty())
			// An agent with no list may use it where the add-on says so.
			put(connectors.Binding{ID: "b2", AgentID: open, Channels: []connectors.Channel{{ID: "C2"}}})
			Expect(suggested("r1")).To(Equal([]string{"b3 C3"}))
			Expect(suggested("r9")).To(Equal([]string{"b2 C2"}))
		})

		It("is never an unavailable place or a chat only seen in the log", func() {
			mine := agent()
			delegate(mine)
			put(connectors.Binding{ID: "b1", AgentID: mine})
			wrote("b1", "u1", connectors.SenderNote{Chat: "G1", Reason: connectors.ReasonNotAddressed})
			off := put(connectors.Binding{ID: "b2", AgentID: mine, Channels: []connectors.Channel{{ID: "C2"}}})
			off.Enabled = false
			Expect(store.PutBinding(ctx, off)).To(Succeed())
			Expect(suggested("")).To(BeEmpty())
		})
	})
})
