// SPDX-License-Identifier: MIT
package studio_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/mudler/LocalAI/addons/slack/slacktest"
	slack "github.com/mudler/LocalAI/addons/slack/transport"
	"github.com/mudler/LocalAI/addons/telegram/transport"
	"github.com/mudler/LocalAI/core/services/addons/delegations"
	"github.com/mudler/LocalAI/core/services/addons/hostops"
	"github.com/mudler/LocalAI/core/services/studio"
	"github.com/mudler/LocalAI/core/services/studio/connectors"
	"github.com/mudler/LocalAI/pkg/addons/contract"
	"github.com/mudler/LocalAI/tests/studiobot"
)

// A place that the owner granted to an add-on: who may answer there, and that
// nothing else changes in a chat that the bot does not listen to.
var _ = Describe("places granted to add-ons", func() {
	ctx := context.Background()
	const bob = "bob"
	const code = "K7Q2"

	type rig struct {
		actions *racingPlaces
		conns   *failingSenders
		r       *connRig
		slack   *slacktest.Server
		store   *delegations.FileStore
		b       connectors.Binding
		host    *hostops.DelegatedHost
	}

	// hostFor rechecks grants as the application does.
	hostFor := func(conns func() *studio.Connectors, store delegations.Store) *hostops.DelegatedHost {
		return &hostops.DelegatedHost{Store: store, Binding: func(ctx context.Context, id string) (hostops.NotifyBinding, error) {
			ab, err := conns().AddonBindingOf(ctx, id)
			if err != nil {
				return hostops.NotifyBinding{}, hostops.ErrNotFound
			}
			b := ab.Binding
			return hostops.NotifyBinding{ID: b.ID, Owner: b.Owner, Kind: b.Kind, NotifyChat: ab.Notify.Chat, Enabled: b.Enabled && ab.Available, AgentID: b.AgentID}, nil
		}}
	}

	// setup is a Slack bot that listens to U1 alone, with C2 not listed. U1
	// is the owner, U2 a verified person, U3 nobody.
	setup := func() *rig {
		f := slacktest.New()
		DeferCleanup(f.Close)
		f.AddApp(slacktest.App{Bot: slackBot, AppToken: slackApp, UserID: "UBOT"})
		for _, u := range []string{"U1", "U2", "U3"} {
			f.AddUser(u, u, u)
		}
		rt := slack.New(&slack.API{BaseURL: f.URL, FilesHost: f.FilesHost})
		DeferCleanup(rt.Close)
		store, err := delegations.NewFileStore("")
		Expect(err).NotTo(HaveOccurred())
		x := &rig{slack: f, store: store, actions: &racingPlaces{Store: store}, conns: &failingSenders{Store: connStore()}}
		x.host = hostFor(func() *studio.Connectors { return x.r.conns }, store)
		x.r = newConnRigOpts(newShared(), x.conns, studiobot.NewTransport(studiobot.Slack(rt)), connSay("Ordinary."), nil, func(o *studio.ConnectorOptions) {
			o.AddonActions = x.actions
			o.NotificationAllowed = x.host.NotificationAllowed
		})
		x.r.untrusted = true
		x.b = x.r.bind(studio.ConnectorInput{Kind: "slack", Token: slackBot + " " + slackApp, Allow: []string{"U1"}, NotifyChat: "D1"})
		cur, err := x.r.store.GetBinding(ctx, x.b.ID)
		Expect(err).NotTo(HaveOccurred())
		now := x.r.sh.clock.Now()
		cur.Channels = []connectors.Channel{{ID: "C2", Label: "ops"}}
		cur.Paired = []connectors.PairedSender{{SenderID: "U1", At: now, Chat: "D1", Me: true}, {SenderID: "U2", At: now, Chat: "D2"}}
		Expect(x.r.store.PutBinding(ctx, cur)).To(Succeed())
		waitFor("the Socket Mode link", func() bool { return f.Connected(slackApp) })
		return x
	}
	posts := func(x *rig) []slacktest.Post { return (&slackRig{connRig: x.r, slack: x.slack}).answers() }
	texts := func(x *rig) []string {
		var out []string
		for _, p := range posts(x) {
			out = append(out, p.Text)
		}
		return out
	}
	grant := func(x *rig, answer string) delegations.Delegation {
		d, _, err := x.r.conns.GrantPlace(ctx, alice, "notes", studio.PlaceChoice{PlaceID: studio.PlaceIDOf(x.b.ID, "C2"), Answer: answer})
		Expect(err).NotTo(HaveOccurred())
		return d
	}
	It("sends an unnamed message to a place added on the page, not to one the add-on asked for", func() {
		x := setup()
		_, _, err := x.r.conns.GrantPlace(ctx, alice, "notes", studio.PlaceChoice{PlaceID: studio.PlaceIDOf(x.b.ID, "C2"), Receives: true})
		Expect(err).NotTo(HaveOccurred())
		// Granted again by the add-on's picker: it goes on receiving.
		grant(x, delegations.AnswerEveryone)
		unnamedSend(x.r, x.store, "the weekly report")
		waitFor("the report", func() bool { return slices.Contains(texts(x), "the weekly report") })
		Expect(posts(x)).To(HaveLen(1))
		Expect(posts(x)[0].Channel).To(Equal("C2"))

		Expect(x.r.conns.RemovePlace(ctx, alice, "notes", studio.PlaceIDOf(x.b.ID, "C2"))).To(Succeed())
		d := grant(x, delegations.AnswerMe)
		Expect(d.Places()[0].Places[0].Receives).To(BeFalse())
	})

	It("does not grant or test the direct chat of another person, or an unlisted chat", func() {
		x := setup()
		for _, chat := range []string{"D2", "C9"} {
			_, _, err := x.r.conns.GrantPlace(ctx, alice, "notes", studio.PlaceChoice{PlaceID: studio.PlaceIDOf(x.b.ID, chat)})
			Expect(err).To(MatchError(connectors.ErrNotFound), chat)
			_, err = x.r.conns.TestPlace(ctx, alice, "notes", studio.PlaceChoice{PlaceID: studio.PlaceIDOf(x.b.ID, chat)})
			Expect(err).To(MatchError(connectors.ErrNotFound), chat)
		}
		Expect(posts(x)).To(BeEmpty())
		d, _, err := x.store.Get(ctx, alice, "notes")
		Expect(err).NotTo(HaveOccurred())
		Expect(d.Places()).To(BeEmpty())
	})

	It("grants and tests nothing when the senders cannot be read", func() {
		x := setup()
		x.conns.fail.Store(true)
		choice := studio.PlaceChoice{PlaceID: studio.PlaceIDOf(x.b.ID, "C2")}
		_, _, err := x.r.conns.GrantPlace(ctx, alice, "notes", choice)
		Expect(err).To(HaveOccurred())
		_, err = x.r.conns.TestPlace(ctx, alice, "notes", choice)
		Expect(err).To(HaveOccurred())
		Expect(posts(x)).To(BeEmpty())
	})

	It("does not bring back a place that is removed while its answer changes", func() {
		x := setup()
		grant(x, delegations.AnswerMe)
		id := studio.PlaceIDOf(x.b.ID, "C2")
		x.actions.before = func() {
			Expect(x.r.conns.RemovePlace(ctx, alice, "notes", id)).To(Succeed())
		}
		_, _, err := x.r.conns.GrantPlace(ctx, alice, "notes", studio.PlaceChoice{PlaceID: id, Answer: delegations.AnswerEveryone})
		Expect(err).To(MatchError(connectors.ErrNotFound))
		d, _, err := x.store.Get(ctx, alice, "notes")
		Expect(err).NotTo(HaveOccurred())
		Expect(d.Places()).To(BeEmpty())
	})

	// ask posts a question to the place, as connector.notify does.
	ask := func(x *rig, d delegations.Delegation, token string) (bool, error) {
		now := x.r.sh.clock.Now()
		connection, destination := d.PlaceSelectors(x.b.ID, d.Places()[0].Places[0])
		route := &delegations.NotificationRoute{ConnectionID: connection, DestinationID: destination, Kind: "slack", AgentID: x.b.AgentID, Place: true}
		row := delegations.Action{Token: token, Notification: token, AddonID: "notes", Delegation: d.ID, UserID: alice, Binding: x.b.ID, Chat: "C2",
			Action: "ok", Label: "OK", Word: contract.ReplyWord("OK " + code), CreatedAt: now, ExpiresAt: now.Add(time.Hour), Route: route}
		Expect(x.store.AddActions(ctx, []delegations.Action{row})).To(Succeed())
		place := delegations.Action{Delegation: d.ID, AddonID: "notes", UserID: alice, Binding: x.b.ID, Chat: "C2", Route: route}
		queued, _, err := x.r.conns.PostPlaceAddonMessage(ctx, x.b.ID, "Ready?", []contract.MessageAction{{ID: contract.DelegatedActionsPrefix + token, Label: "OK"}}, code, nil, nil, "C2",
			func(ctx context.Context) bool { return x.host.NotificationAllowed(ctx, place) }, nil)
		return queued, err
	}
	reply := func(x *rig, user, text string) {
		x.slack.Push(slackApp, slacktest.Mention("C2", user, "UBOT", text, ""))
	}

	DescribeTable("takes an answer from whom the owner chose, in a channel the bot does not listen to",
		func(answer, user, refusal string) {
			x := setup()
			_, err := ask(x, grant(x, answer), "q1")
			Expect(err).NotTo(HaveOccurred())
			waitFor("the question", func() bool { return len(posts(x)) == 1 })
			reply(x, user, "OK "+code)
			waitFor("the reply", func() bool { return len(posts(x)) == 2 })
			got, err := x.store.Pending(ctx, "notes", 10)
			Expect(err).NotTo(HaveOccurred())
			if refusal == "" {
				Expect(texts(x)[1]).To(Equal("Got it: OK."))
				Expect(got).To(HaveLen(1))
				Expect(got[0].SenderID).To(Equal(user))
				// The add-on is told whether the person themselves answered.
				Expect(got[0].SenderOwner).To(HaveValue(Equal(user == "U1")))
				return
			}
			Expect(texts(x)[1]).To(Equal(refusal))
			Expect(got).To(BeEmpty())
		},
		Entry("only me: me", "", "U1", ""),
		Entry("only me: verified", delegations.AnswerMe, "U2", "Only the person who set this up can answer it."),
		Entry("only me: anyone else", delegations.AnswerMe, "U3", "Only the person who set this up can answer it."),
		Entry("verified: me", delegations.AnswerVerified, "U1", ""),
		Entry("verified: verified", delegations.AnswerVerified, "U2", ""),
		Entry("verified: anyone else", delegations.AnswerVerified, "U3", "Only verified people can answer this."),
		Entry("everyone: me", delegations.AnswerEveryone, "U1", ""),
		Entry("everyone: verified", delegations.AnswerEveryone, "U2", ""),
		Entry("everyone: anyone else", delegations.AnswerEveryone, "U3", ""),
	)

	It("tells to mention the bot in a channel, and not in a direct chat", func() {
		x := setup()
		_, err := ask(x, grant(x, delegations.AnswerMe), "q1")
		Expect(err).NotTo(HaveOccurred())
		waitFor("the question", func() bool { return len(posts(x)) == 1 })
		Expect(texts(x)[0]).To(Equal("Ready?\nMention the bot and reply with one of: OK K7Q2."))
		_, _, err = x.r.conns.PostPlaceAddonMessage(ctx, x.b.ID, "Ready?", []contract.MessageAction{{ID: contract.DelegatedActionsPrefix + "q2", Label: "OK"}}, code, nil, nil, "D1",
			func(context.Context) bool { return true }, nil)
		Expect(err).NotTo(HaveOccurred())
		waitFor("the direct question", func() bool { return len(posts(x)) == 2 })
		Expect(texts(x)[1]).To(Equal("Ready?\nReply with one of: OK K7Q2."))
	})

	It("tests a place that is not granted: sends the line of the host and grants nothing", func() {
		x := setup()
		got, err := x.r.conns.TestPlace(ctx, alice, "notes", studio.PlaceChoice{PlaceID: studio.PlaceIDOf(x.b.ID, "C2")})
		Expect(err).NotTo(HaveOccurred())
		Expect(got.OK).To(BeTrue(), "%+v", got)
		Expect(got.Queued).To(BeFalse())
		waitFor("the test", func() bool { return len(posts(x)) == 1 })
		Expect(texts(x)[0]).To(Equal("Test message from LocalAI. Messages can reach you here."))
		_, found, err := x.store.Get(ctx, alice, "notes")
		Expect(err).NotTo(HaveOccurred())
		Expect(found).To(BeFalse())
	})

	It("says why a test failed, and keeps it for a granted place", func() {
		x := setup()
		d := grant(x, delegations.AnswerMe)
		_, destination := d.PlaceSelectors(x.b.ID, d.Places()[0].Places[0])
		x.slack.FailOnce("chat.postMessage", "channel_not_found")
		got, err := x.r.conns.TestPlace(ctx, alice, "notes", studio.PlaceChoice{PlaceID: studio.PlaceIDOf(x.b.ID, "C2")})
		Expect(err).NotTo(HaveOccurred())
		Expect(got.OK).To(BeFalse())
		Expect(got.Error).To(ContainSubstring("channel_not_found"))
		Expect(got.Reason).NotTo(BeEmpty())
		kept, err := x.store.Deliveries(ctx, alice, "notes")
		Expect(err).NotTo(HaveOccurred())
		Expect(kept[destination].Error).To(Equal(got.Error))

		_, err = ask(x, d, "q1")
		Expect(err).NotTo(HaveOccurred())
	})

	It("reports every send to a place, at once and after a wait", func() {
		x := setup()
		var mu sync.Mutex
		var got []delegations.Delivery
		reports := func() []delegations.Delivery {
			mu.Lock()
			defer mu.Unlock()
			return slices.Clone(got)
		}
		send := func() (bool, error) {
			q, _, err := x.r.conns.PostPlaceAddonMessage(ctx, x.b.ID, "hi", nil, "", nil, nil, "C2",
				func(context.Context) bool { return true }, func(v delegations.Delivery) {
					mu.Lock()
					defer mu.Unlock()
					got = append(got, v)
				})
			return q, err
		}
		x.slack.FailOnce("chat.postMessage", "is_archived")
		_, err := send()
		Expect(err).To(HaveOccurred())
		Expect(reports()).To(HaveLen(1))
		Expect(reports()[0].OK).To(BeFalse())
		for range 19 {
			_, err = send()
			Expect(err).NotTo(HaveOccurred())
		}
		queued, err := send()
		Expect(err).NotTo(HaveOccurred())
		Expect(queued).To(BeTrue())
		Expect(reports()).To(HaveLen(20))
		x.r.sh.clock.Advance(2 * time.Minute)
		waitFor("the queued report", func() bool { return len(reports()) == 21 })
		Expect(reports()[20].OK).To(BeTrue())
	})

	It("shows a test sent before the place was added as its last delivery", func() {
		x := setup()
		x.slack.FailOnce("chat.postMessage", "channel_not_found")
		got, err := x.r.conns.TestPlace(ctx, alice, "notes", studio.PlaceChoice{PlaceID: studio.PlaceIDOf(x.b.ID, "C2")})
		Expect(err).NotTo(HaveOccurred())
		d := grant(x, delegations.AnswerMe)
		_, destination := d.PlaceSelectors(x.b.ID, d.Places()[0].Places[0])
		kept, err := x.store.Deliveries(ctx, alice, "notes")
		Expect(err).NotTo(HaveOccurred())
		Expect(kept).To(HaveKey(destination))
		Expect(kept[destination].Error).To(Equal(got.Error))
	})

	DescribeTable("refuses a test of what is not the caller's",
		func(choice func(*rig) studio.PlaceChoice, owner string) {
			x := setup()
			grant(x, delegations.AnswerMe)
			_, err := x.r.conns.TestPlace(ctx, owner, "notes", choice(x))
			Expect(err).To(MatchError(connectors.ErrNotFound))
			Expect(posts(x)).To(BeEmpty())
		},
		Entry("another person's place", func(x *rig) studio.PlaceChoice {
			return studio.PlaceChoice{PlaceID: studio.PlaceIDOf(x.b.ID, "C2")}
		}, bob),
		Entry("an unknown place", func(*rig) studio.PlaceChoice { return studio.PlaceChoice{PlaceID: "nope"} }, alice),
	)

	It("says that a test cannot go on a connection that is off", func() {
		x := setup()
		grant(x, delegations.AnswerMe)
		cur, err := x.r.store.GetBinding(ctx, x.b.ID)
		Expect(err).NotTo(HaveOccurred())
		cur.Enabled = false
		Expect(x.r.store.PutBinding(ctx, cur)).To(Succeed())
		got, err := x.r.conns.TestPlace(ctx, alice, "notes", studio.PlaceChoice{PlaceID: studio.PlaceIDOf(x.b.ID, "C2")})
		Expect(err).NotTo(HaveOccurred())
		Expect(got.OK).To(BeFalse())
		Expect(got.Reason).To(Equal("off"))
	})

	It("asks the platform again when a refresh is asked for", func() {
		x := setup()
		named := func(refresh bool) []string {
			places, _, err := x.r.conns.Places(ctx, alice, studio.PlaceQuery{Refresh: refresh})
			Expect(err).NotTo(HaveOccurred())
			var out []string
			for _, p := range places {
				out = append(out, p.Name)
			}
			return out
		}
		x.slack.AddChannel(slackBot, slacktest.Channel{ID: "C5", Name: "early"})
		Expect(named(false)).To(ContainElement("#early"))
		x.slack.AddChannel(slackBot, slacktest.Channel{ID: "C6", Name: "late"})
		x.r.sh.clock.Advance(10 * time.Second)
		Expect(named(false)).NotTo(ContainElement("#late"))
		Expect(named(true)).To(ContainElement("#late"))
	})

	It("still ignores every other message of the people who may answer", func() {
		x := setup()
		_, err := ask(x, grant(x, delegations.AnswerEveryone), "q1")
		Expect(err).NotTo(HaveOccurred())
		waitFor("the question", func() bool { return len(posts(x)) == 1 })
		reply(x, "U3", "hello there")
		reply(x, "U3", "OK ZZZZ")
		reply(x, "U3", "OK "+code)
		waitFor("the answer", func() bool { return len(posts(x)) == 2 })
		Consistently(func() []string { return texts(x) }, "300ms").Should(HaveLen(2))
		Expect(texts(x)[1]).To(Equal("Got it: OK."))
		chats, err := x.r.svc.List(ctx, alice, 10)
		Expect(err).NotTo(HaveOccurred())
		Expect(chats).To(BeEmpty())
	})

	It("gives a second add-on neither the place nor its answers", func() {
		x := setup()
		d := grant(x, delegations.AnswerEveryone)
		other, err := x.store.Put(ctx, alice, "other", x.b.ID, "", x.r.sh.clock.Now())
		Expect(err).NotTo(HaveOccurred())
		now := x.r.sh.clock.Now()
		connection, destination := d.PlaceSelectors(x.b.ID, d.Places()[0].Places[0])
		route := &delegations.NotificationRoute{ConnectionID: connection, DestinationID: destination, Kind: "slack", AgentID: x.b.AgentID, Place: true}
		row := delegations.Action{Token: "o1", Notification: "o1", AddonID: "other", Delegation: other.ID, UserID: alice, Binding: x.b.ID, Chat: "C2",
			Action: "ok", Label: "OK", Word: contract.ReplyWord("OK " + code), CreatedAt: now, ExpiresAt: now.Add(time.Hour), Route: route}
		Expect(x.store.AddActions(ctx, []delegations.Action{row})).To(Succeed())
		Expect(x.host.NotificationAllowed(ctx, row)).To(BeFalse())
		reply(x, "U3", "OK "+code)
		waitFor("the refusal", func() bool { return len(posts(x)) == 1 })
		Expect(texts(x)[0]).To(Equal("This action is no longer available."))
		Expect(x.store.Pending(ctx, "other", 10)).To(BeEmpty())
	})

	It("drops the messages still queued for a removed place, and their answers", func() {
		x := setup()
		d := grant(x, delegations.AnswerEveryone)
		var queued bool
		for i := range 21 {
			var err error
			queued, err = ask(x, d, delegations.NewToken())
			Expect(err).NotTo(HaveOccurred(), "%d", i)
		}
		Expect(queued).To(BeTrue())
		Expect(x.r.conns.RemovePlace(ctx, alice, "notes", studio.PlaceIDOf(x.b.ID, "C2"))).To(Succeed())
		x.r.sh.clock.Advance(2 * time.Minute)
		Consistently(func() int { return len(posts(x)) }, "1500ms").Should(Equal(20))
		reply(x, "U3", "OK "+code)
		waitFor("the refusal", func() bool { return len(posts(x)) == 21 })
		Expect(texts(x)[20]).To(Equal("This action is no longer available."))
		_, err := ask(x, d, "after")
		Expect(err).To(MatchError(studio.ErrBindingOff))
	})

	It("takes a tap in a group that the bot does not listen to", func() {
		bot := newScriptedBot()
		store, err := delegations.NewFileStore("")
		Expect(err).NotTo(HaveOccurred())
		addon := studiobot.Telegram(&transport.API{BaseURL: bot.srv.URL, Client: bot.srv.Client()})
		addon.Kind.Actions = true
		var r *connRig
		host := hostFor(func() *studio.Connectors { return r.conns }, store)
		r = newConnRigOpts(newShared(), connStore(), studiobot.NewTransport(addon), connSay("Ordinary."), nil, func(o *studio.ConnectorOptions) {
			o.AddonActions = store
			o.NotificationAllowed = host.NotificationAllowed
		})
		r.bot, r.untrusted = bot, true
		b := r.bind(studio.ConnectorInput{Allow: []string{"11"}})
		cur, err := r.store.GetBinding(ctx, b.ID)
		Expect(err).NotTo(HaveOccurred())
		cur.Channels = []connectors.Channel{{ID: "-5", Label: "crew"}}
		Expect(r.store.PutBinding(ctx, cur)).To(Succeed())
		d, _, err := r.conns.GrantPlace(ctx, alice, "notes", studio.PlaceChoice{PlaceID: studio.PlaceIDOf(b.ID, "-5")})
		Expect(err).NotTo(HaveOccurred())
		now := r.sh.clock.Now()
		connection, destination := d.PlaceSelectors(b.ID, d.Places()[0].Places[0])
		row := delegations.Action{Token: "t1", Notification: "t1", AddonID: "notes", Delegation: d.ID, UserID: alice, Binding: b.ID, Chat: "-5", Action: "ok", Label: "OK",
			CreatedAt: now, ExpiresAt: now.Add(time.Hour), Route: &delegations.NotificationRoute{ConnectionID: connection, DestinationID: destination, Kind: "telegram", AgentID: b.AgentID, Place: true}}
		Expect(store.AddActions(ctx, []delegations.Action{row})).To(Succeed())
		bot.mu.Lock()
		bot.updates = append(bot.updates, map[string]any{"update_id": 1, "callback_query": map[string]any{
			"id": "cb", "from": map[string]any{"id": 33, "first_name": "Eve"}, "data": contract.DelegatedActionsPrefix + "t1",
			"message": map[string]any{"message_id": 5, "chat": map[string]any{"id": -5, "type": "group"}}}})
		bot.mu.Unlock()
		waitFor("the refusal", func() bool { return len(bot.answers()) == 1 })
		Expect(bot.answers()[0]).To(Equal("Only the person who set this up can answer it."))
		Expect(store.Pending(ctx, "notes", 10)).To(BeEmpty())
	})

	It("grants, changes and removes only places of the person", func() {
		x := setup()
		listed, _, err := x.r.conns.Places(ctx, alice, studio.PlaceQuery{})
		Expect(err).NotTo(HaveOccurred())
		var own studio.Place
		for _, p := range listed {
			if p.Chat == "D1" {
				own = p
			}
		}
		Expect(own.ID).NotTo(BeEmpty())
		d, id, err := x.r.conns.GrantPlace(ctx, alice, "notes", studio.PlaceChoice{PlaceID: own.ID})
		Expect(err).NotTo(HaveOccurred())
		Expect(id).To(Equal(own.ID))
		Expect(d.Places()[0].Places[0]).To(Equal(delegations.GrantedPlace{Chat: "D1", Answer: delegations.AnswerMe, Nonce: d.Places()[0].Places[0].Nonce}))
		nonce := d.Places()[0].Places[0].Nonce
		d, _, err = x.r.conns.GrantPlace(ctx, alice, "notes", studio.PlaceChoice{PlaceID: own.ID, Answer: delegations.AnswerVerified})
		Expect(err).NotTo(HaveOccurred())
		Expect(d.Places()[0].Places).To(HaveLen(1))
		Expect(d.Places()[0].Places[0].Nonce).To(Equal(nonce))
		Expect(d.Places()[0].Places[0].Answer).To(Equal(delegations.AnswerVerified))
		d, _, err = x.r.conns.GrantPlace(ctx, alice, "notes", studio.PlaceChoice{PlaceID: studio.PlaceInboxID})
		Expect(err).NotTo(HaveOccurred())
		Expect(d.Places()).To(HaveLen(2))
		Expect(d.InboxAllowed()).To(BeFalse())

		for _, bad := range []studio.PlaceChoice{
			{},
			{PlaceID: "nothing"},
			{PlaceID: studio.PlaceIDOf(x.b.ID, "C2\n")},
			{PlaceID: id, Answer: "anybody"},
		} {
			_, _, err = x.r.conns.GrantPlace(ctx, alice, "notes", bad)
			Expect(err).To(HaveOccurred(), "%+v", bad)
		}
		_, _, err = x.r.conns.GrantPlace(ctx, bob, "notes", studio.PlaceChoice{PlaceID: studio.PlaceIDOf(x.b.ID, "C2")})
		Expect(err).To(MatchError(connectors.ErrNotFound))
		_, _, err = x.r.conns.GrantPlace(ctx, bob, "notes", studio.PlaceChoice{PlaceID: own.ID})
		Expect(err).To(MatchError(connectors.ErrNotFound))
		Expect(x.r.conns.RemovePlace(ctx, bob, "notes", id)).To(Succeed())

		Expect(x.r.conns.RemovePlace(ctx, alice, "notes", id)).To(Succeed())
		Expect(x.r.conns.RemovePlace(ctx, alice, "notes", studio.PlaceInboxID)).To(Succeed())
		got, _, err := x.store.Get(ctx, alice, "notes")
		Expect(err).NotTo(HaveOccurred())
		Expect(got.Places()).To(BeEmpty())
	})
})

