// SPDX-License-Identifier: MIT
package studio_test

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"sync"
	"time"

	"github.com/mudler/LocalAI/addons/telegram/transport"
	"github.com/mudler/LocalAI/core/services/addons/gateway"
	"github.com/mudler/LocalAI/core/services/addons/policy"
	"github.com/mudler/LocalAI/core/services/studio"
	"github.com/mudler/LocalAI/core/services/studio/agents"
	"github.com/mudler/LocalAI/core/services/studio/connectors"
	"github.com/mudler/LocalAI/core/services/studio/connsets"
	"github.com/mudler/LocalAI/core/services/studio/session"
	"github.com/mudler/LocalAI/tests/studiobot"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

// brokenStore fails the reads of the bindings and logins it names, as a store
// that cannot be read for them.
type brokenStore struct {
	connectors.Store
	mu      sync.Mutex
	binding map[string]bool
	grant   map[string]bool
}

func newBrokenStore() *brokenStore {
	return &brokenStore{Store: connStore(), binding: map[string]bool{}, grant: map[string]bool{}}
}

func (s *brokenStore) GetBinding(ctx context.Context, id string) (connectors.Binding, error) {
	s.mu.Lock()
	broken := s.binding[id]
	s.mu.Unlock()
	if broken {
		return connectors.Binding{}, errors.New("the binding store is down")
	}
	return s.Store.GetBinding(ctx, id)
}

func (s *brokenStore) GetGrant(ctx context.Context, id string) (connectors.Grant, error) {
	s.mu.Lock()
	broken := s.grant[id]
	s.mu.Unlock()
	if broken {
		return connectors.Grant{}, errors.New("the grant store is down")
	}
	return s.Store.GetGrant(ctx, id)
}

func (s *brokenStore) breakBinding(id string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.binding[id] = true
}

func (s *brokenStore) breakGrant(id string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.grant[id] = true
}

// The invariant: a connection the person chose that cannot be resolved, for
// any reason, never leads to a different account. The rule that names it
// ends there, with what is left of its set, nothing, or unavailable.
var _ = Describe("a chosen connection that cannot be resolved", func() {
	ctx := context.Background()
	var (
		r      *shareRig
		conns  *studio.Connectors
		shares *fakeShares
		gate   *personGate
		store  *brokenStore
		home   string
		work   string
	)
	BeforeEach(func() {
		r = newShareRig(sayOK)
		shares = newFakeShares()
		gate = &personGate{refused: map[string]bool{}, down: map[string]bool{}}
		store = newBrokenStore()
		var err error
		conns, err = studio.NewConnectors(r.svc, studio.ConnectorOptions{Store: store, Transport: trackerTransport{}, Shares: shares, Access: gate.check})
		Expect(err).NotTo(HaveOccurred())
		DeferCleanup(conns.Close)
		r.svc.SetConnectors(conns)
		bind := func(user, name string) string {
			b, err := conns.CreateConnector(ctx, user, studio.ConnectorInput{Kind: "tracker", Name: name, Token: "token-" + user + name, Resources: []string{"acme/widgets"}})
			Expect(err).NotTo(HaveOccurred())
			return b.ID
		}
		home = bind(bob, "home")
		work = bind(alice, "work")
		shares.share(work, bob)
	})
	chosen := func() session.ChatRecord {
		rec, err := r.svc.Create(ctx, bob, studio.CreateInput{Model: "m"})
		Expect(err).NotTo(HaveOccurred())
		Expect(r.svc.SetConnections(ctx, bob, rec.ID, "tracker", []string{work})).To(Succeed())
		rec, err = r.svc.Get(ctx, bob, rec.ID)
		Expect(err).NotTo(HaveOccurred())
		return rec
	}

	DescribeTable("never gives the person's own account in its place",
		func(lose func(), unavailable bool) {
			rec := chosen()
			set, err := conns.ConnectionsOf(ctx, bob, rec, "tracker")
			Expect(err).NotTo(HaveOccurred())
			Expect(set.IDs()).To(Equal([]string{work}))
			lose()
			set, err = conns.ConnectionsOf(ctx, bob, rec, "tracker")
			Expect(set.IDs()).NotTo(ContainElement(home))
			Expect(set.IDs()).To(BeEmpty())
			if unavailable {
				Expect(err).To(MatchError(gateway.ErrUnavailable))
			} else {
				Expect(err).NotTo(HaveOccurred())
			}
		},
		Entry("the owner is refused the add-on", func() { gate.set(alice, true, false) }, false),
		Entry("the owner's access cannot be read", func() { gate.set(alice, false, true) }, true),
		Entry("the shares cannot be read", func() { shares.down = true }, true),
		Entry("the binding cannot be read", func() { store.breakBinding(work) }, true),
		Entry("the share ended", func() { shares.revoke(work, bob) }, false),
		Entry("the binding was deleted", func() { Expect(store.DeleteBinding(ctx, work)).To(Succeed()) }, false),
	)

	It("lets the person's own connection stand when only a shared agent named the hidden one", func() {
		r.share(agents.Agent{ID: "ag1", Name: "Tracker", Connections: connsets.Sets{"tracker": {work}}}, bob, policy.RoleUse)
		rec, err := r.svc.Create(ctx, bob, studio.CreateInput{Model: "m", AgentID: "ag1"})
		Expect(err).NotTo(HaveOccurred())
		gate.set(alice, true, false)
		set, err := conns.ConnectionsOf(ctx, bob, rec, "tracker")
		Expect(err).NotTo(HaveOccurred())
		Expect(set.IDs()).To(Equal([]string{home}), "the agent's set does not apply next to an own connection")
		Expect(set.By).To(Equal(studio.ConnectionOnly))
	})

	It("lists the rest when the login of a refused shared connection cannot be read", func() {
		b, err := store.GetBinding(ctx, work)
		Expect(err).NotTo(HaveOccurred())
		b.AuthKind, b.Token = connectors.AuthOAuth2, nil
		Expect(store.PutBinding(ctx, b)).To(Succeed())
		store.breakGrant(work)
		gate.set(alice, true, false)
		list, err := conns.Connections(ctx, bob, "tracker")
		Expect(err).NotTo(HaveOccurred())
		Expect(list).To(HaveLen(1))
		Expect(list[0].ID).To(Equal(home))
	})
})

