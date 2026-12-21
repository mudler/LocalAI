// SPDX-License-Identifier: MIT
package upgraderun_test

import (
	"context"
	"errors"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	. "github.com/mudler/LocalAI/core/services/upgraderun"
)

var _ = Describe("Current upgrade issues", func() {
	ctx := WithActor(context.Background(), "reader")
	It("retires only failures of a replaced installation across list, get and retry", func() {
		var reads int
		generation := uint64(2)
		h := newHarness(harnessOpts{installations: func(ctx context.Context) ([]AddonInstallation, error) {
			Expect(ActorFrom(ctx)).To(Equal("reader"))
			reads++
			return []AddonInstallation{{ID: "foreman", Generation: generation}, {ID: "notes", Generation: 2}}, nil
		}})
		for _, id := range []string{"foreman", "notes"} {
			h.addons.add(AddonCandidate(AddonVersions{ID: id, Generation: 2, InstalledDigest: "old", CandidateDigest: "2"}))
		}
		r := h.start(si(KindAddon, "foreman"), si(KindAddon, "notes"))
		_, err := h.svc.Get(ctx, r.ID)
		Expect(err).NotTo(HaveOccurred())
		Expect(reads).To(BeZero())
		for _, id := range []string{"foreman", "notes"} {
			h.jobs.fail(h.jobOf("addon:"+id), "", "upgrade failed (upgrade_failed)")
		}
		Eventually(func() RunState { return h.state(r.ID) }).Should(Equal(RunFinished))
		original, err := h.svc.Get(ctx, r.ID)
		Expect(err).NotTo(HaveOccurred())
		Expect(original.Item("addon:foreman").RetryEligible()).To(BeTrue())
		// A reinstall of the same build supersedes the old observation too.
		generation++
		reads = 0
		runs, err := h.svc.List(ctx, ListOptions{})
		Expect(err).NotTo(HaveOccurred())
		Expect(reads).To(Equal(1))
		Expect(runs[0].Item("addon:foreman").Resolved).To(BeTrue())
		Expect(runs[0].Item("addon:foreman").Phase).To(Equal(PhaseFailed))
		Expect(runs[0].Item("addon:notes").Resolved).To(BeFalse())
		Expect(original.Item("addon:foreman").Resolved).To(BeFalse())
		again, err := h.svc.Retry(context.Background(), "reader", r.ID)
		Expect(err).NotTo(HaveOccurred())
		Expect(again.Items).To(HaveLen(1))
		Expect(again.Items[0].Name).To(Equal("notes"))
		history, err := h.svc.Get(context.Background(), r.ID)
		Expect(err).NotTo(HaveOccurred())
		Expect(history.Item("addon:foreman").Retryable).To(BeTrue())
	})

	It("requires evidence of replacement or removal for runs recorded before generation tracking", func() {
		var list []AddonInstallation
		var failure error
		h := newHarness(harnessOpts{installations: func(context.Context) ([]AddonInstallation, error) { return list, failure }})
		h.addons.add(AddonCandidate(AddonVersions{ID: "foreman", InstalledDigest: "old", CandidateDigest: "2"}))
		r := h.start(si(KindAddon, "foreman"))
		h.jobs.fail(h.jobOf("addon:foreman"), "", "upgrade failed (upgrade_failed)")
		Eventually(func() RunState { return h.state(r.ID) }).Should(Equal(RunFinished))
		for _, test := range []struct {
			name     string
			records  []AddonInstallation
			err      error
			resolved bool
		}{
			{"owner offline", nil, errors.New("unavailable"), false},
			{"missing snapshot", nil, nil, false},
			{"same installation", []AddonInstallation{{ID: "foreman", Generation: 2, Digest: "old"}}, nil, false},
			{"removed", []AddonInstallation{}, nil, true},
			{"upgraded", []AddonInstallation{{ID: "foreman", Generation: 3, Digest: "new"}}, nil, true},
			{"reinstalled", []AddonInstallation{{ID: "foreman", Generation: 3, Digest: "old", InstalledAt: r.CreatedAt.Add(time.Hour).Format(time.RFC3339)}}, nil, true},
		} {
			list, failure = test.records, test.err
			run, err := h.svc.Get(ctx, r.ID)
			Expect(err).NotTo(HaveOccurred())
			Expect(run.Items[0].Resolved).To(Equal(test.resolved), test.name)
		}
	})
})
