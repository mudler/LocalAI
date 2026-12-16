// SPDX-License-Identifier: MIT
package policy

import (
	"context"
	"fmt"
	"sync"
	"sync/atomic"
	"time"

	"github.com/mudler/LocalAI/core/services/addons/gateway"
	addonruntime "github.com/mudler/LocalAI/core/services/addons/runtime"
	"github.com/mudler/LocalAI/pkg/addons/contract"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

// addonAccess is the host's per-user add-on check: it refuses the add-ons a
// user may not use and can fail like a store that cannot answer. It counts
// its calls, so a spec sees that every call reads it again.
type addonAccess struct {
	mu      sync.Mutex
	refused map[string]string
	down    bool
	calls   int
}

func (a *addonAccess) check(_ context.Context, actor contract.Actor, addonID string) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.calls++
	if a.down {
		return fmt.Errorf("permissions store down")
	}
	if a.refused[actor.UserID] == addonID {
		return fmt.Errorf("add-on not allowed: %w", gateway.ErrForbidden)
	}
	return nil
}

func (a *addonAccess) refuse(user, addonID string) {
	a.mu.Lock()
	a.refused[user] = addonID
	a.mu.Unlock()
}

func (a *addonAccess) allowAll()      { a.mu.Lock(); a.refused = map[string]string{}; a.mu.Unlock() }
func (a *addonAccess) setDown(v bool) { a.mu.Lock(); a.down = v; a.mu.Unlock() }
func (a *addonAccess) count() int     { a.mu.Lock(); defer a.mu.Unlock(); return a.calls }

