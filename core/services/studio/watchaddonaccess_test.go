// SPDX-License-Identifier: MIT
package studio_test

import (
	"context"
	"errors"
	"sync"
	"time"

	"github.com/mudler/LocalAI/core/services/addons/gateway"
	"github.com/mudler/LocalAI/core/services/studio"
	"github.com/mudler/LocalAI/core/services/studio/connectors"
	"github.com/mudler/LocalAI/core/services/studio/triggers"
	"github.com/mudler/LocalAI/pkg/addons/contract"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

// sourceGate is a per-user add-on check that refuses one add-on, or cannot
// answer at all.
type sourceGate struct {
	mu      sync.Mutex
	refused string
	down    bool
}

func (g *sourceGate) set(refused string, down bool) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.refused, g.down = refused, down
}

func (g *sourceGate) check(_ context.Context, _, addonID string) error {
	g.mu.Lock()
	defer g.mu.Unlock()
	switch {
	case g.down:
		return errors.New("the permission store is down")
	case g.refused == addonID:
		return connectors.ErrForbidden
	}
	return nil
}

// goneParent finds the armed trigger once more, then no longer: a watch that
// is deleted while one of its reminders starts.
type goneParent struct {
	triggers.Store
	mu   sync.Mutex
	id   string
	left int
}

func (s *goneParent) arm(id string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.id, s.left = id, 1
}

func (s *goneParent) GetTrigger(ctx context.Context, id string) (triggers.Trigger, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if id == s.id {
		if s.left == 0 {
			return triggers.Trigger{}, triggers.ErrNotFound
		}
		s.left--
	}
	return s.Store.GetTrigger(ctx, id)
}

func twoSources(ctx context.Context) ([]studio.WatchSource, error) {
	out, err := notesSource(ctx)
	return append(out, studio.WatchSource{ID: "mail", Title: contract.Localized{Text: "Mail"}, Events: out[0].Events}), err
}

