package studio_test

import (
	"context"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/mudler/LocalAI/core/services/studio"
	"github.com/mudler/LocalAI/core/services/studio/triggers"
)

var _ = Describe("clearing the plan and the gap of a trigger", func() {
	ctx := context.Background()

	It("keeps what a save leaves empty, and clears what it names in Clear", func() {
		r := newTrigRig(saySummary)
		tr := r.schedule(studio.TriggerInput{Kind: triggers.KindEvent, Source: "webhook", Name: "Hook", Reads: "Mail", Writes: "data/out.json",
			Widget: "w1", MinGap: 5 * time.Minute})
		in := studio.TriggerInput{Kind: triggers.KindEvent, Source: "webhook", Name: "Hook", Prompt: "Review the open items.", Model: "m"}
		got, err := r.host.UpdateTrigger(ctx, alice, tr.ID, in)
		Expect(err).NotTo(HaveOccurred())
		Expect([]string{got.Reads, got.Writes, got.Widget}).To(Equal([]string{"Mail", "data/out.json", "w1"}), "a form that does not show them keeps them")
		Expect(got.MinGap).To(Equal(5 * time.Minute))

		in.Clear = []string{studio.ClearReads, studio.ClearWidget, studio.ClearMinGap}
		got, err = r.host.UpdateTrigger(ctx, alice, tr.ID, in)
		Expect(err).NotTo(HaveOccurred())
		Expect([]string{got.Reads, got.Writes, got.Widget}).To(Equal([]string{"", "data/out.json", ""}))
		Expect(got.MinGap).To(BeZero(), "back to the default")
	})
})