var _ = Describe("per-user add-on access in the policy", func() {
	bg := context.Background()
	var (
		f      *fixture
		access *addonAccess
		owner  contract.Actor
		bob    contract.Actor
		key    ResourceKey
	)
	BeforeEach(func() {
		f = newFixture(ModeNamedUser)
		access = &addonAccess{refused: map[string]string{}}
		f.opts.Access = access.check
		f.policy = New(f.store, f.opts)
		owner, bob = named("owner"), named("bob")
		key = f.create(owner)
		Expect(f.policy.SetGrant(bg, owner, key, "bob", RoleEditor)).To(Succeed())
		Expect(f.policy.Authorize(bg, bob, key, ActionWrite)).To(Succeed())
	})
	unknown := func() ResourceKey { return ResourceKey{AddonID: "fixture", ResourceID: "r-unknown"} }

	It("refuses a blocked add-on in Authorize and Admit like an unknown resource, and runs nothing", func() {
		access.refuse("bob", "fixture")
		want := f.policy.Authorize(bg, bob, unknown(), ActionRead)
		Expect(want).To(MatchError(ErrForbidden))
		Expect(f.policy.Authorize(bg, bob, key, ActionRead)).To(Equal(want))
		ran := false
		err := f.policy.Admit(bg, bob, key, ActionRead, func(context.Context) error { ran = true; return nil })
		Expect(err).To(Equal(want))
		Expect(ran).To(BeFalse())
		// The owner of the resource is not refused, and neither is another add-on.
		Expect(f.policy.Authorize(bg, owner, key, ActionWrite)).To(Succeed())
		n := 0
		Expect(f.policy.AdmitAddon(bg, bob, "other", func(context.Context) error { n++; return nil })).To(Succeed())
		Expect(n).To(Equal(1))
	})

	It("refuses AdmitAddon, Listing, Accessible and RoleOf for the blocked add-on", func() {
		access.refuse("bob", "fixture")
		n := 0
		Expect(f.policy.AdmitAddon(bg, bob, "fixture", func(context.Context) error { n++; return nil })).To(MatchError(ErrForbidden))
		Expect(n).To(BeZero())
		_, err := f.policy.Listing(bg, bob, "fixture")
		Expect(err).To(MatchError(ErrForbidden))
		_, err = f.policy.Accessible(bg, bob, "fixture")
		Expect(err).To(MatchError(ErrForbidden))
		_, err = f.policy.RoleOf(bg, bob, key)
		Expect(err).To(MatchError(ErrForbidden))
		_, err = f.policy.Register(bg, bob, "fixture")
		Expect(err).To(MatchError(ErrForbidden))
		views, err := f.policy.Listing(bg, owner, "fixture")
		Expect(err).NotTo(HaveOccurred())
		Expect(views).To(HaveLen(1))
	})

	It("reads the check on every call, so a change holds from the next call", func() {
		before := access.count()
		Expect(f.policy.Authorize(bg, bob, key, ActionRead)).To(Succeed())
		Expect(access.count()).To(BeNumerically(">", before))
		access.refuse("bob", "fixture")
		Expect(f.policy.Authorize(bg, bob, key, ActionRead)).To(MatchError(ErrForbidden))
		access.allowAll()
		Expect(f.policy.Authorize(bg, bob, key, ActionRead)).To(Succeed())
	})

	It("is unavailable, never allowed and never forbidden, when the check cannot answer", func() {
		access.setDown(true)
		err := f.policy.Authorize(bg, bob, key, ActionRead)
		Expect(err).To(MatchError(ErrUnavailable))
		Expect(err).NotTo(MatchError(ErrForbidden))
		ran := false
		Expect(f.policy.Admit(bg, bob, key, ActionRead, func(context.Context) error { ran = true; return nil })).To(MatchError(ErrUnavailable))
		Expect(f.policy.AdmitAddon(bg, bob, "fixture", func(context.Context) error { ran = true; return nil })).To(MatchError(ErrUnavailable))
		_, err = f.policy.Listing(bg, bob, "fixture")
		Expect(err).To(MatchError(ErrUnavailable))
		Expect(ran).To(BeFalse())
		// The store recovers: the same call passes again.
		access.setDown(false)
		Expect(f.policy.Authorize(bg, bob, key, ActionRead)).To(Succeed())
	})

	It("leaves the kinds that are not add-ons alone", func() {
		access.setDown(true)
		Expect(f.policy.RegisterKind(notesKind, KindSpec{
			Grantable:       notesGrantable,
			Roles:           notesRoles,
			Eligible:        notesEligible,
			CreateAuthority: func(context.Context, contract.Actor) error { return nil },
			Backing:         func(context.Context, Ref) (bool, error) { return true, nil },
		})).To(Succeed())
		ref, err := f.policy.CreateRef(bg, owner, notesKind)
		Expect(err).NotTo(HaveOccurred())
		Expect(f.policy.SetGrantRef(bg, owner, ref, "bob", RoleEditor)).To(Succeed())
		Expect(f.policy.AuthorizeRef(bg, bob, ref, ActionWrite)).To(Succeed())
		_, err = f.policy.ListingKind(bg, bob, notesKind)
		Expect(err).NotTo(HaveOccurred())
	})

	It("cancels nothing and refuses nothing when no check is installed", func() {
		f.opts.Access = nil
		p := New(f.store, f.opts)
		Expect(p.Authorize(bg, bob, key, ActionRead)).To(Succeed())
	})

	It("keeps the account check first: a stale account is refused before the add-on is asked", func() {
		f.accounts.block("bob")
		before := access.count()
		Expect(f.policy.Authorize(bg, bob, key, ActionRead)).To(MatchError(ErrForbidden))
		Expect(access.count()).To(Equal(before))
	})

	It("passes the cancellation of the caller through", func() {
		ctx, cancel := context.WithCancel(bg)
		f.opts.Access = func(ctx context.Context, _ contract.Actor, _ string) error {
			cancel()
			return ctx.Err()
		}
		f.opts.DrainTimeout = time.Second
		p := New(f.store, f.opts)
		Expect(p.Authorize(ctx, bob, key, ActionRead)).To(MatchError(context.Canceled))
	})

	It("refuses a proposal of the blocked add-on before it is previewed, and its confirmation after access is removed", func() {
		b := newBrokerFixture(ModeNamedUser)
		acc := &addonAccess{refused: map[string]string{}}
		b.policy.opts.Access = acc.check
		owner := named("owner")
		k := b.create(owner)
		pending, err := b.broker.Propose(bg, owner, b.request(k, "op-1", "write", `{"rows":[{"a":1}]}`))
		Expect(err).NotTo(HaveOccurred())
		acc.refuse("owner", "fixture")
		b.rt.mu.Lock()
		previews := b.rt.previews
		b.rt.mu.Unlock()
		_, err = b.broker.Propose(bg, owner, b.request(k, "op-2", "write", `{"rows":[{"a":1}]}`))
		Expect(err).To(MatchError(ErrForbidden))
		b.rt.mu.Lock()
		Expect(b.rt.previews).To(Equal(previews))
		b.rt.mu.Unlock()
		_, err = b.broker.Confirm(bg, session("owner"), pending.ID)
		Expect(err).To(MatchError(ErrForbidden))
		Expect(b.rt.applyCalls()).To(BeEmpty())
	})
})