var _ = Describe("watches and the add-ons a user may use", func() {
	ctx := context.Background()
	const refusal = `no installed add-on called "notes" reports changes`
	var (
		gate *sourceGate
		f    *flowScript
		r    *flowRig
		rule = triggers.WatchRule{Offset: -15 * time.Minute}
	)
	input := func() studio.TriggerInput {
		w := rule
		return studio.TriggerInput{Name: "My notes", Prompt: "Keep me on top of my notes.", Kind: triggers.KindEvent,
			Source: "notes", TZ: "UTC", Model: "m", Enabled: true, Watch: &w}
	}
	BeforeEach(func() {
		gate, f = &sourceGate{}, &flowScript{}
		rg := newShared().rig(f.script, studio.TriggerOptions{Sources: twoSources, Access: gate.check})
		w, err := rg.host.CreateTrigger(ctx, alice, input())
		Expect(err).NotTo(HaveOccurred())
		r = &flowRig{trigRig: rg, f: f, watch: w}
	})

	emit := func() error {
		return r.host.Emit(ctx, studio.EmitInput{Owner: alice, Addon: "notes", Decl: notesDecl("created"),
			Payload: notesPayload("1", "Pay the rent", r.sh.clock.Now().Add(26*time.Hour), "")})
	}
	runs := func(id string) []triggers.Run {
		out, err := r.sh.trg.ListRuns(ctx, id, 20)
		Expect(err).NotTo(HaveOccurred())
		return out
	}
	stored := func() triggers.Trigger {
		w, err := r.sh.trg.GetTrigger(ctx, r.watch.ID)
		Expect(err).NotTo(HaveOccurred(), "the watch is not deleted")
		return w
	}
	ids := func() []string {
		list, err := r.host.WatchSources(ctx, alice)
		Expect(err).NotTo(HaveOccurred())
		var out []string
		for _, s := range list {
			out = append(out, s.ID)
		}
		return out
	}

	It("leaves a refused add-on out of the sources, from the next call", func() {
		Expect(ids()).To(ConsistOf("notes", "mail"))
		gate.set("notes", false)
		Expect(ids()).To(ConsistOf("mail"))
		gate.set("", true)
		_, err := r.host.WatchSources(ctx, alice)
		Expect(err).To(MatchError(gateway.ErrUnavailable))
	})

	It("refuses to create, edit or switch on a watch as for an unknown add-on", func() {
		gate.set("notes", false)
		_, err := r.host.CreateTrigger(ctx, alice, input())
		Expect(err).To(MatchError(studio.ErrBadTrigger))
		Expect(err.Error()).To(ContainSubstring(refusal))
		_, err = r.host.UpdateTrigger(ctx, alice, r.watch.ID, input())
		Expect(err).To(MatchError(studio.ErrBadTrigger))
		Expect(err.Error()).To(ContainSubstring(refusal))
		_, err = r.host.SetTriggerEnabled(ctx, alice, r.watch.ID, false)
		Expect(err).NotTo(HaveOccurred(), "switching off stays possible")
		_, err = r.host.SetTriggerEnabled(ctx, alice, r.watch.ID, true)
		Expect(err).To(MatchError(ContainSubstring(refusal)))
		Expect(stored().Enabled).To(BeFalse())
		Expect(r.host.DeleteTrigger(ctx, alice, r.watch.ID)).To(Succeed(), "so does deleting")
	})

	It("drops an event of a refused add-on without an error to the add-on", func() {
		gate.set("notes", false)
		Expect(emit()).To(Succeed())
		Expect(runs(r.watch.ID)).To(BeEmpty())
		Consistently(func() []string { return f.seen }, 200*time.Millisecond).Should(BeEmpty())
	})

	It("takes nothing and changes nothing while the check cannot answer", func() {
		gate.set("", true)
		Expect(emit()).To(MatchError(gateway.ErrUnavailable))
		Expect(runs(r.watch.ID)).To(BeEmpty())
		_, err := r.host.CreateTrigger(ctx, alice, input())
		Expect(err).To(MatchError(gateway.ErrUnavailable))
		_, err = r.host.RunTrigger(ctx, alice, r.watch.ID)
		Expect(err).NotTo(HaveOccurred())
		r.pass()
		Expect(r.waitEnded(r.watch.ID).Status).To(Equal(triggers.StatusFailed))
		Expect(stored().Enabled).To(BeTrue())
		Expect(f.seen).To(BeEmpty())
	})

	It("starts no run of an existing watch", func() {
		gate.set("notes", false)
		_, err := r.host.RunTrigger(ctx, alice, r.watch.ID)
		Expect(err).NotTo(HaveOccurred())
		r.pass()
		run := r.waitEnded(r.watch.ID)
		Expect(run.Status).To(Equal(triggers.StatusSkipped))
		Expect(run.Reason).To(Equal(refusal))
		Expect(f.seen).To(BeEmpty())
		Expect(r.notes()).To(BeEmpty(), "an ordinary pause, not a failure")
		Expect(stored().Enabled).To(BeTrue())
	})

	It("starts no run of a reminder that the watch already holds", func() {
		Expect(emit()).To(Succeed())
		r.modelRun()
		rem, err := r.reminder("1")
		Expect(err).NotTo(HaveOccurred())
		seen := len(f.seen)
		gate.set("notes", false)
		r.sh.clock.Advance(rem.Reminder.Anchor.Add(-15*time.Minute).Sub(r.sh.clock.Now()) + time.Second)
		r.pass()
		run := r.waitEnded(rem.ID)
		Expect(run.Status).To(Equal(triggers.StatusSkipped))
		Expect(run.Reason).To(Equal(refusal))
		Expect(f.seen).To(HaveLen(seen))
		_, err = r.reminder("1")
		Expect(err).NotTo(HaveOccurred())
	})

	It("pauses a refused watch by an update, and stores nothing but the switch", func() {
		before := stored()
		gate.set("notes", false)
		smuggled := input()
		smuggled.Enabled, smuggled.Name = false, "Renamed"
		_, err := r.host.UpdateTrigger(ctx, alice, r.watch.ID, smuggled)
		Expect(err).To(MatchError(ContainSubstring(refusal)))
		smuggled = input()
		smuggled.Enabled, smuggled.Watch.Offset = false, -time.Hour
		_, err = r.host.UpdateTrigger(ctx, alice, r.watch.ID, smuggled)
		Expect(err).To(MatchError(ContainSubstring(refusal)))
		Expect(stored().Enabled).To(BeTrue())

		off := input()
		off.Enabled = false
		got, err := r.host.UpdateTrigger(ctx, alice, r.watch.ID, off)
		Expect(err).NotTo(HaveOccurred())
		Expect(got.Enabled).To(BeFalse())
		after := stored()
		Expect(after.Enabled).To(BeFalse())
		Expect(after.Source).To(Equal("notes"))
		Expect(after.Name).To(Equal(before.Name))
		Expect(after.Watch).To(Equal(before.Watch))
	})

	// chatRig is a watch and a chat that can ask to change it.
	chatRig := func() (*trigRig, *callScript, string, triggers.Trigger) {
		c := &callScript{}
		rg := newShared().rig(c.script, studio.TriggerOptions{Sources: twoSources, Access: gate.check})
		w, err := rg.host.CreateTrigger(ctx, alice, input())
		Expect(err).NotTo(HaveOccurred())
		return rg, c, create(rg.svc, alice), w
	}
	enabled := func(rg *trigRig, id string) bool {
		got, err := rg.host.GetTrigger(ctx, alice, id)
		Expect(err).NotTo(HaveOccurred())
		return got.Enabled
	}

	It("pauses a refused watch from a chat, and neither resumes it nor undoes the pause", func() {
		rg, c, chat, w := chatRig()
		gate.set("notes", false)
		res := c.call(rg, chat, "update_trigger", `{"ref":"My notes","enabled":false}`)
		Expect(res.Err).To(BeNil(), "%+v", res)
		Expect(enabled(rg, w.ID)).To(BeFalse())
		pause := lastCard(rg, chat)
		_, err := rg.host.UndoChange(ctx, alice, pause.ID)
		Expect(err).To(MatchError(ContainSubstring(refusal)))
		Expect(enabled(rg, w.ID)).To(BeFalse())
		res = c.call(rg, chat, "update_trigger", `{"ref":"My notes","enabled":true}`)
		Expect(res.Out + errText(res.Err)).To(ContainSubstring("no installed add-on called"))
		Expect(enabled(rg, w.ID)).To(BeFalse())
	})

	It("keeps the reminder rule through an edit from a chat, also one recorded without it", func() {
		for _, old := range []bool{false, true} {
			rg, c, chat, w := chatRig()
			res := c.call(rg, chat, "update_trigger", `{"ref":"My notes","name":"Renamed"}`)
			Expect(res.Err).To(BeNil(), "%+v", res)
			card := lastCard(rg, chat)
			if old { // a record stored before records kept the rule
				rec, err := rg.sh.trg.GetTrigger(ctx, card.ID)
				Expect(err).NotTo(HaveOccurred())
				rec.Watch = nil
				Expect(rg.sh.trg.PutTrigger(ctx, rec)).To(Succeed())
			}
			got, err := rg.host.ApplyChange(ctx, alice, card.ID)
			Expect(err).NotTo(HaveOccurred())
			Expect(got.Name).To(Equal("Renamed"))
			Expect(got.Watch).To(Equal(w.Watch), "old record: %t", old)
			back, err := rg.host.UndoChange(ctx, alice, card.ID)
			Expect(err).NotTo(HaveOccurred())
			Expect(back.Watch).To(Equal(w.Watch), "old record: %t", old)
		}
	})

	It("refuses an edit of a refused watch from a chat, and its apply", func() {
		rg, c, chat, w := chatRig()
		res := c.call(rg, chat, "update_trigger", `{"ref":"My notes","name":"Renamed"}`)
		Expect(res.Err).To(BeNil(), "%+v", res)
		card := lastCard(rg, chat)
		gate.set("notes", false)
		_, err := rg.host.ApplyChange(ctx, alice, card.ID)
		Expect(err).To(MatchError(ContainSubstring(refusal)))
		res = c.call(rg, chat, "update_trigger", `{"ref":"My notes","name":"Again"}`)
		Expect(res.Out + errText(res.Err)).To(ContainSubstring("no installed add-on called"))
		got, err := rg.host.GetTrigger(ctx, alice, w.ID)
		Expect(err).NotTo(HaveOccurred())
		Expect(got.Name).To(Equal("My notes"))
	})

	It("restores a deleted watch with its reminder rule", func() {
		rg, c, chat, w := chatRig()
		res := c.call(rg, chat, "delete_trigger", `{"ref":"My notes"}`)
		Expect(res.Err).To(BeNil(), "%+v", res)
		card := lastCard(rg, chat)
		_, err := rg.host.ApplyChange(ctx, alice, card.ID)
		Expect(err).NotTo(HaveOccurred())
		back, err := rg.host.UndoChange(ctx, alice, card.ID)
		Expect(err).NotTo(HaveOccurred())
		Expect(back.Watch).To(Equal(w.Watch))
	})

	It("does not restore a deleted watch of a refused add-on as enabled", func() {
		rg, c, chat, w := chatRig()
		res := c.call(rg, chat, "delete_trigger", `{"ref":"My notes"}`)
		Expect(res.Err).To(BeNil(), "%+v", res)
		card := lastCard(rg, chat)
		_, err := rg.host.ApplyChange(ctx, alice, card.ID)
		Expect(err).NotTo(HaveOccurred())
		gate.set("notes", false)
		_, err = rg.host.UndoChange(ctx, alice, card.ID)
		Expect(err).To(MatchError(ContainSubstring(refusal)))
		_, err = rg.host.GetTrigger(ctx, alice, w.ID)
		Expect(err).To(MatchError(triggers.ErrNotFound))
		gate.set("", false)
		_, err = rg.host.UndoChange(ctx, alice, card.ID)
		Expect(err).NotTo(HaveOccurred(), "the undo is still open")
	})

	It("keeps the error of the store out of the run and the notification", func() {
		gate.set("", true)
		_, err := r.host.RunTrigger(ctx, alice, r.watch.ID)
		Expect(err).NotTo(HaveOccurred())
		r.pass()
		run := r.waitEnded(r.watch.ID)
		Expect(run.Status).To(Equal(triggers.StatusFailed))
		Expect(run.Reason).To(Equal("the access to the add-on could not be checked"))
		Eventually(r.notes).ShouldNot(BeEmpty())
		for _, n := range r.notes() {
			Expect(n.Title + n.Body).NotTo(ContainSubstring("permission store"))
		}
	})

	It("runs a reminder whose watch is gone by the time it starts, as before", func() {
		sh := newShared()
		gone := &goneParent{Store: sh.trg}
		sh.trg = gone
		rg := sh.rig(f.script, studio.TriggerOptions{Sources: twoSources, Access: gate.check})
		w, err := rg.host.CreateTrigger(ctx, alice, input())
		Expect(err).NotTo(HaveOccurred())
		rem, err := rg.host.SetReminder(ctx, w, studio.ReminderInput{Key: "notes:1", Anchor: sh.clock.Now().Add(26 * time.Hour).Format(time.RFC3339), Title: "Pay the rent"})
		Expect(err).NotTo(HaveOccurred())
		gone.arm(w.ID)
		_, err = rg.host.RunTrigger(ctx, alice, rem.ID)
		Expect(err).NotTo(HaveOccurred())
		rg.pass()
		Expect(rg.waitEnded(rem.ID).Status).To(Equal(triggers.StatusDone))
	})

	It("does not confirm a proposed watch of an add-on refused meanwhile", func() {
		c := &callScript{}
		rg := newShared().rig(c.script, studio.TriggerOptions{Sources: twoSources, Access: gate.check})
		chat := create(rg.svc, alice)
		res := c.call(rg, chat, "propose_trigger", `{"name":"My notes","prompt":"p","kind":"event","source":"notes","watch":{"offset_minutes":-30}}`)
		Expect(res.Err).To(BeNil(), "%+v", res)
		card := lastCard(rg, chat)
		gate.set("notes", false)
		_, err := rg.host.ConfirmProposal(ctx, alice, card.ID, "UTC")
		Expect(err).To(MatchError(ContainSubstring(refusal)))
	})
})
