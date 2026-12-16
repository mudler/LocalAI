// SPDX-License-Identifier: MIT
package studio_test

import (
	"context"
	"errors"
	"log/slog"
	"sync"

	"github.com/mudler/LocalAI/core/services/addons/gateway"
	"github.com/mudler/LocalAI/core/services/studio"
	"github.com/mudler/LocalAI/core/services/studio/connectors"
	"github.com/mudler/LocalAI/core/services/studio/connsets"
	"github.com/mudler/LocalAI/core/services/studio/session"
	"github.com/mudler/LocalAI/pkg/addons/contract"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

// personGate is a per-user add-on check that refuses, or cannot answer for,
// the people a spec names.
type personGate struct {
	mu      sync.Mutex
	refused map[string]bool
	down    map[string]bool
}

func (g *personGate) check(_ context.Context, user, _ string) error {
	g.mu.Lock()
	defer g.mu.Unlock()
	switch {
	case g.down[user]:
		return errors.New("the permission store is down")
	case g.refused[user]:
		return connectors.ErrForbidden
	}
	return nil
}

func (g *personGate) set(user string, refused, down bool) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.refused[user], g.down[user] = refused, down
}

var _ = Describe("a shared connection whose owner lost the add-on", func() {
	ctx := context.Background()
	const bob = "bob"
	var (
		r     *oauthRig
		conns *studio.Connectors
		b     connectors.Binding
		gate  *personGate
	)
	BeforeEach(func() {
		r = newOAuthRig(connStore())
		shares := newFakeShares()
		gate = &personGate{refused: map[string]bool{}, down: map[string]bool{}}
		c, err := studio.NewConnectors(r.svc, studio.ConnectorOptions{
			Store: r.st, Transport: r.tr, Clock: r.sh.clock.Now, InstanceID: "front-shared", TokenClient: r.srv.Client(), Shares: shares, Access: gate.check,
			OAuthDescriptor: func(context.Context, string) (contract.OAuthDescriptor, error) {
				r.dmu.Lock()
				defer r.dmu.Unlock()
				return r.desc, nil
			},
			Logger: slog.New(slog.NewTextHandler(r.logs, &slog.HandlerOptions{Level: slog.LevelDebug})),
		})
		Expect(err).NotTo(HaveOccurred())
		DeferCleanup(c.Close)
		r.tr.conns = c
		conns, r.conns = c, c
		b = r.connect()
		shares.share(b.ID, bob)
	})
	use := func() error {
		_, err := conns.CredentialFor(ctx, bob, oauthAddon, b.ID, "acme/widgets")
		return err
	}
	renew := func() error {
		_, err := conns.RenewCredential(ctx, bob, oauthAddon, b.ID, "acme/widgets", r.grant(b.ID).Version, false)
		return err
	}

	It("lends the owner's login to nobody, as for a binding that does not exist", func() {
		Expect(use()).To(Succeed())
		tokens := r.srv.Tokens.Load()
		gate.set(alice, true, false)
		Expect(use()).To(MatchError(connectors.ErrNoCredential))
		Expect(renew()).To(MatchError(connectors.ErrNoCredential))
		Expect(r.srv.Tokens.Load()).To(Equal(tokens), "the login is not renewed")
		gate.set(alice, false, false)
		Expect(use()).To(Succeed())
	})

	It("is unavailable, never usable, when the owner's access cannot be read", func() {
		gate.set(alice, false, true)
		for _, call := range []func() error{use, renew} {
			err := call()
			Expect(err).To(MatchError(gateway.ErrUnavailable))
			Expect(err).NotTo(MatchError(connectors.ErrNoCredential))
		}
	})

	listed := func() []string {
		list, err := conns.Connections(ctx, bob, oauthAddon)
		Expect(err).NotTo(HaveOccurred())
		var ids []string
		for _, x := range list {
			ids = append(ids, x.ID)
		}
		return ids
	}
	sharedViews := func() []string {
		views, err := conns.SharedConnectors(ctx, bob)
		Expect(err).NotTo(HaveOccurred())
		var ids []string
		for _, v := range views {
			ids = append(ids, v.ID)
		}
		return ids
	}
	picked := func() ([]string, error) {
		rec := session.ChatRecord{ID: "c1", Principal: bob, Connections: connsets.Sets{oauthAddon: {b.ID}}}
		set, err := conns.ConnectionsOf(ctx, bob, rec, oauthAddon)
		return set.IDs(), err
	}

	It("is not listed for the people it is shared with, refused or unreadable", func() {
		Expect(listed()).To(ConsistOf(b.ID))
		Expect(sharedViews()).To(ConsistOf(b.ID))
		ids, err := picked()
		Expect(err).NotTo(HaveOccurred())
		Expect(ids).To(ConsistOf(b.ID))
		for _, down := range []bool{false, true} {
			gate.set(alice, !down, down)
			Expect(listed()).To(BeEmpty(), "down=%v", down)
			Expect(sharedViews()).To(BeEmpty(), "down=%v", down)
			ids, err := picked()
			Expect(ids).To(BeEmpty(), "down=%v", down)
			if down {
				Expect(err).To(MatchError(gateway.ErrUnavailable))
			} else {
				Expect(err).NotTo(HaveOccurred())
			}
		}
		gate.set(alice, false, false)
		Expect(listed()).To(ConsistOf(b.ID))
	})
})
