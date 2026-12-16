// SPDX-License-Identifier: MIT
package studio_test

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"time"

	"github.com/mudler/LocalAI/addons/telegram/transport"
	"github.com/mudler/LocalAI/core/services/addons/gateway"
	"github.com/mudler/LocalAI/core/services/studio"
	"github.com/mudler/LocalAI/core/services/studio/connectors"
	"github.com/mudler/LocalAI/pkg/addons/contract"
	"github.com/mudler/LocalAI/tests/studiobot"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

// addonGate scripts the per-user add-on check of a connector manager.
type addonGate struct {
	mu            sync.Mutex
	refused, down bool
	// noFeature refuses as for an account without the add-ons feature.
	noFeature bool
	asked     atomic.Int64
}

func (g *addonGate) set(refused, down bool) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.refused, g.down = refused, down
}

// check refuses every principal, so a spec also proves who is never asked.
func (g *addonGate) check(context.Context, string, string) error {
	g.asked.Add(1)
	g.mu.Lock()
	defer g.mu.Unlock()
	switch {
	case g.down:
		return errors.New("the permission store is down")
	case g.noFeature:
		return connectors.ErrNoAddonsFeature
	case g.refused:
		return connectors.ErrForbidden
	}
	return nil
}

// pollCounter counts the polls that the manager asks of its add-on.
type pollCounter struct {
	studio.ConnectorTransport
	polls *atomic.Int64
}

func (p pollCounter) Call(ctx context.Context, s studio.ConnectorCallScope, req contract.ConnectorRequest) (contract.ConnectorResponse, error) {
	if req.Op == contract.ConnectorOpPoll {
		p.polls.Add(1)
	}
	return p.ConnectorTransport.Call(ctx, s, req)
}

