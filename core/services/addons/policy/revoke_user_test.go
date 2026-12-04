// SPDX-License-Identifier: MIT
package policy

import (
	"context"
	"time"

	"github.com/mudler/LocalAI/pkg/addons/contract"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

var _ = Describe("CancelUser, the revocation of a user's add-on", func() {
	bg := context.Background()
	var (
		f      *fixture
		access *addonAccess
		owner  contract.Actor
		bob    contract.Actor
		carol  contract.Actor
		key    ResourceKey
	)
	BeforeEach(func() {
		f = newFixture(ModeNamedUser)
		access = &addonAccess{refused: map[string]string{}}
		f.opts.Access = access.check
		f.opts.DrainTimeout = 2 * time.Second
		f.policy = New(f.store, f.opts)
		owner, bob, carol = named("owner"), named("bob"), named("carol")
		key = f.create(owner)
		Expect(f.policy.SetGrant(bg, owner, key, "bob", RoleEditor)).To(Succeed())
		Expect(f.policy.SetGrant(bg, owner, key, "carol", RoleEditor)).To(Succeed())
	})

	// blocked starts run on its own goroutine and waits until it runs. The run
	// blocks until its context ends and reports the error the admission gave.
	blocked := func(admit func(run func(context.Context) error) error) (<-chan error, <-chan struct{}) {
		started, out := make(chan struct{}), make(chan error, 1)
		go func() {
			out <- admit(func(ctx context.Context) error {
				close(started)
				<-ctx.Done()
				return ctx.Err()
			})
		}()
		Eventually(started).Should(BeClosed())
		return out, started
	}

	It("cancels the user's blocked add-on and resource runs and waits for them, and leaves another user's", func() {
		bobAddon, _ := blocked(func(run func(context.Context) error) error { return f.policy.AdmitAddon(bg, bob, "fixture", run) })
		bobRead, _ := blocked(func(run func(context.Context) error) error { return f.policy.Admit(bg, bob, key, ActionRead, run) })
		carolAddon, _ := blocked(func(run func(context.Context) error) error { return f.policy.AdmitAddon(bg, carol, "fixture", run) })
		carolRead, _ := blocked(func(run func(context.Context) error) error { return f.policy.Admit(bg, carol, key, ActionRead, run) })
		bobOther, _ := blocked(func(run func(context.Context) error) error { return f.policy.AdmitAddon(bg, bob, "other", run) })

		access.refuse("bob", "fixture")
		Expect(f.policy.CancelUser(bg, "bob", "fixture")).To(Succeed())
		// CancelUser returned, so both runs of bob have ended.
		Expect(bobAddon).To(HaveLen(1))
		Expect(bobRead).To(HaveLen(1))
		Expect(<-bobAddon).To(MatchError(context.Canceled))
		Expect(<-bobRead).To(MatchError(context.Canceled))
		Consistently(carolAddon, "100ms").ShouldNot(Receive())
		Consistently(carolRead).ShouldNot(Receive())
		Consistently(bobOther).ShouldNot(Receive())
	})

	It("refuses an add-on run that registered while the refusal was saved", func() {
		// The check answers yes once and is then changed: the run is listed
		// before it asks, so the revocation that follows the save finds it.
		release := make(chan struct{})
		inCheck := make(chan struct{})
		f.opts.Access = func(ctx context.Context, a contract.Actor, id string) error {
			if a.UserID == "bob" {
				close(inCheck)
				<-release
			}
			return nil
		}
		f.policy = New(f.store, f.opts)
		ran := make(chan struct{}, 1)
		out := make(chan error, 1)
		go func() {
			out <- f.policy.AdmitAddon(bg, bob, "fixture", func(context.Context) error { ran <- struct{}{}; return nil })
		}()
		Eventually(inCheck).Should(BeClosed())
		done := make(chan error, 1)
		go func() { done <- f.policy.CancelUser(bg, "bob", "fixture") }()
		Consistently(done, "50ms").ShouldNot(Receive())
		close(release)
		Eventually(done).Should(Receive(BeNil()))
		Expect(<-out).To(MatchError(ErrForbidden))
		Expect(ran).To(BeEmpty())
	})

	It("reports a drain that does not end in the bound", func() {
		f.opts.DrainTimeout = 50 * time.Millisecond
		f.policy = New(f.store, f.opts)
		stop := make(chan struct{})
		defer close(stop)
		started := make(chan struct{})
		go func() {
			_ = f.policy.AdmitAddon(bg, bob, "fixture", func(context.Context) error { close(started); <-stop; return nil })
		}()
		Eventually(started).Should(BeClosed())
		Expect(f.policy.CancelUser(bg, "bob", "fixture")).To(MatchError(ErrDrainPending))
	})

	It("refuses an empty user or add-on", func() {
		Expect(f.policy.CancelUser(bg, "", "fixture")).To(MatchError(ErrForbidden))
		Expect(f.policy.CancelUser(bg, "bob", "")).To(MatchError(ErrForbidden))
	})
})
