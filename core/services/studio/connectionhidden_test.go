// SPDX-License-Identifier: MIT
package studio_test

import (
	"context"
	"time"

	"github.com/mudler/LocalAI/core/services/addons/gateway"
	"github.com/mudler/LocalAI/core/services/studio"
	"github.com/mudler/LocalAI/core/services/studio/connectors"
	"github.com/mudler/LocalAI/core/services/studio/connsets"
	"github.com/mudler/LocalAI/core/services/studio/session"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

// A shared connection is hidden while its owner may not use the add-on. The
// hiding never hands the chat another account, never renames the other
// connections, and an access that cannot be read is unavailable, not a bad
// choice.
var _ = Describe("a shared connection hidden from a chat", func() {
	ctx := context.Background()
	const carol = "carol"
	var (
		r      *shareRig
		conns  *studio.Connectors
		shares *fakeShares
		gate   *personGate
		store  connectors.Store
	)
	BeforeEach(func() {
		r = newShareRig(sayOK)
		shares = newFakeShares()
		gate = &personGate{refused: map[string]bool{}, down: map[string]bool{}}
		store = connStore()
		var err error
		conns, err = studio.NewConnectors(r.svc, studio.ConnectorOptions{Store: store, Transport: trackerTransport{}, Shares: shares, Access: gate.check})
		Expect(err).NotTo(HaveOccurred())
		DeferCleanup(conns.Close)
		r.svc.SetConnectors(conns)
	})
	bind := func(user, name string) string {
		b, err := conns.CreateConnector(ctx, user, studio.ConnectorInput{Kind: "tracker", Name: name, Token: "token-" + user + name, Resources: []string{"acme/widgets"}})
		Expect(err).NotTo(HaveOccurred())
		return b.ID
	}
	chatWith := func(id string) session.ChatRecord {
		rec, err := r.svc.Create(ctx, bob, studio.CreateInput{Model: "m"})
		Expect(err).NotTo(HaveOccurred())
		Expect(r.svc.SetConnections(ctx, bob, rec.ID, "tracker", []string{id})).To(Succeed())
		rec, err = r.svc.Get(ctx, bob, rec.ID)
		Expect(err).NotTo(HaveOccurred())
		return rec
	}

	It("gives the chat no connection, never the person's own, when the chosen one is hidden", func() {
		home := bind(bob, "home")
		work := bind(alice, "work")
		shares.share(work, bob)
		rec := chatWith(work)
		set, err := conns.ConnectionsOf(ctx, bob, rec, "tracker")
		Expect(err).NotTo(HaveOccurred())
		Expect(set.IDs()).To(Equal([]string{work}))

		gate.set(alice, true, false)
		set, err = conns.ConnectionsOf(ctx, bob, rec, "tracker")
		Expect(err).NotTo(HaveOccurred())
		Expect(set.IDs()).To(BeEmpty(), "not %s, the person's own account", home)

		gate.set(alice, false, true)
		set, err = conns.ConnectionsOf(ctx, bob, rec, "tracker")
		Expect(err).To(MatchError(gateway.ErrUnavailable))
		Expect(set.IDs()).To(BeEmpty())
	})

	It("keeps the handles of the other connections", func() {
		work := bind(alice, "work")
		time.Sleep(2 * time.Millisecond) // created later: the second of the same name
		other := bind(carol, "work")
		shares.share(work, bob)
		shares.share(other, bob)
		handles := func() map[string]string {
			list, err := conns.Connections(ctx, bob, "tracker")
			Expect(err).NotTo(HaveOccurred())
			out := map[string]string{}
			for _, x := range list {
				out[x.ID] = x.Handle
			}
			return out
		}
		Expect(handles()).To(Equal(map[string]string{work: "work", other: "work-2"}))
		gate.set(alice, true, false)
		Expect(handles()).To(Equal(map[string]string{other: "work-2"}))
	})

	It("is unavailable, not a bad choice, while the access cannot be read", func() {
		work := bind(alice, "work")
		shares.share(work, bob)
		rec, err := r.svc.Create(ctx, bob, studio.CreateInput{Model: "m"})
		Expect(err).NotTo(HaveOccurred())

		gate.set(alice, false, true)
		err = r.svc.SetConnections(ctx, bob, rec.ID, "tracker", []string{work})
		Expect(err).To(MatchError(gateway.ErrUnavailable))
		Expect(err).NotTo(MatchError(studio.ErrBadConnection))
		_, _, err = r.svc.DraftAddons(ctx, bob, "m", "", studio.Switches{Connections: connsets.Sets{"tracker": {work}}})
		Expect(err).To(MatchError(gateway.ErrUnavailable), "the draft does not drop the choice")

		gate.set(alice, true, false)
		Expect(r.svc.SetConnections(ctx, bob, rec.ID, "tracker", []string{work})).To(MatchError(studio.ErrBadConnection))
		_, _, err = r.svc.DraftAddons(ctx, bob, "m", "", studio.Switches{Connections: connsets.Sets{"tracker": {work}}})
		Expect(err).NotTo(HaveOccurred(), "a refused choice is dropped like a deleted one")
	})
})