// statusRuntime counts the lookups of the running instance, so a spec sees
// whether an execution status read got past the admission of the add-on.
type statusRuntime struct{ asked *atomic.Int32 }

func (r statusRuntime) Runtime(context.Context, string) (addonruntime.Instance, error) {
	r.asked.Add(1)
	return addonruntime.Instance{}, gateway.ErrUnavailable
}

var _ = Describe("per-user add-on access to proposals and execution status", func() {
	bg := context.Background()
	var (
		b      *brokerFixture
		access *addonAccess
		owner  contract.Actor
		key    ResourceKey
	)
	BeforeEach(func() {
		b = newBrokerFixture(ModeNamedUser)
		access = &addonAccess{refused: map[string]string{}}
		b.policy.opts.Access = access.check
		owner = named("owner")
		key = b.create(owner)
	})
	propose := func(op string) {
		_, err := b.broker.Propose(bg, owner, b.request(key, op, "write", `{"rows":[1]}`))
		Expect(err).NotTo(HaveOccurred())
	}

	It("leaves the proposals of a refused add-on out of the pending list and refuses them like unknown ones", func() {
		propose("op-1")
		list, err := b.broker.Pending(bg, owner)
		Expect(err).NotTo(HaveOccurred())
		Expect(list).To(HaveLen(1))

		access.refuse("owner", "fixture")
		list, err = b.broker.Pending(bg, owner)
		Expect(err).NotTo(HaveOccurred())
		Expect(list).To(BeEmpty())
		_, unknown := b.broker.Get(bg, owner, "nope")
		Expect(unknown).To(MatchError(ErrForbidden))
		_, err = b.broker.Get(bg, owner, "op-1")
		Expect(err).To(Equal(unknown))
		_, err = b.broker.Gateway().Reconcile(bg, owner, "op-1")
		Expect(err).To(Equal(unknown))
		_, err = b.broker.Unresolved(bg, session("owner"), key.ResourceID)
		Expect(err).To(Equal(unknown))

		access.setDown(true)
		_, err = b.broker.Pending(bg, owner)
		Expect(err).To(MatchError(gateway.ErrUnavailable))
		_, err = b.broker.Get(bg, owner, "op-1")
		Expect(err).To(MatchError(gateway.ErrUnavailable))
		_, err = b.broker.Gateway().Reconcile(bg, owner, "op-1")
		Expect(err).To(MatchError(gateway.ErrUnavailable))
		_, err = b.broker.Unresolved(bg, session("owner"), key.ResourceID)
		Expect(err).To(MatchError(gateway.ErrUnavailable))

		// Nothing was dropped: access given back shows the proposal again.
		access.setDown(false)
		access.allowAll()
		list, err = b.broker.Pending(bg, owner)
		Expect(err).NotTo(HaveOccurred())
		Expect(list).To(HaveLen(1))
	})

	It("refuses an execution status read of a refused add-on before its runtime is looked up", func() {
		asked := &atomic.Int32{}
		g := &gateway.Gateway{
			Revalidate: func(context.Context, contract.Actor) error { return nil },
			Admission:  b.policy.Gateway(),
			Runtime:    statusRuntime{asked},
			AuthorizeExecutionStatus: func(context.Context, contract.Actor, gateway.ExecutionStatusBinding) error {
				return gateway.ErrForbidden
			},
		}
		actor := contract.Actor{UserID: "owner", CredentialID: "c", Mode: "named-user"}
		req := gateway.ExecutionStatusRequest{Version: 1, ObservationID: "q", Binding: gateway.ExecutionStatusBinding{
			Actor: actor, AddonID: "fixture", Generation: 1, Incarnation: "inc", ExecutionTool: "run", StatusTool: "health", CurrentSelection: "rev"}}
		checked := &atomic.Int32{}
		g.AuthorizeExecutionStatus = func(context.Context, contract.Actor, gateway.ExecutionStatusBinding) error {
			checked.Add(1)
			return gateway.ErrForbidden
		}
		_, err := g.ExecutionStatusRead(bg, actor, req)
		Expect(err).To(MatchError(gateway.ErrForbidden))
		Expect(checked.Load()).To(Equal(int32(1)), "an allowed add-on gets past the admission")

		access.refuse("owner", "fixture")
		_, err = g.ExecutionStatusRead(bg, actor, req)
		Expect(err).To(MatchError(gateway.ErrForbidden))
		access.setDown(true)
		_, err = g.ExecutionStatusRead(bg, actor, req)
		Expect(err).To(MatchError(gateway.ErrUnavailable))
		Expect(checked.Load()).To(Equal(int32(1)))
		Expect(asked.Load()).To(BeZero())
	})
})