// The draft of a new chat resolves the choice the same way.
var _ = Describe("a draft whose chosen connection is refused", func() {
	ctx := context.Background()
	It("shows none selected, never the person's own", func() {
		sh := newShared()
		schema := json.RawMessage(`{"type":"object","properties":{"item":{"type":"string"}},"required":["item"]}`)
		sh.addons.tools[bob] = append(sh.addons.tools[bob], studio.AddonTool{Name: "addon__tracker__read", AddonID: "tracker", Description: "reads", Schema: schema, Credentialed: true})
		shares := newFakeShares()
		gate := &personGate{refused: map[string]bool{}, down: map[string]bool{}}
		bot := newScriptedBot()
		tr := studiobot.NewBotTransport(&transport.API{BaseURL: bot.srv.URL, Client: bot.srv.Client()})
		r := newConnRigOpts(sh, connStore(), tr, connSay("never"), nil, func(o *studio.ConnectorOptions) { o.Shares, o.Access = shares, gate.check })
		r.bot = bot
		put := func(id, owner, name string) {
			sh.clock.Advance(time.Minute)
			Expect(r.store.PutBinding(ctx, connectors.Binding{ID: id, Owner: owner, Kind: "tracker", AddonID: "tracker", Name: name, Token: []byte("sealed"), Created: sh.clock.Now()})).To(Succeed())
		}
		put("home", bob, "home")
		put("work", alice, "work")
		shares.share("work", bob)
		enabled := func() []string {
			list, _, err := r.svc.DraftAddons(ctx, bob, "m", "", studio.Switches{Connections: connsets.Sets{"tracker": {"work"}}})
			Expect(err).NotTo(HaveOccurred())
			i := slices.IndexFunc(list, func(x studio.AddonInfo) bool { return x.ID == "tracker" })
			Expect(i).NotTo(Equal(-1))
			return list[i].Enabled.IDs()
		}
		Expect(enabled()).To(Equal([]string{"work"}))
		gate.set(alice, true, false)
		Expect(enabled()).To(BeEmpty())
	})
})
