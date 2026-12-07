// SPDX-License-Identifier: MIT
package addons

import (
	"context"
	"errors"
	"fmt"
	"github.com/mudler/LocalAI/core/services/addons/catalog"
	"sync/atomic"
	"testing"
	"time"

	"github.com/mudler/LocalAI/core/services/addons/packages"
	"github.com/mudler/LocalAI/pkg/addons/contract"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

var _ = Describe("manual outcome reconciliation", func() {
	It("does not report a failed completion write as success, then reads the reconciled operation", func() {
		cfg, cat, i := fixture()
		m := open(cfg, cat, i)
		r := &manualReview{operationID: "receipt-test", ManualFileReview: ManualFileReview{State: "unknown", Digest: "sha256:test"}}
		approval := &packages.ManualApproval{Digest: r.Digest}
		next := Status{AddonID: "sample", Installed: true, Generation: 1, Generations: []Generation{{Number: 1, Receipt: packages.PackageReceipt{ManualApproval: approval}}}}
		op := journalOperation{Command: command(r.operationID, "install"), ManualApproval: approval, Next: &next, Status: OperationStatus{OperationID: r.operationID, Phase: string(lifecyclePrepared), Generation: 1}}
		m.journal.Operations[r.operationID] = op
		Expect(m.linkOutcome(r)).To(Succeed())
		key := outcomeKey(r.Handle, r.owner)
		Expect(m.journal.ManualOutcomes[key].Until.IsZero()).To(BeTrue())
		Expect(m.persist("prepared")).To(Succeed())
		Expect(m.journal.ManualOutcomes[key].Until.IsZero()).To(BeTrue())
		beforeCompletion := time.Now()
		m.boundary = func(phase string) error {
			if phase == "completed" {
				return errors.New("completion write uncertain")
			}
			return nil
		}
		st, e := m.applyCurrent(ctx, op, false)
		Expect(e).To(HaveOccurred())
		Expect(st.Phase).To(Equal("completed"))
		m.resolveManual(r)
		Expect(r.State).To(Equal("unknown"))
		m.boundary = nil
		Expect(m.Reconcile(ctx)).To(Succeed())
		Expect(m.journal.ManualOutcomes[key].Until).To(BeTemporally(">=", beforeCompletion.Add(manualOutcomeTTL)))
		m.resolveManual(r)
		Expect(r.State).To(Equal("installed"))
		Expect(r.outcome.OperationID).To(Equal(op.Command.OperationID))
		Expect(m.journal.Addons["sample"].Generation).To(Equal(uint64(1)))
	})
})

func TestExpiredManualAuthorityDoesNotEraseCancelledOutcome(t *testing.T) {
	a := contract.Actor{UserID: "alice", CredentialID: "session:one", Mode: "named-user"}
	r := &manualReview{ManualFileReview: ManualFileReview{State: "cancelled", Expires: time.Now().Add(-time.Minute)}, owner: manualOwner(a), retainUntil: time.Now().Add(time.Minute)}
	m := &Manager{manualReviews: map[string]*manualReview{"test": r}, admin: func(context.Context, contract.Actor) error { return nil }, release: func() error { return nil }}
	st, err := m.CommitManualFile(context.Background(), a, "test", ManualFileConsent{})
	if err != nil || st.Phase != "cancelled" {
		t.Fatal(st, err)
	}
	r.retainUntil = time.Now().Add(-time.Second)
	if _, err = m.ManualFileStatus(context.Background(), a, "test"); !errors.Is(err, ErrManualReview) {
		t.Fatal(err)
	}
}

func TestManualAuthorityCheckedInsidePolicyFence(t *testing.T) {
	for _, expiry := range []bool{false, true} {
		s := &catalog.Sources{}
		var revoked atomic.Bool
		checked := make(chan struct{}, 1)
		m := &Manager{catalog: catalog.Catalog{Sources: s}, admin: func(context.Context, contract.Actor) error {
			checked <- struct{}{}
			if revoked.Load() {
				return ErrForbidden
			}
			return nil
		}}
		r := &manualReview{sources: s.PolicyStamp(), ManualFileReview: ManualFileReview{Expires: time.Now().Add(time.Hour)}}
		release, _ := s.HoldPolicy(r.sources)
		result := make(chan error)
		go func() {
			unlock, e := m.holdManualPolicy(context.Background(), contract.Actor{}, r)
			if unlock != nil {
				unlock()
			}
			result <- e
		}()
		select {
		case <-checked:
			release()
			t.Fatal("authenticated before taking policy lock")
		case <-time.After(20 * time.Millisecond):
		}
		if expiry {
			r.Expires = time.Now().Add(-time.Second)
		} else {
			revoked.Store(true)
		}
		release()
		if e := <-result; !errors.Is(e, ErrManualReview) {
			t.Fatal("stale authorization", e)
		}
	}
}

func TestCancellationRevokesEvenAtOutcomeCapacity(t *testing.T) {
	a := contract.Actor{UserID: "alice", CredentialID: "session:one", Mode: "named-user"}
	r := &manualReview{ManualFileReview: ManualFileReview{State: "permissions", Expires: time.Now().Add(time.Minute)}, owner: manualOwner(a)}
	m := &Manager{manualReviews: map[string]*manualReview{"test": r}, admin: func(context.Context, contract.Actor) error { return nil }, release: func() error { return nil }}
	m.journal.ManualOutcomes = map[string]manualOutcomeLink{}
	for i := range 128 {
		m.journal.ManualOutcomes[fmt.Sprint(i)] = manualOutcomeLink{Until: time.Now().Add(time.Hour)}
	}
	_ = m.CancelManualFile(context.Background(), a, "test")
	if r.State != "cancelled" {
		t.Fatalf("still authorized: %s", r.State)
	}
	st, e := m.CommitManualFile(context.Background(), a, "test", ManualFileConsent{})
	if e != nil || st.Phase != "cancelled" || len(m.journal.Operations) != 0 {
		t.Fatal(st, e)
	}
}