// racingPlaces runs before ahead of the next write of the places, as a request
// that overtakes it would.
type racingPlaces struct {
	delegations.Store
	before func()
}

func (r *racingPlaces) ChangePlaces(ctx context.Context, userID, addonID string, now time.Time, change func([]delegations.Connection) ([]delegations.Connection, error)) (delegations.Delegation, error) {
	if f := r.before; f != nil {
		r.before = nil
		f()
	}
	return r.Store.ChangePlaces(ctx, userID, addonID, now, change)
}

// failingSenders is a connector store whose sender log cannot be read.
type failingSenders struct {
	connectors.Store
	fail atomic.Bool
}

func (f *failingSenders) Senders(ctx context.Context, binding string, limit int) ([]connectors.Sender, error) {
	if f.fail.Load() {
		return nil, errors.New("the sender log cannot be read")
	}
	return f.Store.Senders(ctx, binding, limit)
}

// unnamedSend is connector.notify of the add-on notes without a destination,
// through the host operation and the sender of the connections.
func unnamedSend(r *connRig, store delegations.Store, text string) {
	GinkgoHelper()
	ctx := context.Background()
	host := &hostops.DelegatedHost{Store: store,
		Binding: func(ctx context.Context, id string) (hostops.NotifyBinding, error) {
			ab, err := r.conns.AddonBindingOf(ctx, id)
			if err != nil {
				return hostops.NotifyBinding{}, hostops.ErrNotFound
			}
			b := ab.Binding
			return hostops.NotifyBinding{ID: b.ID, Owner: b.Owner, Kind: b.Kind, Name: b.Name, NotifyChat: ab.Notify.Chat,
				Enabled: b.Enabled && ab.Available, AgentID: b.AgentID}, nil
		},
		Post: func(ctx context.Context, p hostops.NotifyPost) (bool, []contract.MessageFileResult, error) {
			if p.Binding.Place {
				return r.conns.PostPlaceAddonMessage(ctx, p.Binding.ID, p.Text, p.Actions, p.Code, p.Files, nil, p.Binding.NotifyChat, p.Check, p.Report)
			}
			return r.conns.PostCheckedAddonMessage(ctx, p.Binding.ID, p.Text, p.Actions, p.Code, p.Files, nil, p.Binding.NotifyChat, p.Check)
		},
	}
	broker := hostops.New(hostops.NewInFlight(), func(string, string) bool { return true }, contract.DefaultLimits())
	Expect(hostops.RegisterDelegated(broker, host)).To(Succeed())
	d, _, err := store.Get(ctx, alice, "notes")
	Expect(err).NotTo(HaveOccurred())
	args, err := json.Marshal(map[string]any{"delegation": d.ID, "text": text})
	Expect(err).NotTo(HaveOccurred())
	body, err := json.Marshal(contract.HostRequest{OperationID: "bg-" + delegations.NewToken(), Op: contract.ConnectorNotifyOp, Arguments: args})
	Expect(err).NotTo(HaveOccurred())
	req := httptest.NewRequest(http.MethodPost, "/host", bytes.NewReader(body))
	req.Header.Set(contract.HostCredentialHeader, "secret")
	rec := httptest.NewRecorder()
	broker.HandlerForRuntime("notes", "secret", hostops.NewStaticAuthority(map[string][]string{"notes": {"connector."}}), 0, "").ServeHTTP(rec, req)
	Expect(rec.Code).To(Equal(http.StatusOK), rec.Body.String())
}

// threadOfCode is the thread of the confirmation that names the code.
func threadOfCode(r *connRig, f *slacktest.Server, channel, code string) string {
	for _, p := range (&slackRig{connRig: r, slack: f}).answers() {
		if p.Channel == channel && strings.Contains(p.Text, "confirm "+code) {
			return p.Thread
		}
	}
	return ""
}
