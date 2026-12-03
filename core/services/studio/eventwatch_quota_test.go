// SPDX-License-Identifier: MIT
package studio_test

import (
	"context"
	"errors"
	"fmt"
	"sync/atomic"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/mudler/LocalAI/core/services/studio"
	"github.com/mudler/LocalAI/core/services/studio/triggers"
	"github.com/mudler/LocalAI/pkg/addons/contract"
)

// brokenList fails to list the triggers of an owner while down is set, which
// is what an event meets first.
type brokenList struct {
	triggers.Store
	down *atomic.Bool
}

func (b brokenList) ListTriggers(ctx context.Context, owner string) ([]triggers.Trigger, error) {
	if b.down.Load() {
		return nil, errors.New("the store is away")
	}
	return b.Store.ListTriggers(ctx, owner)
}

var _ = Describe("the hourly cap of polled events", func() {
	It("counts an event once, however often it is handed over", func() {
		ctx := context.Background()
		f := newFeed()
		sh := newShared()
		var down atomic.Bool
		sh.trg = brokenList{Store: sh.trg, down: &down}
		r := sh.rig(saySummary, f.options())
		t := r.schedule(studio.TriggerInput{Kind: triggers.KindEvent, Name: "Items", Source: "feed", EventType: feedType,
			Setup: map[string]string{"box": "a"}})
		Expect(r.host.PollEvents(ctx)).To(Succeed())
		for i := range contract.MaxPollEvents {
			f.add("a", fmt.Sprintf("item %d", i))
		}
		down.Store(true)
		// More attempts than the cap holds batches, all within one hour.
		for _, wait := range []time.Duration{2, 2, 3, 5, 9} {
			r.sh.clock.Advance(wait * time.Minute)
			Expect(r.host.PollEvents(ctx)).To(Succeed())
		}
		down.Store(false)
		r.sh.clock.Advance(17 * time.Minute)
		Expect(r.host.PollEvents(ctx)).To(Succeed())
		runs, err := r.sh.trg.ListRuns(ctx, t.ID, 0)
		Expect(err).NotTo(HaveOccurred())
		Expect(runs).NotTo(BeEmpty(), "the events were lost")
		cs, err := r.sh.trg.EventCursors(ctx)
		Expect(err).NotTo(HaveOccurred())
		Expect(cs[0].Cursor).NotTo(BeEmpty())
		Expect(cs[0].Failures).To(BeZero())
	})
})
