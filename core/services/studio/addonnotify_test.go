package studio_test

import (
	"context"
	"net/http"
	"strings"
	"sync/atomic"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/mudler/LocalAI/addons/slack/slacktest"
	"github.com/mudler/LocalAI/addons/telegram/transport"
	"github.com/mudler/LocalAI/core/services/addons/delegations"
	"github.com/mudler/LocalAI/core/services/studio"
	"github.com/mudler/LocalAI/core/services/studio/connectors"
	"github.com/mudler/LocalAI/pkg/addons/contract"
	"github.com/mudler/LocalAI/tests/studiobot"
)

// An add-on sends a message through the binding the owner delegated to it
// (connector.notify); a tap or a reply word on one of its actions is kept for
// that add-on, once, and only from a sender the binding accepts.
var _ = Describe("add-on actions in a messaging app", func() {
	ctx := context.Background()

	type rig struct {
		r     *connRig
		bot   *scriptedBot
		store *delegations.FileStore
		b     connectors.Binding
		d     delegations.Delegation
	}
	const code = "K7Q2"
	setupKind := func(buttons bool) rig {
		sh, bot := newShared(), newScriptedBot()
		store, err := delegations.NewFileStore("")
		Expect(err).NotTo(HaveOccurred())
		addon := studiobot.Telegram(&transport.API{BaseURL: bot.srv.URL, Client: bot.srv.Client()})
		addon.Kind.Actions = buttons
		r := newConnRigOpts(sh, connStore(), studiobot.NewTransport(addon), connSay("Hello from the agent."), nil, func(o *studio.ConnectorOptions) { o.AddonActions = store })
		r.bot = bot
		b := r.bind(studio.ConnectorInput{Allow: []string{"11"}, NotifyChat: "11"})
		d, err := store.Put(ctx, alice, "notes", b.ID, "", sh.clock.Now())
		Expect(err).NotTo(HaveOccurred())
		return rig{r: r, bot: bot, store: store, b: b, d: d}
	}
	setup := func() rig { return setupKind(false) }
	// send stores the actions of one message as connector.notify does on a
	// kind without buttons (each word is the label and the code), then posts
	// it, and returns the tokens.
	send := func(x rig, labels ...string) []string {
		now := x.r.sh.clock.Now()
		n := delegations.NewToken()
		var rows []delegations.Action
		var acts []contract.MessageAction
		var toks []string
		for _, l := range labels {
			tok := delegations.NewToken()
			toks = append(toks, tok)
			rows = append(rows, delegations.Action{Token: tok, Notification: n, AddonID: "notes", Delegation: x.d.ID, UserID: alice, Binding: x.b.ID, Chat: "11",
				Action: "id-" + l, Label: l, Word: contract.ReplyWord(l + " " + code), CreatedAt: now, ExpiresAt: now.Add(time.Hour)})
			acts = append(acts, contract.MessageAction{ID: contract.DelegatedActionsPrefix + tok, Label: l})
		}
		Expect(x.store.AddActions(ctx, rows)).To(Succeed())
		_, _, err := x.r.conns.PostAddonMessage(ctx, x.b.ID, "Deploy the build?", acts, code, nil, nil)
		Expect(err).NotTo(HaveOccurred())
		return toks
	}
	tapIn := func(bot *scriptedBot, id int, from int, chat int, data string) {
		bot.mu.Lock()
		defer bot.mu.Unlock()
		bot.updates = append(bot.updates, map[string]any{"update_id": id, "callback_query": map[string]any{
			"id": "cb", "from": map[string]any{"id": from, "first_name": "Ada"}, "data": data,
			"message": map[string]any{"message_id": 5, "chat": map[string]any{"id": chat, "type": "group"}}}})
	}
	tap := func(bot *scriptedBot, id int, from int, data string) {
		bot.mu.Lock()
		defer bot.mu.Unlock()
		bot.updates = append(bot.updates, map[string]any{"update_id": id, "callback_query": map[string]any{
			"id": "cb", "from": map[string]any{"id": from, "first_name": "Ada"}, "data": data,
			"message": map[string]any{"message_id": 5, "chat": map[string]any{"id": from, "type": "private"}}}})
	}

	It("posts only to approved, explicitly checked destinations without a default chat", func() {
		fake := &placeAddon{}
		kind := contract.ConnectorKind{ID: "chatty", Title: "Chatty", Delivery: contract.DeliveryPull}
		tr := studiobot.NewTransport(studiobot.Addon{ID: "chat-addon", Kind: kind, Runtime: fake})
		r := newConnRigOpts(newShared(), connStore(), tr, connSay("Hi"), nil, nil)
		b := r.bind(studio.ConnectorInput{Kind: "chatty", Token: "tok", Allow: []string{"11", "12"}, Channels: []connectors.Channel{{ID: "C1", Label: "Stock", Approved: true}, {ID: "C2", Label: "Dispatch", Approved: true}, {ID: "C3", Label: "Returns"}}})
		list, err := r.conns.OwnerAddonBindings(ctx, alice)
		Expect(err).NotTo(HaveOccurred())
		Expect(list).To(HaveLen(1))
		Expect(list[0].Channels).To(HaveLen(2))
		Expect(list[0].Notify.Chat).To(BeEmpty())
		for _, chat := range []string{"C1", "C2", "C3", "Stock"} {
			_, _, err = r.conns.PostCheckedAddonMessage(ctx, b.ID, "Count", nil, "", nil, nil, chat, func(context.Context) bool { return true })
			if chat == "C1" || chat == "C2" {
				Expect(err).NotTo(HaveOccurred())
			} else {
				Expect(err).To(MatchError(studio.ErrBindingOff))
			}
		}
		_, _, err = r.conns.PostCheckedAddonMessage(ctx, b.ID, "Count", nil, "", nil, nil, "C1", func(context.Context) bool { return false })
		Expect(err).To(HaveOccurred())
		fake.mu.Lock()
		defer fake.mu.Unlock()
		var chats []string
		for _, req := range fake.ops {
			if req.Op == contract.ConnectorOpSend {
				chats = append(chats, req.Chat)
			}
		}
		Expect(chats).To(Equal([]string{"C1", "C2"}))
	})

	It("rejects a tap when the notification grant cannot be revalidated", func() {
		x := setupKind(true)
		now := x.r.sh.clock.Now()
		row := delegations.Action{Token: "revoked", Notification: "n", AddonID: "notes", Delegation: x.d.ID, UserID: alice, Binding: x.b.ID, Chat: "11", CreatedAt: now, ExpiresAt: now.Add(time.Hour), Action: "go", Label: "Go", Route: &delegations.NotificationRoute{DestinationID: "gone"}}
		Expect(x.store.AddActions(ctx, []delegations.Action{row})).To(Succeed())
		tap(x.bot, 1, 11, contract.DelegatedActionsPrefix+row.Token)
		waitFor("the refusal", func() bool { return len(x.bot.answers()) == 1 })
		Expect(x.bot.answers()[0]).To(Equal("This action is no longer available."))
		Expect(x.store.Pending(ctx, "notes", 10)).To(BeEmpty())
	})

	Describe("a question that carries a route", func() {
		var verdict atomic.Value // the reason and retry flag the grant check gives now
		type answer struct {
			reason string
			retry  bool
		}
		setupRouted := func() (rig, delegations.Action) {
			verdict.Store(answer{})
			sh, bot := newShared(), newScriptedBot()
			store, err := delegations.NewFileStore("")
			Expect(err).NotTo(HaveOccurred())
			addon := studiobot.Telegram(&transport.API{BaseURL: bot.srv.URL, Client: bot.srv.Client()})
			addon.Kind.Actions = true
			r := newConnRigOpts(sh, connStore(), studiobot.NewTransport(addon), connSay("Hello from the agent."), nil, func(o *studio.ConnectorOptions) {
				o.AddonActions = store
				o.NotificationRefusal = func(context.Context, delegations.Action) (string, bool) {
					v := verdict.Load().(answer)
					return v.reason, v.retry
				}
			})
			r.bot = bot
			b := r.bind(studio.ConnectorInput{Allow: []string{"11"}, NotifyChat: "11"})
			d, err := store.Put(ctx, alice, "notes", b.ID, "", sh.clock.Now())
			Expect(err).NotTo(HaveOccurred())
			now := sh.clock.Now()
			row := delegations.Action{Token: "fresh", Notification: "n", AddonID: "notes", Delegation: d.ID, UserID: alice, Binding: b.ID, Chat: "11", CreatedAt: now, ExpiresAt: now.Add(time.Hour),
				Action: "pause", Label: "Pause it", Route: &delegations.NotificationRoute{Purpose: "questions", ResourceID: "r1", AgentID: "ag", Kind: "telegram"}}
			Expect(store.AddActions(ctx, []delegations.Action{row})).To(Succeed())
			return rig{r: r, bot: bot, store: store, b: b, d: d}, row
		}

		It("answers a fresh tap when the grant check passes", func() {
			x, row := setupRouted()
			tap(x.bot, 1, 11, contract.DelegatedActionsPrefix+row.Token)
			waitFor("the answer", func() bool { return len(x.bot.answers()) == 1 })
			Expect(x.bot.answers()[0]).To(Equal("Got it: Pause it."))
		})

		It("keeps the action open and asks to try again when the grant could not be checked", func() {
			x, row := setupRouted()
			verdict.Store(answer{"grant_unverified", true})
			tap(x.bot, 1, 11, contract.DelegatedActionsPrefix+row.Token)
			waitFor("the refusal", func() bool { return len(x.bot.answers()) == 1 })
			Expect(x.bot.answers()[0]).To(Equal("This action could not be checked right now. Try again in a moment."))
			Expect(x.store.Pending(ctx, "notes", 10)).To(BeEmpty())
			verdict.Store(answer{})
			tap(x.bot, 2, 11, contract.DelegatedActionsPrefix+row.Token)
			waitFor("the answer", func() bool { return len(x.bot.answers()) == 2 })
			Expect(x.bot.answers()[1]).To(Equal("Got it: Pause it."))
		})

		It("says the action is gone when the check refuses for good", func() {
			x, row := setupRouted()
			verdict.Store(answer{"purpose_not_declared", false})
			tap(x.bot, 1, 11, contract.DelegatedActionsPrefix+row.Token)
			waitFor("the refusal", func() bool { return len(x.bot.answers()) == 1 })
			Expect(x.bot.answers()[0]).To(Equal("This action is no longer available."))
		})

		It("says an action was already answered", func() {
			x, row := setupRouted()
			tap(x.bot, 1, 11, contract.DelegatedActionsPrefix+row.Token)
			waitFor("the answer", func() bool { return len(x.bot.answers()) == 1 })
			tap(x.bot, 2, 11, contract.DelegatedActionsPrefix+row.Token)
			waitFor("the second answer", func() bool { return len(x.bot.answers()) == 2 })
			Expect(x.bot.answers()[1]).To(Equal("This action was already answered."))
		})
	})

	It("takes a Slack mention and a followed thread reply in the selected channel only", func() {
		store, err := delegations.NewFileStore("")
		Expect(err).NotTo(HaveOccurred())
		r, b := newSlackRigDeclaring(connSay("Ordinary message."), studio.ConnectorInput{Allow: []string{"U1"}, Channels: []connectors.Channel{{ID: "C1", Approved: true}}, Options: map[string]string{"followThreads": "any"}}, nil, func(o *studio.ConnectorOptions) {
			o.AddonActions = store
			o.NotificationAllowed = func(_ context.Context, a delegations.Action) bool { return a.Chat == "C1" }
		})
		now := r.sh.clock.Now()
		d, err := store.Put(ctx, alice, "notes", b.ID, "", now)
		Expect(err).NotTo(HaveOccurred())
		sendQuestion := func(token string) string {
			row := delegations.Action{Token: token, Notification: token, AddonID: "notes", Delegation: d.ID, UserID: alice, Binding: b.ID, Chat: "C1", Action: "ok", Label: "OK", Word: contract.ReplyWord("OK " + code), CreatedAt: now, ExpiresAt: now.Add(time.Hour), Route: &delegations.NotificationRoute{DestinationID: "chosen"}}
			Expect(store.AddActions(ctx, []delegations.Action{row})).To(Succeed())
			_, _, err := r.conns.PostCheckedAddonMessage(ctx, b.ID, "Ready?", []contract.MessageAction{{ID: contract.DelegatedActionsPrefix + token, Label: "OK"}}, code, nil, nil, "C1", func(context.Context) bool { return true })
			Expect(err).NotTo(HaveOccurred())
			posts := r.answers()
			Expect(posts[len(posts)-1].Channel).To(Equal("C1"))
			return posts[len(posts)-1].TS
		}
		thread := sendQuestion("first")
		r.slack.Push(slackApp, slacktest.Mention("C2", "U1", "UBOT", "OK "+code, ""))
		waitFor("ordinary message", func() bool { return len(r.answers()) == 2 })
		Expect(store.Pending(ctx, "notes", 10)).To(BeEmpty())
		r.slack.Push(slackApp, slacktest.Mention("C1", "U1", "UBOT", "OK "+code, thread))
		waitFor("first answer", func() bool { return len(r.answers()) == 3 })
		Expect(store.Pending(ctx, "notes", 10)).To(HaveLen(1))
		sendQuestion("next")
		r.slack.Push(slackApp, slacktest.Reply("C1", "U1", "OK "+code, thread))
		waitFor("second answer", func() bool { return len(r.answers()) == 5 })
		got, err := store.Pending(ctx, "notes", 10)
		Expect(err).NotTo(HaveOccurred())
		Expect(got).To(HaveLen(2))
		Expect(got[1].Via).To(Equal("reply"))
	})
	It("sends the words to reply with on a kind without buttons", func() {
		x := setup()
		send(x, "Deploy", "Wait")
		waitFor("the message", func() bool { return len(x.bot.answers()) == 1 })
		Expect(x.bot.answers()[0]).To(Equal("Deploy the build?\nReply with one of: Deploy K7Q2, Wait K7Q2."))
	})

	It("keeps one tap for the add-on, and answers a second one as gone", func() {
		x := setup()
		toks := send(x, "Deploy", "Wait")
		waitFor("the message", func() bool { return len(x.bot.answers()) == 1 })
		tap(x.bot, 1, 11, contract.DelegatedActionsPrefix+toks[1])
		waitFor("the answer", func() bool { return len(x.bot.answers()) == 2 })
		Expect(x.bot.answers()[1]).To(Equal("Got it: Wait."))
		tap(x.bot, 2, 11, contract.DelegatedActionsPrefix+toks[0])
		waitFor("the second answer", func() bool { return len(x.bot.answers()) == 3 })
		Expect(x.bot.answers()[2]).To(Equal("This action was already answered."))

		got, err := x.store.Pending(ctx, "notes", 10)
		Expect(err).NotTo(HaveOccurred())
		Expect(got).To(HaveLen(1))
		Expect(got[0].Action).To(Equal("id-Wait"))
		Expect(got[0].SenderID).To(Equal("11"))
		// No account is marked: the private chat of the notices is the owner's.
		Expect(got[0].SenderOwner).To(HaveValue(BeTrue()))
		Expect(got[0].Via).To(Equal("button"))
		chats, _ := x.r.svc.List(ctx, alice, 10)
		Expect(chats).To(BeEmpty(), "no model turn")
	})

	It("takes a label with the code of the message, and leaves other text to the agent", func() {
		x := setup()
		send(x, "Deploy", "Wait")
		waitFor("the message", func() bool { return len(x.bot.answers()) == 1 })
		// The label alone is ordinary chat: it goes to the agent.
		x.bot.say(1, 11, "Ada", "ada", "deploy!")
		waitFor("the agent's answer", func() bool { return len(x.bot.answers()) == 2 })
		Expect(x.bot.answers()[1]).To(Equal("Hello from the agent."))
		Expect(x.store.Pending(ctx, "notes", 10)).To(BeEmpty())

		x.bot.say(2, 11, "Ada", "ada", "Deploy k7q2!")
		waitFor("the answer", func() bool { return len(x.bot.answers()) == 3 })
		Expect(x.bot.answers()[2]).To(Equal("Got it: Deploy."))
		got, _ := x.store.Pending(ctx, "notes", 10)
		Expect(got).To(HaveLen(1))
		Expect(got[0].Via).To(Equal("reply"))

		x.bot.say(3, 11, "Ada", "ada", "deploy K7Q2")
		waitFor("the agent's answer", func() bool { return len(x.bot.answers()) == 4 })
		Expect(x.bot.answers()[3]).To(Equal("Hello from the agent."), "the message was answered already")
	})

	It("takes no reply word on a kind with buttons", func() {
		x := setupKind(true)
		now := x.r.sh.clock.Now()
		// Even a row that carries a word: a kind with buttons takes taps only.
		row := delegations.Action{Token: delegations.NewToken(), Notification: "n1", AddonID: "notes", Delegation: x.d.ID, UserID: alice, Binding: x.b.ID, Chat: "11",
			Action: "go", Label: "Deploy", Word: "deploy", CreatedAt: now, ExpiresAt: now.Add(time.Hour)}
		Expect(x.store.AddActions(ctx, []delegations.Action{row})).To(Succeed())
		x.bot.say(1, 11, "Ada", "ada", "deploy")
		waitFor("the agent's answer", func() bool { return len(x.bot.answers()) == 1 })
		Expect(x.bot.answers()[0]).To(Equal("Hello from the agent."))
		Expect(x.store.Pending(ctx, "notes", 10)).To(BeEmpty())
	})

	It("refuses a tap from a chat other than the one that got the message", func() {
		x := setup()
		toks := send(x, "Deploy")
		waitFor("the message", func() bool { return len(x.bot.answers()) == 1 })
		// Sender 11 is accepted, but the tap comes from another chat.
		tapIn(x.bot, 1, 11, 77, contract.DelegatedActionsPrefix+toks[0])
		waitFor("the answer", func() bool { return len(x.bot.answers()) == 2 })
		Expect(x.bot.answers()[1]).To(Equal("This action is no longer available."))
		Expect(x.store.Pending(ctx, "notes", 10)).To(BeEmpty())
	})

	It("tells the poster when a queued message could not be sent", func() {
		x := setup()
		for i := 0; i < 20; i++ {
			_, _, err := x.r.conns.PostAddonMessage(ctx, x.b.ID, "m", nil, "", nil, nil)
			Expect(err).NotTo(HaveOccurred())
		}
		var failed atomic.Int32
		queued, _, err := x.r.conns.PostAddonMessage(ctx, x.b.ID, "Deploy?", []contract.MessageAction{{ID: contract.DelegatedActionsPrefix + "t", Label: "Deploy"}}, code, nil, func() { failed.Add(1) })
		Expect(err).NotTo(HaveOccurred())
		Expect(queued).To(BeTrue())
		x.bot.setFail("sendMessage", func() (int, string) {
			return http.StatusBadRequest, `{"ok":false,"error_code":400,"description":"Bad Request: chat not found"}`
		})
		x.r.sh.clock.Advance(61 * time.Second)
		waitFor("the failure", func() bool { return failed.Load() == 1 })
	})

	It("logs no words of a reminder that waited and could not be sent", func() {
		x := setup()
		for i := 0; i < 20; i++ {
			_, _, err := x.r.conns.PostAddonMessage(ctx, x.b.ID, "m", nil, "", nil, nil)
			Expect(err).NotTo(HaveOccurred())
		}
		Expect(x.r.conns.PostReminder(ctx, x.b.ID, "Title SENTINEL-queued", nil, "")).To(Succeed())
		Expect(x.r.conns.Queued(x.b.ID)).To(Equal(1))
		x.bot.setFail("sendMessage", func() (int, string) {
			return http.StatusBadRequest, `{"ok":false,"error_code":400,"description":"Bad Request: cannot send Title SENTINEL-queued"}`
		})
		x.r.sh.clock.Advance(61 * time.Second)
		// The queue looks at its limit once a second, so wait with the bound of
		// this suite and not with the one second of Eventually.
		waitFor("the logged failure", func() bool {
			return strings.Contains(x.r.logs.String(), "could not send a queued connector message")
		})
		Consistently(x.r.logs.String, 200*time.Millisecond).ShouldNot(ContainSubstring("SENTINEL"))
	})

	It("ignores a sender the binding does not accept", func() {
		x := setup()
		toks := send(x, "Deploy")
		tap(x.bot, 1, 99, contract.DelegatedActionsPrefix+toks[0])
		x.bot.say(2, 99, "Eve", "eve", "deploy")
		Consistently(func() int { return len(x.bot.answers()) }, 300*time.Millisecond).Should(Equal(1))
		Expect(x.store.Pending(ctx, "notes", 10)).To(BeEmpty())
	})

	It("takes the answer on any connection of the delegation, and none once that connection is taken away", func() {
		x := setup()
		now := x.r.sh.clock.Now()
		// The binding of the rig is the second connection, for one purpose.
		_, err := x.store.Put(ctx, alice, "notes", "first-binding", "", now)
		Expect(err).NotTo(HaveOccurred())
		_, err = x.store.SetAgents(ctx, alice, "notes", nil, now, delegations.WithConnections([]delegations.Connection{
			{Binding: "first-binding", Purposes: []string{"results"}}, {Binding: x.b.ID, Purposes: []string{"questions"}}}))
		Expect(err).NotTo(HaveOccurred())
		toks := send(x, "Deploy", "Wait")
		waitFor("the message", func() bool { return len(x.bot.answers()) == 1 })
		tap(x.bot, 1, 11, contract.DelegatedActionsPrefix+toks[0])
		waitFor("the answer", func() bool { return len(x.bot.answers()) == 2 })
		Expect(x.bot.answers()[1]).To(Equal("Got it: Deploy."))

		// A save that keeps only the first connection.
		toks = send(x, "Again")
		waitFor("the second message", func() bool { return len(x.bot.answers()) == 3 })
		_, err = x.store.SetAgents(ctx, alice, "notes", nil, now, delegations.WithConnections([]delegations.Connection{{Binding: "first-binding", Purposes: []string{"results", "questions"}}}))
		Expect(err).NotTo(HaveOccurred())
		tap(x.bot, 2, 11, contract.DelegatedActionsPrefix+toks[0])
		waitFor("the second answer", func() bool { return len(x.bot.answers()) == 4 })
		Expect(x.bot.answers()[3]).To(Equal("This action is no longer available."))
	})

	It("refuses an action that was sent through another binding, that expired, or whose delegation was cleared", func() {
		x := setup()
		now := x.r.sh.clock.Now()
		foreign := delegations.Action{Token: "foreign", Notification: "nf", AddonID: "notes", Delegation: x.d.ID, UserID: alice, Binding: "another-binding", Chat: "11",
			Action: "a", Label: "Go", Word: "go", CreatedAt: now, ExpiresAt: now.Add(time.Hour)}
		old := foreign
		old.Token, old.Notification, old.Binding, old.ExpiresAt = "old", "no", x.b.ID, now.Add(-time.Minute)
		Expect(x.store.AddActions(ctx, []delegations.Action{foreign, old})).To(Succeed())
		tap(x.bot, 1, 11, contract.DelegatedActionsPrefix+"foreign")
		tap(x.bot, 2, 11, contract.DelegatedActionsPrefix+"old")
		tap(x.bot, 3, 11, contract.DelegatedActionsPrefix+"never-sent")
		waitFor("three answers", func() bool { return len(x.bot.answers()) == 3 })
		for _, a := range x.bot.answers() {
			Expect(a).To(Equal("This action is no longer available."))
		}

		toks := send(x, "Deploy")
		Expect(x.store.Delete(ctx, alice, "notes")).To(Succeed())
		tap(x.bot, 4, 11, contract.DelegatedActionsPrefix+toks[0])
		waitFor("the fourth answer", func() bool { return len(x.bot.answers()) == 5 })
		Expect(x.bot.answers()[4]).To(Equal("This action is no longer available."))
		Expect(x.store.Pending(ctx, "notes", 10)).To(BeEmpty())
	})

	It("still answers the buttons of a reminder and an unknown button as before", func() {
		x := setup()
		tap(x.bot, 1, 11, "reminder:nope:skip")
		waitFor("the answer", func() bool { return len(x.bot.answers()) == 1 })
		Expect(x.bot.answers()[0]).To(Equal("This reminder is no longer there."))
	})

	It("refuses to send to a binding that is off or has no notification chat", func() {
		x := setup()
		quiet := x.r.bind(studio.ConnectorInput{Allow: []string{"11"}})
		_, _, err := x.r.conns.PostAddonMessage(ctx, quiet.ID, "hi", nil, "", nil, nil)
		Expect(err).To(MatchError(studio.ErrBindingOff))
		_, _, err = x.r.conns.PostAddonMessage(ctx, "missing", "hi", nil, "", nil, nil)
		Expect(err).To(MatchError(studio.ErrBindingOff))
		ab, err := x.r.conns.AddonBindingOf(ctx, x.b.ID)
		Expect(err).NotTo(HaveOccurred())
		Expect(ab.Binding.Owner).To(Equal(alice))
	})
})
