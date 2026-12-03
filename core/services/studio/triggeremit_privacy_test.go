// SPDX-License-Identifier: MIT
package studio_test

import (
	"context"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/mudler/LocalAI/core/privacy"
	"github.com/mudler/LocalAI/core/services/studio"
	"github.com/mudler/LocalAI/core/services/studio/triggers"
)

var _ = Describe("events of a zero-retention call", func() {
	It("start no run and keep nothing", func() {
		r := newTrigRig(saySummary)
		t := r.schedule(studio.TriggerInput{})
		t.Kind, t.Schedule, t.TZ, t.Source = triggers.KindEvent, "", "", "notes"
		Expect(r.sh.trg.PutTrigger(context.Background(), t)).To(Succeed())
		ctx := privacy.WithLevel(context.Background(), privacy.ZeroRetention)
		Expect(r.host.Emit(ctx, studio.EmitInput{Owner: alice, Addon: "notes", Decl: notesDecl("created"),
			Payload: []byte(`{"item":{"id":"1","name":"secret"}}`)})).To(Succeed())
		Expect(r.sh.trg.ListRuns(context.Background(), t.ID, 10)).To(BeEmpty())
	})
})
