// SPDX-License-Identifier: MIT
package studio_test

import (
	"context"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/mudler/LocalAI/core/services/studio"
	"github.com/mudler/LocalAI/core/services/studio/triggers"
	"github.com/mudler/LocalAI/core/services/studio/workflows/engine"
	"github.com/mudler/LocalAI/pkg/addons/contract"
)

var _ = Describe("the chain of reactions of a trigger's chat run", func() {
	ctx := context.Background()
	var (
		r *trigRig
		t triggers.Trigger
	)
	BeforeEach(func() {
		r = newTrigRig(saySummary)
		t = r.schedule(studio.TriggerInput{})
		t.Kind, t.Schedule, t.TZ, t.Source = triggers.KindEvent, "", "", "notes"
		Expect(r.sh.trg.PutTrigger(ctx, t)).To(Succeed())
	})
	emit := func(id, chatID string, chain contract.EventChain) {
		Expect(r.host.Emit(ctx, studio.EmitInput{Owner: alice, Addon: "notes", Decl: notesDecl("created"),
			Payload: []byte(`{"item":{"id":"` + id + `","name":"x"}}`), ChatID: chatID, Chain: chain})).To(Succeed())
	}

	It("is one hop further than the run for what its chat changes", func() {
		emit("1", "", contract.EventChain{Trace: "ev-first", Hops: 2})
		run := r.waitEnded(t.ID)
		Expect(run.Hops).To(Equal(2))
		Expect(r.host.ChainOfChat(ctx, alice, run.ChatID)).To(Equal(contract.EventChain{Trace: "ev-first", Hops: 3}))
	})

	It("starts at the run for a run that no chain started", func() {
		emit("1", "", contract.EventChain{})
		run := r.waitEnded(t.ID)
		Expect(r.host.ChainOfChat(ctx, alice, run.ChatID)).To(Equal(contract.EventChain{Trace: run.ID, Hops: 1}))
	})

	It("starts no chat run past the longest chain", func() {
		emit("1", "", contract.EventChain{Trace: "ev-first", Hops: engine.MaxHops + 1})
		run := r.waitEnded(t.ID)
		Expect(run.Status).To(Equal(triggers.StatusSkipped))
		Expect(run.Reason).To(Equal("too many automations started one another"))
		Expect(run.ChatID).To(BeEmpty())
	})

	It("is empty for a chat of no run", func() {
		Expect(r.host.ChainOfChat(ctx, alice, "")).To(BeZero())
		Expect(r.host.ChainOfChat(ctx, alice, "no-such-chat")).To(BeZero())
	})
})