var _ = Describe("per-user add-on access to stored proposals", func() {
	bg := context.Background()

	DescribeTable("answers a repeated confirmation and a cancel of a refused add-on like an unknown proposal",
		func(state gateway.ProposalState) {
			b := newBrokerFixture(ModeNamedUser)
			access := &addonAccess{refused: map[string]string{}}
			b.policy.opts.Access = access.check
			owner := named("owner")
			p, err := b.broker.Propose(bg, owner, b.request(b.create(owner), "op", "write", `{"rows":[1]}`))
			Expect(err).NotTo(HaveOccurred())
			if state != gateway.ProposalPending {
				b.rt.mu.Lock()
				b.rt.failFirst = state != gateway.ProposalApplied
				b.rt.mu.Unlock()
				_, _ = b.broker.Confirm(bg, session("owner"), p.ID)
			}
			if state == gateway.ProposalExecuting {
				_, err = b.broker.store.transition(p.ID, []ProposalState{gateway.ProposalOutcomeUnknown}, func(x *proposalRecord) { x.State = gateway.ProposalExecuting })
				Expect(err).NotTo(HaveOccurred())
			}
			stored := func() gateway.ProposalState {
				r, ok := b.broker.store.get(p.ID)
				Expect(ok).To(BeTrue())
				return r.State
			}
			Expect(stored()).To(Equal(state))
			lookups, applies := b.rt.lookupCount(), len(b.rt.applyCalls())

			access.refuse("owner", "fixture")
			_, unknown := b.broker.Confirm(bg, session("owner"), "nope")
			Expect(unknown).To(MatchError(ErrForbidden))
			_, err = b.broker.Confirm(bg, session("owner"), p.ID)
			Expect(err).To(Equal(unknown))
			_, err = b.broker.Gateway().Confirm(bg, session("owner"), p.ID, p.Digest)
			Expect(err).To(Equal(unknown))
			view, err := b.broker.Gateway().Cancel(bg, owner, p.ID)
			Expect(err).To(Equal(unknown))
			Expect(view).To(Equal(Proposal{}))

			access.setDown(true)
			_, err = b.broker.Confirm(bg, session("owner"), p.ID)
			Expect(gateway.StatusFor(err)).To(Equal(503))
			_, err = b.broker.Gateway().Cancel(bg, owner, p.ID)
			Expect(gateway.StatusFor(err)).To(Equal(503))

			Expect(b.rt.lookupCount()).To(Equal(lookups))
			Expect(b.rt.applyCalls()).To(HaveLen(applies))
			Expect(stored()).To(Equal(state))
		},
		Entry("pending", gateway.ProposalPending),
		Entry("applied", gateway.ProposalApplied),
		Entry("executing", gateway.ProposalExecuting),
		Entry("outcome unknown", gateway.ProposalOutcomeUnknown),
	)

	DescribeTable("lets the host withdraw its own proposal when the per-user check cannot pass",
		func(down bool) {
			b := newBrokerFixture(ModeNamedUser)
			access := &addonAccess{refused: map[string]string{}}
			b.policy.opts.Access = access.check
			owner := named("owner")
			p, err := b.broker.Propose(bg, owner, b.request(b.create(owner), "op", "write", `{"rows":[1]}`))
			Expect(err).NotTo(HaveOccurred())
			access.refuse("owner", "fixture")
			access.setDown(down)
			gw := &gateway.Gateway{Proposals: b.broker.Gateway(), Revalidate: b.accounts.check}
			Expect(gw.WithdrawProposal(bg, named("other"), p.ID)).NotTo(Succeed())
			r, _ := b.broker.store.get(p.ID)
			Expect(r.State).To(Equal(gateway.ProposalPending))
			Expect(gw.WithdrawProposal(bg, owner, p.ID)).To(Succeed())
			r, _ = b.broker.store.get(p.ID)
			Expect(r.State).To(Equal(gateway.ProposalCancelled))
			Expect(b.rt.applyCalls()).To(BeEmpty())
		},
		Entry("refused", false),
		Entry("store error", true),
	)

	It("refuses to resolve a creation of a refused add-on before the add-on is asked anything", func() {
		c := newCreateRig(0)
		access := &addonAccess{refused: map[string]string{}}
		c.policy.opts.Access = access.check
		c.rt.failFirst = true
		p := c.propose("owner", "create-1", "Sales")
		_, err := c.broker.Confirm(bg, session("owner"), p.ID)
		Expect(err).To(HaveOccurred())

		access.refuse("owner", "fixture")
		_, unknown := c.broker.Resolve(bg, session("owner"), "nope", p.Digest, "gone")
		Expect(unknown).To(MatchError(ErrForbidden))
		view, err := c.broker.Resolve(bg, session("owner"), p.ID, p.Digest, "gone")
		Expect(err).To(Equal(unknown))
		Expect(view).To(Equal(Proposal{}))
		access.setDown(true)
		_, err = c.broker.Resolve(bg, session("owner"), p.ID, p.Digest, "gone")
		Expect(err).To(MatchError(gateway.ErrUnavailable))
		Expect(c.askedFor(p.ResourceID)).To(BeFalse())
		Expect(c.pendingIDs()).To(Equal([]string{p.ResourceID}))
	})
})

