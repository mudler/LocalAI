package studio_test

import (
	"context"
	"errors"
	"time"

	"github.com/mudler/LocalAI/core/services/studio"
	"github.com/mudler/LocalAI/core/services/studio/connectors"
	"github.com/mudler/LocalAI/core/services/studio/studiotest"
	"github.com/mudler/LocalAI/core/services/studio/triggers"
	"github.com/mudler/LocalAI/core/services/studio/workspace"
	"github.com/mudler/LocalAI/pkg/addons/contract"

	"github.com/mudler/LocalAI/core/services/notify"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

// A connection gets the result of a trigger only when the trigger selected it.
// The notification chat of a connection is not such a selection.
var _ = Describe("which connections get the result of a trigger", func() {
	ctx := context.Background()

	// setup binds two connections with a notification chat and hooks the Inbox
	// to Forward, as the application does.
	setup := func(script func(workspace.Actor, string) []studiotest.ToolStep) (*connRig, *scriptedBot, connectors.Binding) {
		sh, bot := newShared(), newScriptedBot()
		// The fake bot allows one reader and both connections share it, so the
		// polls fail with an error that does not switch a connection off.
		bot.fail["getUpdates"] = func() (int, string) { return 500, `{"ok":false,"error_code":500,"description":"down"}` }
		r := newConnRig(sh, connStore(), bot, script, nil)
		gate := &capSwitch{}
		r.svc.SetCapabilityGate(gate)
		gate.set(contract.CapTalkbackChannels, true)
		gate.set(studio.CapTriggersRun, true)
		r.bind(studio.ConnectorInput{Name: "Unrelated", Allow: []string{"11"}, NotifyChat: "314"})
		chosen := r.bind(studio.ConnectorInput{Name: "Chosen", Allow: []string{"11"}, NotifyChat: "315",
			Channels: []connectors.Channel{{ID: "11", Label: "Ops", Approved: true}}})
		r.inbox.OnAdd(func(n notify.Notification) { r.conns.Forward(context.Background(), n) })
		return r, bot, chosen
	}
	sentTo := func(bot *scriptedBot) []int64 {
		bot.mu.Lock()
		defer bot.mu.Unlock()
		out := []int64{}
		for _, c := range bot.sentTo {
			out = append(out, int64(c))
		}
		return out
	}
	channel := func(b connectors.Binding, mode string) triggers.Route {
		return triggers.Route{Connection: b.ID, Target: triggers.TargetChannel, Channel: "11", Mode: mode}
	}

	It("sends nothing outside the Inbox for a trigger with no route", func() {
		r, bot, _ := setup(saySummary)
		tr := r.schedule(studio.TriggerInput{})
		r.due()
		Expect(r.waitEnded(tr.ID).Status).To(Equal(triggers.StatusDone))
		until("the Inbox notice", func() bool { return len(r.notes()) > 0 })
		Expect(r.notes()).To(ContainElement(HaveField("Title", "Nightly review finished")))
		Consistently(func() []int64 { return sentTo(bot) }, "300ms").Should(BeEmpty())
	})

	It("delivers once, to the connection of the route only", func() {
		r, bot, chosen := setup(saySummary)
		tr := r.schedule(studio.TriggerInput{})
		stored, err := r.sh.trg.GetTrigger(ctx, tr.ID)
		Expect(err).NotTo(HaveOccurred())
		stored.Route = channel(chosen, "")
		Expect(r.sh.trg.PutTrigger(ctx, stored)).To(Succeed())
		r.due()
		r.waitEnded(tr.ID)
		until("the report", func() bool { return len(sentTo(bot)) > 0 })
		Consistently(func() []int64 { return sentTo(bot) }, "300ms").Should(Equal([]int64{11}))
		Expect(r.notes()).To(BeEmpty())
	})

	It("tells only the connection of the route that a one-off run failed", func() {
		r, bot, chosen := setup(func(workspace.Actor, string) []studiotest.ToolStep {
			return []studiotest.ToolStep{{Err: errors.New("the model is down")}}
		})
		tr := r.schedule(studio.TriggerInput{Name: "Once", Kind: triggers.KindSchedule, Schedule: "once 2026-10-27 08:00", TZ: "UTC"})
		stored, err := r.sh.trg.GetTrigger(ctx, tr.ID)
		Expect(err).NotTo(HaveOccurred())
		stored.Route = channel(chosen, triggers.ModeOnProblem)
		Expect(r.sh.trg.PutTrigger(ctx, stored)).To(Succeed())
		r.due()
		until("the alert", func() bool { return len(sentTo(bot)) > 0 })
		Consistently(func() []int64 { return sentTo(bot) }, "300ms").Should(Equal([]int64{11}))
		Expect(r.notes()).NotTo(BeEmpty(), "the Inbox has the failure too")
	})

	// A timer set from a chat is the person's own "remind me": with no route it
	// reaches the notification chats.
	timer := func(source string) studio.TriggerInput {
		return studio.TriggerInput{Name: "Tea", Kind: triggers.KindSchedule, Schedule: "once 2026-10-27 08:00", TZ: "UTC", SourceChatID: source}
	}
	failing := func(workspace.Actor, string) []studiotest.ToolStep {
		return []studiotest.ToolStep{{Err: errors.New("the model is down")}}
	}

	DescribeTable("sends a one-off timer set from a chat to the notification chats",
		func(script func(workspace.Actor, string) []studiotest.ToolStep, title string) {
			r, bot, _ := setup(script)
			r.schedule(timer("chat-1"))
			r.due()
			until("both notification chats", func() bool { return len(sentTo(bot)) >= 2 })
			Consistently(func() []int64 { return sentTo(bot) }, "300ms").Should(ConsistOf(int64(314), int64(315)))
			Expect(r.notes()).To(ContainElement(HaveField("Title", title)))
		},
		Entry("when it ends", saySummary, "Tea finished"),
		Entry("when it fails", failing, "Tea failed"),
	)

	DescribeTable("delivers a one-off timer with a route once, on the route only",
		func(script func(workspace.Actor, string) []studiotest.ToolStep) {
			r, bot, chosen := setup(script)
			tr := r.schedule(timer("chat-1"))
			stored, err := r.sh.trg.GetTrigger(ctx, tr.ID)
			Expect(err).NotTo(HaveOccurred())
			stored.Route = channel(chosen, "")
			Expect(r.sh.trg.PutTrigger(ctx, stored)).To(Succeed())
			r.due()
			until("the message", func() bool { return len(sentTo(bot)) > 0 })
			Consistently(func() []int64 { return sentTo(bot) }, "300ms").Should(Equal([]int64{11}))
		},
		Entry("when it ends", saySummary),
		Entry("when it fails", failing),
	)

	DescribeTable("keeps every other automation with no route in the Inbox",
		func(in studio.TriggerInput) {
			r, bot, _ := setup(saySummary)
			tr := r.schedule(in)
			r.due()
			r.waitEnded(tr.ID)
			until("the Inbox notice", func() bool { return len(r.notes()) > 0 })
			Consistently(func() []int64 { return sentTo(bot) }, "300ms").Should(BeEmpty())
		},
		Entry("a recurring one set from a chat", studio.TriggerInput{SourceChatID: "chat-1"}),
		Entry("a one-off made outside a chat", timer("")),
	)

	It("still sends a reminder that reports to the Inbox to the notification chats", func() {
		r, bot, _ := setup(saySummary)
		w := triggers.Trigger{ID: "w1", Owner: alice, Name: "My notes", Prompt: "Watch.", Enabled: true, Kind: triggers.KindEvent, Source: "notes", TZ: "UTC",
			Model: "m", Watch: &triggers.WatchRule{Offset: -15 * time.Minute}}
		Expect(r.sh.trg.PutTrigger(ctx, w)).To(Succeed())
		due := r.sh.clock.Now().Add(time.Hour)
		rem := triggers.Trigger{ID: "rem1", Owner: alice, Name: "Standup", Prompt: "remind me", Enabled: true, Kind: triggers.KindReminder, TZ: "UTC",
			Model: "m", Since: r.sh.clock.Now(), Reminder: &triggers.Reminder{ParentID: "w1", Key: "notes:1", Title: "Standup", Anchor: due, Offset: -15 * time.Minute, Task: "remind me"}}
		Expect(r.sh.trg.PutTrigger(ctx, rem)).To(Succeed())
		r.sh.clock.Advance(46 * time.Minute)
		r.pass()
		until("both notification chats", func() bool { return len(sentTo(bot)) == 2 })
		Expect(sentTo(bot)).To(ConsistOf(int64(314), int64(315)))
	})

	It("does not send a note that an automation puts in the Inbox", func() {
		r, bot, _ := setup(saySummary)
		r.conns.Forward(ctx, notify.Notification{Principal: alice, Source: notify.SourceTrigger, Title: "A workflow step", Body: "x"})
		Consistently(func() []int64 { return sentTo(bot) }, "300ms").Should(BeEmpty())
	})

	// An approval that waits is a keyed row: the flag must survive the store.
	It("keeps the request for the chats on a keyed item", func() {
		r, bot, _ := setup(saySummary)
		_, _, err := r.inbox.Upsert(ctx, notify.Notification{Principal: alice, Kind: notify.KindNeedsAttention, Status: notify.StatusOK,
			Source: notify.SourceTrigger, Key: "approval:1", Ids: []string{"1"}, Title: "Waiting for you", ToChat: true}, notify.ModeSet)
		Expect(err).NotTo(HaveOccurred())
		until("both notification chats", func() bool { return len(sentTo(bot)) == 2 })
	})
})