var _ = Describe("connectors and the add-ons a user may use", func() {
	ctx := context.Background()
	var (
		r     *connRig
		b     connectors.Binding
		gate  *addonGate
		polls *atomic.Int64
		// verified counts the token checks that reach for the platform.
		verified atomic.Int64
	)
	BeforeEach(func() {
		gate, polls = &addonGate{}, &atomic.Int64{}
		bot := newScriptedBot()
		r = newConnRigOpts(newShared(), connStore(), studiobot.NewBotTransport(&transport.API{BaseURL: bot.srv.URL, Client: bot.srv.Client()}), connSay("never"), nil, func(o *studio.ConnectorOptions) {
			o.Access = gate.check
			o.VerifyToken = func(context.Context, connectors.Binding, string) error {
				verified.Add(1)
				return nil
			}
			o.Transport = pollCounter{o.Transport, polls}
		})
		r.bot = bot
		b = r.bind(studio.ConnectorInput{Allow: []string{"11"}})
		Eventually(polls.Load, "5s").Should(BeNumerically(">", 0))
	})
	scopes := func() []studio.ConnectorCallScope {
		verify := studio.BindingConnectorScope(b)
		verify.Purpose = studio.ConnectorPurposeVerifyToken
		fresh := verify
		fresh.BindingID = ""
		return []studio.ConnectorCallScope{studio.BindingConnectorScope(b), verify, fresh}
	}
	authorize := func(s studio.ConnectorCallScope) error {
		_, err := r.conns.AuthorizeConnector(ctx, s, contract.ConnectorRequest{Op: contract.ConnectorOpMe, Kind: b.Kind, Token: botToken})
		return err
	}
	input := func() studio.ConnectorInput {
		return studio.ConnectorInput{Kind: b.Kind, Name: "Second", Token: botToken, AgentID: b.AgentID, ConfirmDuplicate: studio.DuplicateConfirmation}
	}
	stored := func() connectors.Binding {
		got, err := r.store.GetBinding(ctx, b.ID)
		Expect(err).NotTo(HaveOccurred())
		return got
	}
	ingest := func() error {
		return r.conns.Ingest(ctx, b.AddonID, contract.ConnectorInbound{BindingID: b.ID, ConnectorMessage: contract.ConnectorMessage{Chat: "11", Direct: true, SenderID: "11", Text: "hi"}})
	}
	untouched := func() {
		chats, err := r.svc.List(ctx, alice, 20)
		Expect(err).NotTo(HaveOccurred())
		Expect(chats).To(BeEmpty())
		senders, err := r.store.Senders(ctx, b.ID, 0)
		Expect(err).NotTo(HaveOccurred())
		Expect(senders).To(BeEmpty())
	}

	It("refuses both purposes of a call and every way to make or start a binding", func() {
		gate.set(true, false)
		for _, s := range scopes() {
			Expect(authorize(s)).To(MatchError(connectors.ErrForbidden), s.Purpose)
		}
		_, unknown := r.conns.CreateConnector(ctx, alice, studio.ConnectorInput{Kind: "nosuch", Token: botToken})
		_, err := r.conns.CreateConnector(ctx, alice, input())
		Expect(err).To(MatchError(connectors.ErrInvalid))
		Expect(unknown).To(MatchError(connectors.ErrInvalid))
		Expect(err.Error()).To(ContainSubstring("no installed add-on serves the kind"))
		_, err = r.conns.SetConnectorEnabled(ctx, alice, b.ID, true)
		Expect(err).To(MatchError(connectors.ErrForbidden))
		_, err = r.conns.UpdateConnector(ctx, alice, b.ID, input())
		Expect(err).To(MatchError(connectors.ErrForbidden))
		Expect(stored().Name).To(Equal(b.Name))
		all, err := r.store.ListBindings(ctx, alice)
		Expect(err).NotTo(HaveOccurred())
		Expect(all).To(HaveLen(1))
		// Switching off and removing stay possible.
		_, err = r.conns.SetConnectorEnabled(ctx, alice, b.ID, false)
		Expect(err).NotTo(HaveOccurred())
		Expect(r.conns.DeleteConnector(ctx, alice, b.ID)).To(Succeed())
	})

	It("asks before a new token is checked with the platform", func() {
		n := verified.Load()
		for _, down := range []bool{false, true} {
			gate.set(!down, down)
			_, err := r.conns.UpdateConnector(ctx, alice, b.ID, input())
			Expect(err).To(HaveOccurred())
		}
		Expect(verified.Load()).To(Equal(n))
	})

	It("lets an update that only switches off through, and no other change", func() {
		off := studio.ConnectorInput{Name: b.Name, AgentID: b.AgentID, Allow: b.Allow, Reply: b.Reply, Enabled: false}
		for _, down := range []bool{false, true} {
			gate.set(false, false)
			_, err := r.conns.SetConnectorEnabled(ctx, alice, b.ID, true)
			Expect(err).NotTo(HaveOccurred())
			gate.set(!down, down)
			for name, change := range map[string]func(*studio.ConnectorInput){
				"name":    func(in *studio.ConnectorInput) { in.Name = "Renamed" },
				"allow":   func(in *studio.ConnectorInput) { in.Allow = []string{"11", "12"} },
				"token":   func(in *studio.ConnectorInput) { in.Token = botToken },
				"stay on": func(in *studio.ConnectorInput) { in.Enabled = true },
			} {
				in := off
				change(&in)
				_, err := r.conns.UpdateConnector(ctx, alice, b.ID, in)
				Expect(err).To(HaveOccurred(), name)
				Expect(stored().Enabled).To(BeTrue(), name)
			}
			_, err = r.conns.UpdateConnector(ctx, alice, b.ID, off)
			Expect(err).NotTo(HaveOccurred())
			Expect(stored().Enabled).To(BeFalse())
			Expect(stored().Name).To(Equal(b.Name))
		}
	})

	It("refuses an inbound message and starts no turn", func() {
		gate.set(true, false)
		Expect(ingest()).To(MatchError(connectors.ErrForbidden))
		untouched()
	})

	It("stops calling the add-on from the poll loop, and reads the check on every call", func() {
		for _, down := range []bool{false, true} {
			gate.set(!down, down)
			// A poll already past the check may still be on its way.
			Consistently(func() int64 {
				n := polls.Load()
				time.Sleep(100 * time.Millisecond)
				return polls.Load() - n
			}, "300ms").Should(BeNumerically("<=", 1))
			n := polls.Load()
			Consistently(polls.Load, "200ms").Should(Equal(n))
			Expect(stored().Enabled).To(BeTrue())
			gate.set(false, false)
			Eventually(polls.Load, "5s").Should(BeNumerically(">", n))
		}
		Expect(authorize(scopes()[0])).To(Succeed())
	})

	It("waits longer and longer between the polls while the check cannot tell", func() {
		gate.set(false, true)
		n := gate.asked.Load()
		// From 10ms: about 7 checks in this time when the wait doubles, about
		// 60 when it does not.
		time.Sleep(700 * time.Millisecond)
		Expect(gate.asked.Load() - n).To(BeNumerically("<=", 12))
	})

	It("answers an outage, not a refusal, when the check cannot tell", func() {
		gate.set(false, true)
		outage := func(err error) {
			GinkgoHelper()
			Expect(err).To(MatchError(gateway.ErrUnavailable))
			Expect(errors.Is(err, connectors.ErrForbidden)).To(BeFalse())
		}
		for _, s := range scopes() {
			outage(authorize(s))
		}
		outage(ingest())
		_, err := r.conns.CreateConnector(ctx, alice, input())
		outage(err)
		_, err = r.conns.SetConnectorEnabled(ctx, alice, b.ID, true)
		outage(err)
		_, err = r.conns.UpdateConnector(ctx, alice, b.ID, input())
		outage(err)
		_, err = r.conns.ConnectorKinds(ctx, alice)
		outage(err)
		untouched()
		Expect(stored().Enabled).To(BeTrue())
	})

	It("leaves the refused add-on out of the kinds and shows its bindings as not installed", func() {
		kinds, err := r.conns.ConnectorKinds(ctx, alice)
		Expect(err).NotTo(HaveOccurred())
		Expect(kinds).NotTo(BeEmpty())
		gate.set(true, false)
		got, err := r.conns.ConnectorKinds(ctx, alice)
		Expect(err).NotTo(HaveOccurred())
		Expect(got).To(BeEmpty())
		view, err := r.conns.GetConnector(ctx, alice, b.ID)
		Expect(err).NotTo(HaveOccurred())
		Expect(view.Active).To(BeFalse())
		Expect(view.Reason).To(Equal("install the " + b.AddonID + " add-on"))
		// The anonymous principal is never asked.
		for _, user := range []string{"", studio.AnonymousPrincipal} {
			got, err = r.conns.ConnectorKinds(ctx, user)
			Expect(err).NotTo(HaveOccurred())
			Expect(got).To(Equal(kinds))
		}
	})

	It("tells an account that may use no add-on so, and not to install the add-on", func() {
		gate.mu.Lock()
		gate.noFeature = true
		gate.mu.Unlock()
		view, err := r.conns.GetConnector(ctx, alice, b.ID)
		Expect(err).NotTo(HaveOccurred())
		Expect(view.Active).To(BeFalse())
		Expect(view.Reason).To(Equal(studio.ReasonNoAddonsFeature))
		Expect(view.Reason).NotTo(ContainSubstring(b.AddonID))
		list, err := r.conns.ListConnectors(ctx, alice)
		Expect(err).NotTo(HaveOccurred())
		Expect(list).To(HaveLen(1))
		Expect(list[0].Reason).To(Equal(studio.ReasonNoAddonsFeature))
		// Every other answer stays the bare refusal of an unknown add-on.
		_, err = r.conns.UpdateConnector(ctx, alice, b.ID, input())
		Expect(err).To(And(MatchError(connectors.ErrForbidden), Not(MatchError(connectors.ErrNoAddonsFeature))))
		_, err = r.conns.SetConnectorEnabled(ctx, alice, b.ID, true)
		Expect(err).To(And(MatchError(connectors.ErrForbidden), Not(MatchError(connectors.ErrNoAddonsFeature))))
	})
})