var _ = Describe("the shares of add-ons a user may not use", func() {
	bg := context.Background()
	var (
		f      *fixture
		access *addonAccess
		bob    contract.Actor
	)
	share := func(owner, addonID string) {
		o := named(owner)
		key, err := f.policy.Create(bg, o, addonID, func(context.Context, ResourceKey) error { return nil })
		Expect(err).NotTo(HaveOccurred())
		Expect(f.policy.SetGrant(bg, o, key, "bob", RoleViewer)).To(Succeed())
	}
	BeforeEach(func() {
		f = newFixture(ModeNamedUser)
		access = &addonAccess{refused: map[string]string{}}
		f.opts.Access = access.check
		f.policy = New(f.store, f.opts)
		bob = named("bob")
	})

	It("lists a grant on a refused add-on, by add-on, with the owners, and nothing else", func() {
		share("alice", "fixture")
		share("alice", "fixture")
		share("carol", "fixture")
		share("alice", "other")
		// Bob's own resource of the add-on is no share.
		_, err := f.policy.Create(bg, bob, "fixture", func(context.Context, ResourceKey) error { return nil })
		Expect(err).NotTo(HaveOccurred())
		got, err := f.policy.RefusedShares(bg, bob)
		Expect(err).NotTo(HaveOccurred())
		Expect(got).To(BeEmpty())
		access.refuse("bob", "fixture")
		got, err = f.policy.RefusedShares(bg, bob)
		Expect(err).NotTo(HaveOccurred())
		Expect(got).To(Equal([]RefusedShare{{AddonID: "fixture", Count: 3, Owners: []string{"alice", "carol"}}}))
		got, err = f.policy.RefusedShares(bg, named("alice"))
		Expect(err).NotTo(HaveOccurred())
		Expect(got).To(BeEmpty())
	})

	It("is unavailable when the access cannot be read", func() {
		share("alice", "fixture")
		access.setDown(true)
		got, err := f.policy.RefusedShares(bg, bob)
		Expect(err).To(MatchError(ErrUnavailable))
		Expect(got).To(BeEmpty())
	})
})
