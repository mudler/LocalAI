// SPDX-License-Identifier: MIT
package studio_test

import (
	"context"
	"errors"
	"sync/atomic"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/mudler/LocalAI/core/services/studio"
	"github.com/mudler/LocalAI/core/services/studio/egress"
	"github.com/mudler/LocalAI/core/services/studio/session"
	"github.com/mudler/LocalAI/core/services/studio/store"
	"github.com/mudler/LocalAI/core/services/studio/studiotest"
	"github.com/mudler/LocalAI/pkg/sandboxpolicy"
)

// slowStart is a harness whose start waits for the gate, as a start that
// builds the tools of many add-ons does.
type slowStart struct {
	*studiotest.GateHarness
	gate chan error
}

func (h slowStart) Start(ctx context.Context, env session.HarnessEnv) (session.HarnessSession, error) {
	select {
	case err := <-h.gate:
		if err != nil {
			return nil, err
		}
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	return h.GateHarness.Start(ctx, env)
}

var _ = Describe("a send while the harness starts", func() {
	ctx := context.Background()
	var (
		h    slowStart
		svc  *studio.Service
		id   string
		stop atomic.Bool
	)
	BeforeEach(func() {
		h = slowStart{studiotest.NewGateHarness(), make(chan error, 8)}
		st, err := store.NewJSON("")
		Expect(err).NotTo(HaveOccurred())
		svc = newServiceOn(st, h)
		id = create(svc, alice)
		stop.Store(false)
		// A spec that leaves a start waiting must not hold up the close.
		DeferCleanup(func() {
			for range cap(h.gate) {
				select {
				case h.gate <- nil:
				default:
				}
			}
		})
	})

	roles := func() (out []string) {
		es, err := svc.Messages(ctx, alice, id, 0, 0)
		Expect(err).NotTo(HaveOccurred())
		for _, e := range es {
			out = append(out, e.Role)
		}
		return out
	}

	It("returns once the message is stored and the turn claimed", func() {
		r := sent(svc, alice, id, "hi")
		Expect(r.Started).To(BeTrue())
		Expect(turn(svc, alice, id).Running).To(BeTrue())
		Expect(roles()).To(Equal([]string{session.RoleUser}))
		Expect(h.Starts()).To(Equal(0))
		h.gate <- nil
		h.Gate <- struct{}{}
		until("the turn to end", func() bool { return !turn(svc, alice, id).Running })
		Expect(turn(svc, alice, id).Last).To(Equal(store.TurnDone))
	})

	It("keeps a second message for the turn that starts", func() {
		sent(svc, alice, id, "hi")
		r := sent(svc, alice, id, "and this")
		Expect(r.Started).To(BeFalse())
		h.gate <- nil
		h.Gate <- struct{}{}
		until("the turn to end", func() bool { return !turn(svc, alice, id).Running })
		Expect(h.Delivered()).To(Equal([][]string{{"and this"}}))
		Expect(pendingTexts(svc, alice, id)).To(BeEmpty())
	})

	It("stops", func() {
		sent(svc, alice, id, "hi")
		Expect(svc.Stop(ctx, alice, id)).To(Succeed())
		until("the turn to end", func() bool { return !turn(svc, alice, id).Running })
		Expect(turn(svc, alice, id).Last).To(Equal(store.TurnStopped))
		Expect(h.Sent()).To(BeEmpty())
		Expect(roles()).To(ContainElement(session.RoleUser))
	})

	It("fails the turn when the harness does not start, and keeps the message", func() {
		events, cancel, err := svc.Events(ctx, alice, id)
		Expect(err).NotTo(HaveOccurred())
		defer cancel()
		sent(svc, alice, id, "hi")
		h.gate <- errors.New("the harness is broken")
		until("the turn to end", func() bool { return !turn(svc, alice, id).Running })
		Expect(turn(svc, alice, id).Last).To(Equal(store.TurnFailed))
		Expect(roles()).To(ContainElements(session.RoleUser, session.RoleFailure))
		Eventually(events, 20*time.Second).Should(Receive(HaveField("Kind", session.KindError)))
	})
})

var _ = Describe("a chat created with its sandbox profile and network", func() {
	ctx := context.Background()
	var r *profileRig
	BeforeEach(func() { r = newProfileRig(nil) })

	createWith := func(in studio.CreateInput) (session.ChatRecord, error) {
		in.Model = "m"
		return r.svc.Create(ctx, alice, in)
	}
	chats := func() int {
		list, err := r.svc.List(ctx, alice, 50)
		Expect(err).NotTo(HaveOccurred())
		return len(list)
	}

	It("stores them with the chat, before its first turn", func() {
		rec, err := createWith(studio.CreateInput{SandboxProfile: "media", Network: egress.PresetOff})
		Expect(err).NotTo(HaveOccurred())
		Expect(rec.Egress.Profile).To(Equal("media"))
		Expect(rec.Egress.Preset).To(Equal(egress.PresetOff))
		Expect(rec.Egress.ExplicitOff).To(BeTrue())
		r.run(alice, rec.ID)
		Expect(r.fa.lastOpts().Profile).To(Equal("media"))
	})

	It("refuses a profile the user may not use, and makes no chat", func() {
		r.setPolicy(sandboxpolicy.Policy{Access: map[string]sandboxpolicy.Access{"media": {Users: []string{"bob"}}}})
		_, err := createWith(studio.CreateInput{SandboxProfile: "media"})
		Expect(err).To(MatchError(studio.ErrSandboxProfileNotAllowed))
		Expect(chats()).To(Equal(0))
	})

	It("refuses a profile that does not exist, and makes no chat", func() {
		_, err := createWith(studio.CreateInput{SandboxProfile: "nope"})
		Expect(err).To(MatchError(studio.ErrSandboxProfileUnknown))
		Expect(chats()).To(Equal(0))
	})

	It("refuses what is not a preset or is above the limit, and makes no chat", func() {
		_, err := createWith(studio.CreateInput{Network: "wide"})
		Expect(err).To(MatchError(studio.ErrEgressPreset))
		// The limit of this rig is below All public sites.
		_, err = createWith(studio.CreateInput{Network: egress.PresetAll})
		Expect(err).To(MatchError(studio.ErrEgressAboveCeiling))
		Expect(chats()).To(Equal(0))
	})
})
