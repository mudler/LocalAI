package studio_test

import (
	"context"
	"strings"
	"sync/atomic"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/mudler/LocalAI/addons/telegram/transport"
	"github.com/mudler/LocalAI/core/services/addons/delegations"
	"github.com/mudler/LocalAI/core/services/addons/hostops"
	"github.com/mudler/LocalAI/core/services/addons/reminders"
	"github.com/mudler/LocalAI/core/services/notify"
	"github.com/mudler/LocalAI/core/services/studio"
	"github.com/mudler/LocalAI/core/services/studio/connectors"
	"github.com/mudler/LocalAI/core/services/studio/hostmsg"
	"github.com/mudler/LocalAI/pkg/addons/contract"
	"github.com/mudler/LocalAI/tests/studiobot"
)

// reminderHost allows the runner everything and sends through the chats.
type reminderHost struct {
	conns   *studio.Connectors
	consent reminders.Consent
}

func (h *reminderHost) Access(context.Context, string, string, string) (reminders.Access, error) {
	return reminders.AccessOK, nil
}

func (h *reminderHost) Consent(context.Context, string, string, string) (reminders.Consent, error) {
	return h.consent, nil
}

func (h *reminderHost) Facts(context.Context, string) (hostops.AddonFacts, bool, error) {
	return hostops.AddonFacts{Name: "Notes"}, true, nil
}

func (h *reminderHost) ResourceName(context.Context, string, string, string) (string, error) {
	return "Home", nil
}

func (h *reminderHost) Send(ctx context.Context, binding, text string, actions []contract.MessageAction, hintKey string) error {
	return h.conns.PostReminder(ctx, binding, text, actions, hintKey)
}

func (h *reminderHost) EveryoneIsOwner() bool { return false }

func (h *reminderHost) ResourceGone(context.Context, string, string) (bool, error) {
	return false, nil
}

