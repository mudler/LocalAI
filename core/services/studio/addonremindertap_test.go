package studio_test

import (
	"context"
	"sync/atomic"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/mudler/LocalAI/addons/telegram/transport"
	"github.com/mudler/LocalAI/core/services/addons/delegations"
	"github.com/mudler/LocalAI/core/services/addons/reminders"
	"github.com/mudler/LocalAI/core/services/studio"
	"github.com/mudler/LocalAI/core/services/studio/connectors"
	"github.com/mudler/LocalAI/core/services/studio/hostmsg"
	"github.com/mudler/LocalAI/tests/studiobot"
)

// The buttons of the reminder of a thing that an add-on reported, and the
// word that stands for one where the app shows no buttons.
var _ = Describe("add-on reminder buttons in a messaging app", func() {
	ctx := context.Background()
	const token = "AAAAAAAAAAAAAAAAAAAA"
	thing := reminders.ThingID{Addon: "notes", Resource: "r1", Key: "n1"}

	type rig struct {
		r       *connRig
		bot     *scriptedBot
		things  *reminders.FileStore
		deleg   *delegations.FileStore
		b       connectors.Binding
		refused *atomic.Bool
	}
	setupKind := func(buttons bool) rig {
		sh, bot := newShared(), newScriptedBot()
		deleg, err := delegations.NewFileStore("")
		Expect(err).NotTo(HaveOccurred())
		things, err := reminders.NewFileStore("")
		Expect(err).NotTo(HaveOccurred())
		refused := &atomic.Bool{}
		addon := studiobot.Telegram(&transport.API{BaseURL: bot.srv.URL, Client: bot.srv.Client()})
		addon.Kind.Actions = buttons
		r := newConnRigOpts(sh, connStore(), studiobot.NewTransport(addon), connSay("Hello from the agent."), nil, func(o *studio.ConnectorOptions) {
			o.AddonActions, o.Reminders = deleg, things
			o.Access = func(_ context.Context, _, addonID string) error {
				if addonID == "notes" && refused.Load() {
					return connectors.ErrForbidden
				}
				return nil
			}
		})
		r.bot = bot
		b := r.bind(studio.ConnectorInput{Allow: []string{"11"}, NotifyChat: "11"})
		now := sh.clock.Now()
		_, err = deleg.Put(ctx, alice, "notes", b.ID, "", now)
		Expect(err).NotTo(HaveOccurred())
		Expect(things.PutSetting(ctx, reminders.Setting{User: alice, Addon: "notes", Resource: "r1", Saved: true, AtTime: true, Language: "it", SavedAt: now})).To(Succeed())
		_, err = things.PutThing(ctx, reminders.Thing{ThingID: thing, At: now, Zone: "Asia/Tokyo", Title: "SENTINEL title", Recipients: []string{alice}}, now)
		Expect(err).NotTo(HaveOccurred())
		Expect(things.Claim(ctx, reminders.Mark{Token: token, ThingID: thing, User: alice, Kind: reminders.MarkAt, Due: now})).To(BeTrue())
		return rig{r: r, bot: bot, things: things, deleg: deleg, b: b, refused: refused}
	}
	setup := func() rig { return setupKind(true) }
	tap := func(x rig, id int, data string) string {
		before := len(x.bot.answers())
		x.bot.mu.Lock()
		x.bot.updates = append(x.bot.updates, map[string]any{"update_id": id, "callback_query": map[string]any{
			"id": "cb", "from": map[string]any{"id": 11, "first_name": "Ada"}, "data": data,
			"message": map[string]any{"message_id": 5, "chat": map[string]any{"id": 11, "type": "private"}}}})
		x.bot.mu.Unlock()
		waitFor("the answer", func() bool { return len(x.bot.answers()) == before+1 })
		return x.bot.answers()[before]
	}
	say := func(x rig, id int, text string) string {
		before := len(x.bot.answers())
		x.bot.say(id, 11, "Ada", "ada", text)
		waitFor("the answer", func() bool { return len(x.bot.answers()) == before+1 })
		return x.bot.answers()[before]
	}
	again := func(x rig) time.Time {
		m, ok, err := x.things.MarkByToken(ctx, token)
		Expect(err).NotTo(HaveOccurred())
		Expect(ok).To(BeTrue())
		return m.Again
	}
	it := hostmsg.In("it")
	snoozed := func(x rig) string {
		tokyo, err := time.LoadLocation("Asia/Tokyo")
		Expect(err).NotTo(HaveOccurred())
		return it.T("reminder.snoozed", "when", x.r.sh.clock.Now().Add(time.Hour).In(tokyo).Format("15:04"))
	}

	It("In 1 hour sets Again to now plus one hour and says when, in the saved language", func() {
		x := setup()
		Expect(tap(x, 1, reminders.ActionID(token, "1h"))).To(Equal(snoozed(x)))
		Expect(again(x)).To(BeTemporally("~", x.r.sh.clock.Now().Add(time.Hour), time.Microsecond))
		chats, _ := x.r.svc.List(ctx, alice, 10)
		Expect(chats).To(BeEmpty(), "no model turn")
	})

	It("Got it answers and changes nothing", func() {
		x := setup()
		Expect(tap(x, 1, reminders.ActionID(token, "ok"))).To(Equal(it.T("reminder.noted")))
		Expect(again(x).IsZero()).To(BeTrue())
	})

	It("answers that the reminder is gone when the thing is no longer there", func() {
		x := setup()
		// An expired thing leaves its marks behind.
		Expect(x.things.ExpireThing(ctx, thing)).To(Succeed())
		Expect(tap(x, 1, reminders.ActionID(token, "1h"))).To(Equal(it.T("reminder.gone")))
		Expect(again(x).IsZero()).To(BeTrue())
	})

	It("refuses a token of another person or another binding", func() {
		x := setup()
		now := x.r.sh.clock.Now()
		gone := hostmsg.In("en").T("reminder.gone")
		Expect(x.things.Claim(ctx, reminders.Mark{Token: "BBBBBBBBBBBBBBBBBBBB", ThingID: thing, User: "bob", Kind: reminders.MarkAt, Due: now})).To(BeTrue())
		Expect(tap(x, 1, reminders.ActionID("BBBBBBBBBBBBBBBBBBBB", "1h"))).To(Equal(gone))
		Expect(tap(x, 2, reminders.ActionID("never-sent", "1h"))).To(Equal(gone))
		Expect(tap(x, 3, reminders.ActionID(token, "later"))).To(Equal(gone))

		// Reminders of this add-on now go to another connection.
		_, err := x.deleg.Put(ctx, alice, "notes", "another-binding", "", now)
		Expect(err).NotTo(HaveOccurred())
		Expect(tap(x, 4, reminders.ActionID(token, "1h"))).To(Equal(gone))
		Expect(again(x).IsZero()).To(BeTrue())
	})

	It("gives a person who lost the add-on no title and no snooze", func() {
		x := setup()
		x.refused.Store(true)
		reply := tap(x, 1, reminders.ActionID(token, "1h"))
		Expect(reply).To(Equal(it.T("reminder.gone")))
		Expect(reply).NotTo(ContainSubstring("SENTINEL"))
		Expect(again(x).IsZero()).To(BeTrue())
	})

	It("accepts the reply words 1h on a kind without buttons, within 2 hours", func() {
		x := setupKind(false)
		Expect(say(x, 1, "tell me in 1h")).To(Equal("Hello from the agent."))
		Expect(say(x, 2, " 1H.")).To(Equal(snoozed(x)))
		Expect(again(x)).NotTo(BeZero())

		x.r.sh.clock.Advance(2*time.Hour + time.Minute)
		Expect(say(x, 3, "1h")).To(Equal("Hello from the agent."))
	})

	It("takes no reply word on a kind with buttons", func() {
		x := setup()
		Expect(say(x, 1, "1h")).To(Equal("Hello from the agent."))
		Expect(again(x).IsZero()).To(BeTrue())
	})
})
