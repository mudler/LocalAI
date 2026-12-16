// SPDX-License-Identifier: MIT
package studio_test

import (
	"context"
	"sync"
	"time"

	"github.com/mudler/LocalAI/addons/telegram/transport"
	"github.com/mudler/LocalAI/core/services/notify"
	"github.com/mudler/LocalAI/core/services/studio"
	"github.com/mudler/LocalAI/core/services/studio/connectors"
	"github.com/mudler/LocalAI/tests/studiobot"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

var _ = Describe("DisableFor, the switch-off of a user's bindings of an add-on", func() {
	ctx := context.Background()
	const bob = "bob"
	var (
		r       *connRig
		shares  *fakeShares
		own     connectors.Binding
		shared  connectors.Binding
		other   connectors.Binding
		ofBob   connectors.Binding
		stopped connectors.Binding
	)
	BeforeEach(func() {
		shares = newFakeShares()
		bot := newScriptedBot()
		tr := studiobot.NewBotTransport(&transport.API{BaseURL: bot.srv.URL, Client: bot.srv.Client()})
		r = newConnRigOpts(newShared(), connStore(), tr, connSay("never"), nil, func(o *studio.ConnectorOptions) { o.Shares = shares })
		r.bot = bot
		// One binding made the usual way is the template of the others, and
		// is then switched off so that nothing polls the bot. The copies hold
		// credentials only, so no poll loop runs for them either: several
		// loops on one bot token would switch each other off.
		tpl := r.bind(studio.ConnectorInput{Name: "Template", Allow: []string{"11"}})
		_ = copyBinding(r, tpl, tpl.ID, alice, func(b *connectors.Binding) { b.Enabled = false })
		quiet := func(edit func(*connectors.Binding)) func(*connectors.Binding) {
			return func(b *connectors.Binding) {
				b.AgentID, b.Enabled = "", true
				if edit != nil {
					edit(b)
				}
			}
		}
		own = copyBinding(r, tpl, "b-own", alice, quiet(func(b *connectors.Binding) { b.Name = "Own bot" }))
		shared = copyBinding(r, tpl, "b-shared", alice, quiet(func(b *connectors.Binding) { b.Name = "Team bot" }))
		shares.share(shared.ID, bob)
		// The same kind served by another add-on, and a binding of bob of the
		// add-on: neither is alice's binding of it.
		other = copyBinding(r, tpl, "b-other", alice, quiet(func(b *connectors.Binding) { b.AddonID = "other" }))
		ofBob = copyBinding(r, tpl, "b-bob", bob, quiet(nil))
		// A binding alice switched off herself gets no second notice.
		stopped = copyBinding(r, tpl, "b-stopped", alice, quiet(func(b *connectors.Binding) { b.Enabled = false }))
	})
	enabled := func(id string) bool {
		got, err := r.store.GetBinding(ctx, id)
		Expect(err).NotTo(HaveOccurred())
		return got.Enabled
	}
	inbox := func(user string) []notify.Notification {
		ns, err := r.inbox.List(ctx, user, false, 0)
		Expect(err).NotTo(HaveOccurred())
		return ns
	}

	It("switches off the user's bindings of the add-on, the shared ones too, and tells the user", func() {
		Expect(r.conns.DisableFor(ctx, alice, own.AddonID)).To(Succeed())
		Expect(enabled(own.ID)).To(BeFalse())
		Expect(enabled(shared.ID)).To(BeFalse(), "a shared binding would lend the account of a user who lost the add-on")
		Expect(enabled(other.ID)).To(BeTrue())
		Expect(enabled(ofBob.ID)).To(BeTrue())
		Expect(enabled(stopped.ID)).To(BeFalse())
		notes := inbox(alice)
		Expect(notes).To(HaveLen(2))
		for _, n := range notes {
			Expect(n.Title).To(SatisfyAny(Equal("Own bot was switched off"), Equal("Team bot was switched off")))
			Expect(n.Body).To(Equal("The connector was switched off because your access to this add-on was removed."))
		}
		Expect(inbox(bob)).To(BeEmpty())
	})

	It("keeps a binding off when it runs again, and an empty user or add-on changes nothing", func() {
		Expect(r.conns.DisableFor(ctx, "", own.AddonID)).NotTo(Succeed())
		Expect(r.conns.DisableFor(ctx, alice, "")).NotTo(Succeed())
		Expect(enabled(own.ID)).To(BeTrue())
		Expect(r.conns.DisableFor(ctx, alice, own.AddonID)).To(Succeed())
		Expect(r.conns.DisableFor(ctx, alice, own.AddonID)).To(Succeed())
		Expect(inbox(alice)).To(HaveLen(2), "a binding that is off already is not switched off again")
	})
})

var _ = Describe("a binding switched on while its owner loses the add-on", func() {
	ctx := context.Background()
	var (
		r       *connRig
		b       connectors.Binding
		refused bool
		mu      sync.Mutex
		held    chan struct{}
		release chan struct{}
	)
	BeforeEach(func() {
		held, release = make(chan struct{}), make(chan struct{})
		refused = false
		var once sync.Once
		bot := newScriptedBot()
		tr := studiobot.NewBotTransport(&transport.API{BaseURL: bot.srv.URL, Client: bot.srv.Client()})
		r = newConnRigOpts(newShared(), connStore(), tr, connSay("never"), nil, func(o *studio.ConnectorOptions) {
			// The first check of the switch-on (its context is marked) reads
			// the access, then waits until the spec took the add-on away and
			// DisableFor ran: its answer is from before the save.
			o.Access = func(ctx context.Context, _, _ string) error {
				mu.Lock()
				no := refused
				mu.Unlock()
				if ctx.Value(switchOnMark{}) != nil {
					once.Do(func() { close(held); <-release })
				}
				if no {
					return connectors.ErrForbidden
				}
				return nil
			}
		})
		r.bot = bot
		b = r.bind(studio.ConnectorInput{Allow: []string{"11"}})
		_, err := r.conns.SetConnectorEnabled(ctx, alice, b.ID, false)
		Expect(err).NotTo(HaveOccurred())
	})
	enabled := func() bool {
		got, err := r.store.GetBinding(ctx, b.ID)
		Expect(err).NotTo(HaveOccurred())
		return got.Enabled
	}
	marked := context.WithValue(ctx, switchOnMark{}, true)
	race := func(switchOn func() error) {
		out := make(chan error, 1)
		go func() { out <- switchOn() }()
		Eventually(held).Should(BeClosed())
		mu.Lock()
		refused = true
		mu.Unlock()
		Expect(r.conns.DisableFor(ctx, alice, b.AddonID)).To(Succeed())
		close(release)
		Eventually(out).Should(Receive(MatchError(connectors.ErrForbidden)))
		Expect(enabled()).To(BeFalse())
	}

	It("ends off when it was switched on", func() {
		race(func() error { _, err := r.conns.SetConnectorEnabled(marked, alice, b.ID, true); return err })
	})

	It("ends off when an update switched it on", func() {
		race(func() error {
			_, err := r.conns.UpdateConnector(marked, alice, b.ID, studio.ConnectorInput{Kind: b.Kind, Name: b.Name, AgentID: b.AgentID, Allow: []string{"11"}, Enabled: true, Reply: connectors.ReplyOff})
			return err
		})
	})
})

var _ = Describe("the add-on check of a connector view", func() {
	ctx := context.Background()
	var (
		r      *connRig
		b      connectors.Binding
		probe  connectors.Binding
		mu     sync.Mutex
		probes []bool // per check of a marked call: the write lock was free
	)
	BeforeEach(func() {
		probes = nil
		bot := newScriptedBot()
		tr := studiobot.NewBotTransport(&transport.API{BaseURL: bot.srv.URL, Client: bot.srv.Client()})
		r = newConnRigOpts(newShared(), connStore(), tr, connSay("never"), nil, func(o *studio.ConnectorOptions) {
			// A check of a marked call tries a write of its own: when the
			// call holds the write lock, that write waits.
			o.Access = func(ctx context.Context, _, _ string) error {
				if ctx.Value(switchOnMark{}) == nil {
					return nil
				}
				done := make(chan struct{})
				go func() {
					defer close(done)
					_, _ = r.conns.SetConnectorEnabled(context.Background(), alice, probe.ID, false)
				}()
				free := true
				select {
				case <-done:
				case <-time.After(time.Second):
					free = false
				}
				mu.Lock()
				probes = append(probes, free)
				mu.Unlock()
				return nil
			}
		})
		r.bot = bot
		b = r.bind(studio.ConnectorInput{Allow: []string{"11"}})
		_, err := r.conns.SetConnectorEnabled(ctx, alice, b.ID, false)
		Expect(err).NotTo(HaveOccurred())
		probe = copyBinding(r, b, "b-probe", alice, func(c *connectors.Binding) { c.AgentID = "" })
	})
	marked := context.WithValue(ctx, switchOnMark{}, true)
	runs := func(call func() error) {
		mu.Lock()
		probes = nil
		mu.Unlock()
		Expect(call()).To(Succeed())
		mu.Lock()
		defer mu.Unlock()
		Expect(probes).NotTo(BeEmpty(), "the call asks for the add-on")
		Expect(probes).NotTo(ContainElement(false), "the add-on was asked while the write lock was held")
	}

	It("is asked outside the write lock", func() {
		runs(func() error {
			_, err := r.conns.CreateConnector(marked, alice, studio.ConnectorInput{Kind: b.Kind, Name: "Second", Token: botToken, AgentID: b.AgentID,
				Allow: []string{"11"}, Reply: connectors.ReplyOff, ConfirmDuplicate: studio.DuplicateConfirmation})
			return err
		})
		runs(func() error {
			_, err := r.conns.UpdateConnector(marked, alice, b.ID, studio.ConnectorInput{Kind: b.Kind, Name: "Renamed", AgentID: b.AgentID, Allow: []string{"11"}, Reply: connectors.ReplyOff})
			return err
		})
		runs(func() error { _, err := r.conns.SetConnectorEnabled(marked, alice, b.ID, true); return err })
		runs(func() error { _, err := r.conns.SetConnectorEnabled(marked, alice, b.ID, false); return err })
		Expect(r.store.RecordSender(ctx, b.ID, "42", "Newcomer", false, time.Now())).To(Succeed())
		runs(func() error { _, err := r.conns.AllowSender(marked, alice, b.ID, "42"); return err })
		runs(func() error { _, err := r.conns.RemovePaired(marked, alice, b.ID, "42"); return err })
	})
})

// switchOnMark marks the context of the switch-on that a spec holds.
type switchOnMark struct{}

// copyBinding stores a copy of b under another ID and owner.
func copyBinding(r *connRig, b connectors.Binding, id, owner string, edit func(*connectors.Binding)) connectors.Binding {
	got, err := r.store.GetBinding(context.Background(), b.ID)
	Expect(err).NotTo(HaveOccurred())
	got.ID, got.Owner = id, owner
	if edit != nil {
		edit(&got)
	}
	Expect(r.store.PutBinding(context.Background(), got)).To(Succeed())
	return got
}