func (h *reminderHost) Reminds(context.Context, string) (bool, error) { return true, nil }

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
		Expect(x.things.SetTold(ctx, token, []string{x.b.ID}, x.r.sh.clock.Now())).To(Succeed())
		Expect(say(x, 1, "tell me in 1h")).To(Equal("Hello from the agent."))
		Expect(say(x, 2, " 1H.")).To(Equal(snoozed(x)))
		Expect(again(x)).NotTo(BeZero())

		x.r.sh.clock.Advance(2*time.Hour + time.Minute)
		Expect(say(x, 3, "1h")).To(Equal("Hello from the agent."))
	})

	It("counts the 2 hours from when the message was sent", func() {
		x := setupKind(false)
		x.r.sh.clock.Advance(3 * time.Hour)
		Expect(x.things.SetTold(ctx, token, []string{x.b.ID}, x.r.sh.clock.Now())).To(Succeed())
		Expect(say(x, 1, "1h")).To(Equal(snoozed(x)))
	})

	It("answers the reply word for the resource that is still on, not a newer one turned off", func() {
		x := setupKind(false)
		now := x.r.sh.clock.Now()
		Expect(x.things.SetTold(ctx, token, []string{x.b.ID}, now)).To(Succeed())
		other := reminders.ThingID{Addon: "notes", Resource: "r2", Key: "n2"}
		Expect(x.things.PutSetting(ctx, reminders.Setting{User: alice, Addon: "notes", Resource: "r2", Dismissed: true})).To(Succeed())
		Expect(x.things.Claim(ctx, reminders.Mark{Token: "CCCCCCCCCCCCCCCCCCCC", ThingID: other, User: alice, Kind: reminders.MarkAt, Due: now})).To(BeTrue())
		Expect(x.things.SetTold(ctx, "CCCCCCCCCCCCCCCCCCCC", []string{x.b.ID}, now.Add(time.Second))).To(Succeed())
		Expect(say(x, 1, "1h")).To(Equal(snoozed(x)))
		Expect(again(x)).NotTo(BeZero())
	})

	// What the runner sends decides what a reply word answers.
	Describe("after a pass of the runner", func() {
		// run reports the things, due now unless at says otherwise, and sends
		// what is due.
		run := func(x rig, host *reminderHost, change func(*reminders.Setting), at time.Time, keys ...string) {
			_, _, err := x.things.DeleteThing(ctx, thing)
			Expect(err).NotTo(HaveOccurred())
			since := at.Add(-time.Hour)
			s := reminders.Setting{User: alice, Addon: "notes", Resource: "r1", Saved: true, AtTime: true, Zone: "UTC", Language: "it", SavedAt: since}
			if change != nil {
				change(&s)
			}
			Expect(x.things.PutSetting(ctx, s)).To(Succeed())
			for _, key := range keys {
				id := thing
				id.Key = key
				_, err := x.things.PutThing(ctx, reminders.Thing{ThingID: id, At: at, Zone: "UTC", Title: "Title " + key, Recipients: []string{alice}}, since)
				Expect(err).NotTo(HaveOccurred())
			}
			rows, err := notify.NewJSON("")
			Expect(err).NotTo(HaveOccurred())
			host.conns = x.r.conns
			runner := &reminders.Runner{Store: x.things, Host: host, Now: x.r.sh.clock.Now,
				Inbox: notify.NewService(notify.Options{Store: rows, Clock: x.r.sh.clock.Now})}
			Expect(runner.Pass(ctx)).To(Succeed())
		}
		inChat := func(x rig) *reminderHost {
			return &reminderHost{consent: reminders.Consent{Inbox: true, Chats: []string{x.b.ID}}}
		}
		sent := func(x rig, n int) {
			waitFor("the reminders", func() bool { return len(x.bot.answers()) == n })
		}
		agent := func(x rig) {
			Expect(say(x, 1, "1h")).To(Equal("Hello from the agent."))
			marks, err := x.things.Marks(ctx, alice, "notes", "r1")
			Expect(err).NotTo(HaveOccurred())
			Expect(marks).NotTo(BeEmpty())
			for _, m := range marks {
				Expect(m.Again.IsZero()).To(BeTrue())
			}
		}

		It("answers the word after the message of one thing", func() {
			x := setupKind(false)
			run(x, inChat(x), nil, x.r.sh.clock.Now(), "a")
			sent(x, 1)
			Expect(say(x, 1, "1h")).To(HavePrefix(strings.Split(it.T("reminder.snoozed", "when", "|"), "|")[0]))
		})

		It("leaves it to the agent after a grouped message", func() {
			x := setupKind(false)
			run(x, inChat(x), nil, x.r.sh.clock.Now(), "a", "b", "c", "d", "e", "f")
			sent(x, 1)
			agent(x)
		})

		It("leaves it to the agent for a missed reminder, which only the inbox got", func() {
			x := setupKind(false)
			run(x, inChat(x), nil, x.r.sh.clock.Now().Add(-time.Hour), "a")
			Expect(x.bot.answers()).To(BeEmpty())
			agent(x)
		})

		It("leaves it to the agent for a reminder that the morning list replaced", func() {
			x := setupKind(false)
			due := x.r.sh.clock.Now().UTC().Truncate(time.Minute)
			run(x, inChat(x), func(s *reminders.Setting) { s.Summary, s.SummaryAt = true, due.Format("15:04") }, due, "a")
			sent(x, 1)
			agent(x)
		})

		It("leaves it to the agent for an inbox-only reminder", func() {
			x := setupKind(false)
			run(x, &reminderHost{consent: reminders.Consent{Inbox: true}}, nil, x.r.sh.clock.Now(), "a")
			agent(x)
		})
	})

	It("takes no reply word on a kind with buttons", func() {
		x := setup()
		Expect(say(x, 1, "1h")).To(Equal("Hello from the agent."))
		Expect(again(x).IsZero()).To(BeTrue())
	})
})
