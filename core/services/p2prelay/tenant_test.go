package p2prelay

import (
	"os"
	"path/filepath"
	"time"

	"github.com/libp2p/go-libp2p/core/peer"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/mudler/LocalAI/core/services/p2prelay/relayproto"
	"github.com/mudler/LocalAI/core/services/p2prelay/relaytoken"
)

var _ = Describe("tenant gate", func() {
	var (
		cfg      Config
		g        *gate
		operator peer.ID
		now      time.Time
	)

	claims := func(tenant string, exp time.Time) relaytoken.Claims {
		return relaytoken.Claims{Tenant: tenant, Expires: exp, MaxMembers: 10, MaxPasses: 2, MaxCircuits: 4, RateBPS: 1000}
	}

	BeforeEach(func() {
		operator = newID()
		cfg = DefaultConfig(false)
		cfg.DataDir = GinkgoT().TempDir()
		cfg.Admins = []peer.ID{operator}
		cfg.IssuerKeys = relaytoken.KeySet{"k1": make([]byte, 32)}
		var err error
		g, err = newGate(&cfg)
		Expect(err).ToNot(HaveOccurred())
		now = time.Now()
	})

	add := func(a peer.ID, seq int64, ids ...peer.ID) {
		resp, _ := g.apply(a, relayproto.Request{Op: relayproto.OpAdd, Seq: seq, Peers: peers(ids...)}, now)
		Expect(resp.OK).To(BeTrue(), resp.Err)
	}

	It("makes an enrolled peer an admin of its own set", func() {
		p := newID()
		Expect(g.isAdmin(p)).To(BeFalse())
		Expect(g.enrol(p, claims("acme", now.Add(time.Hour)), now)).To(Succeed())
		Expect(g.isAdmin(p)).To(BeTrue())
		tenant, exp, ok := g.tenantOf(p)
		Expect(ok).To(BeTrue())
		Expect(tenant).To(Equal("acme"))
		Expect(exp).To(BeTemporally("~", now.Add(time.Hour), time.Second))
		_, _, ok = g.tenantOf(newID())
		Expect(ok).To(BeFalse())
		_, _, ok = g.tenantOf(operator)
		Expect(ok).To(BeFalse())
	})

	It("refuses a denied tenant and a gate that is not in token mode", func() {
		g.deny = func() map[string]bool { return map[string]bool{"acme": true} }
		p := newID()
		Expect(g.enrol(p, claims("acme", now.Add(time.Hour)), now)).ToNot(Succeed())
		Expect(g.isAdmin(p)).To(BeFalse())

		plain := DefaultConfig(false)
		plain.DataDir = GinkgoT().TempDir()
		plain.Admins = []peer.ID{operator}
		pg, err := newGate(&plain)
		Expect(err).ToNot(HaveOccurred())
		Expect(pg.enrol(p, claims("acme", now.Add(time.Hour)), now)).ToNot(Succeed())
		Expect(pg.isAdmin(p)).To(BeFalse())
	})

	It("keeps members and passes on a second enrolment, with the new expiry", func() {
		p, m := newID(), newID()
		Expect(g.enrol(p, claims("acme", now.Add(time.Hour)), now)).To(Succeed())
		add(p, 3, m)
		resp, _ := g.apply(p, relayproto.Request{Op: relayproto.OpPass,
			Pass: &relayproto.Pass{Code: "code-0123456789", TTLSeconds: 60}}, now)
		Expect(resp.OK).To(BeTrue())
		Expect(g.enrol(p, claims("acme", now.Add(2*time.Hour)), now)).To(Succeed())
		Expect(g.admitted(m)).To(BeTrue())
		_, _, ok := g.usePass(newID(), "code-0123456789", now)
		Expect(ok).To(BeTrue())
		_, exp, _ := g.tenantOf(p)
		Expect(exp).To(BeTemporally("~", now.Add(2*time.Hour), time.Second))
		Expect(g.st.Admins[p.String()].Seq).To(BeEquivalentTo(3))
	})

	It("keeps circuits inside one admin, also within a tenant", func() {
		a, b, ma, mb := newID(), newID(), newID(), newID()
		Expect(g.enrol(a, claims("acme", now.Add(time.Hour)), now)).To(Succeed())
		Expect(g.enrol(b, claims("acme", now.Add(time.Hour)), now)).To(Succeed())
		add(a, 1, ma)
		add(b, 1, mb)
		Expect(g.AllowConnect(ma, nil, mb)).To(BeFalse())
	})

	It("refuses an empty tenant, negative quotas and an expired token", func() {
		p := newID()
		Expect(g.enrol(p, claims("", now.Add(time.Hour)), now)).ToNot(Succeed())
		for _, mod := range []func(*relaytoken.Claims){
			func(c *relaytoken.Claims) { c.MaxMembers = -1 },
			func(c *relaytoken.Claims) { c.MaxPasses = -1 },
			func(c *relaytoken.Claims) { c.MaxCircuits = -1 },
			func(c *relaytoken.Claims) { c.RateBPS = -1 },
		} {
			c := claims("acme", now.Add(time.Hour))
			mod(&c)
			Expect(g.enrol(p, c, now)).ToNot(Succeed())
		}
		Expect(g.enrol(p, claims("acme", now.Add(-time.Second)), now)).ToNot(Succeed())
		Expect(g.isAdmin(p)).To(BeFalse())
	})

	It("keeps the tenant and its members over a restart until expiry", func() {
		p, m := newID(), newID()
		Expect(g.enrol(p, claims("acme", now.Add(time.Hour)), now)).To(Succeed())
		add(p, 1, m)
		g2, err := newGate(&cfg)
		Expect(err).ToNot(HaveOccurred())
		Expect(g2.isAdmin(p)).To(BeTrue())
		Expect(g2.admitted(m)).To(BeTrue())
		tenant, _, ok := g2.tenantOf(p)
		Expect(ok).To(BeTrue())
		Expect(tenant).To(Equal("acme"))
	})

	It("drops an expired tenant at load", func() {
		p, m := newID(), newID()
		Expect(g.enrol(p, claims("acme", time.Now().Add(time.Hour)), now)).To(Succeed())
		add(p, 1, m)
		// Write the state as it would be after the token ended.
		past := time.Now().Add(-time.Minute)
		g.st.Admins[p.String()].Expires = &past
		Expect(g.save()).To(Succeed())
		g2, err := newGate(&cfg)
		Expect(err).ToNot(HaveOccurred())
		Expect(g2.isAdmin(p)).To(BeFalse())
		Expect(g2.admitted(m)).To(BeFalse())
		Expect(g2.st.Admins).ToNot(HaveKey(p.String()))
	})

	It("stops treating an admin as one at its expiry and sweeps it", func() {
		p, m := newID(), newID()
		Expect(g.enrol(p, claims("acme", now.Add(time.Hour)), now)).To(Succeed())
		add(p, 1, m)
		Expect(g.sweep(now.Add(time.Minute))).To(BeEmpty())
		drop := g.sweep(now.Add(2 * time.Hour))
		Expect(drop).To(ConsistOf(p, m))
		Expect(g.isAdmin(p)).To(BeFalse())
		Expect(g.admitted(m)).To(BeFalse())
		_, _, ok := g.tenantOf(p)
		Expect(ok).To(BeFalse())
	})

	It("treats an expired admin as gone before the sweep runs", func() {
		p, m, q := newID(), newID(), newID()
		Expect(g.enrol(p, claims("acme", now.Add(time.Hour)), now)).To(Succeed())
		add(p, 1, m)
		resp, _ := g.apply(p, relayproto.Request{Op: relayproto.OpPass,
			Pass: &relayproto.Pass{Code: "code-0123456789", TTLSeconds: 86400}}, now)
		Expect(resp.OK).To(BeTrue())
		later := now.Add(2 * time.Hour)
		g.mu.RLock()
		Expect(g.vouchers(m, later)).To(BeEmpty())
		Expect(g.vouchers(p, later)).To(BeEmpty())
		Expect(g.passesPendingLocked(later)).To(BeFalse())
		g.mu.RUnlock()
		_, _, ok := g.usePass(q, "code-0123456789", later)
		Expect(ok).To(BeFalse())
		Expect(g.st.Admins[p.String()].Peers).ToNot(HaveKey(q.String()))
		r, _ := g.apply(p, relayproto.Request{Op: relayproto.OpList}, later)
		Expect(r.Err).To(Equal("not an admin"))
	})

	It("refuses a circuit of an expired tenant before the sweep", func() {
		p, m1, m2 := newID(), newID(), newID()
		Expect(g.enrol(p, claims("acme", time.Now().Add(time.Hour)), now)).To(Succeed())
		add(p, 1, m1, m2)
		Expect(g.AllowConnect(m1, nil, m2)).To(BeTrue())
		past := time.Now().Add(-time.Second)
		g.mu.Lock()
		g.tenants[p] = tenantInfo{Tenant: "acme", Expires: past}
		g.mu.Unlock()
		Expect(g.AllowConnect(m1, nil, m2)).To(BeFalse())
		Expect(g.admitted(m1)).To(BeFalse())
		Expect(g.AllowReserve(m1, nil)).To(BeFalse())
	})

	It("skips an enrolled admin of a denied tenant at load", func() {
		p := newID()
		Expect(g.enrol(p, claims("acme", now.Add(time.Hour)), now)).To(Succeed())
		cfg.DenyTenants = func() map[string]bool { return map[string]bool{"acme": true} }
		g2, err := newGate(&cfg)
		Expect(err).ToNot(HaveOccurred())
		Expect(g2.isAdmin(p)).To(BeFalse())
	})

	It("sweeps the admins of a denied tenant", func() {
		denied := map[string]bool{}
		g.deny = func() map[string]bool { return denied }
		p, q := newID(), newID()
		Expect(g.enrol(p, claims("acme", now.Add(time.Hour)), now)).To(Succeed())
		Expect(g.enrol(q, claims("other", now.Add(time.Hour)), now)).To(Succeed())
		Expect(g.denied("acme")).To(BeFalse())
		denied["acme"] = true
		Expect(g.denied("acme")).To(BeTrue())
		Expect(g.sweep(now)).To(ConsistOf(p))
		Expect(g.isAdmin(p)).To(BeFalse())
		Expect(g.isAdmin(q)).To(BeTrue())
	})

	It("lets only a configured operator change limits", func() {
		p := newID()
		Expect(g.enrol(p, claims("acme", now.Add(time.Hour)), now)).To(Succeed())
		Expect(g.canSetLimits(p)).To(BeFalse())
		Expect(g.canSetLimits(operator)).To(BeTrue())
	})

	It("issues and accepts no claim code", func() {
		Expect(g.claimCode).To(BeEmpty())
		Expect(g.claim(newID(), "AAAA-AAAA-AAAA")).To(MatchError(errClaimRefused))
	})

	It("does not build with Open or without an operator", func() {
		bad := cfg
		bad.DataDir = GinkgoT().TempDir()
		bad.Open = true
		_, err := newGate(&bad)
		Expect(err).To(HaveOccurred())
		bad.Open = false
		bad.Admins = nil
		_, err = newGate(&bad)
		Expect(err).To(HaveOccurred())
	})

	It("persists the tenant and expiry in the state file", func() {
		p := newID()
		Expect(g.enrol(p, claims("acme", now.Add(time.Hour)), now)).To(Succeed())
		b, err := os.ReadFile(filepath.Join(cfg.DataDir, stateFile))
		Expect(err).ToNot(HaveOccurred())
		Expect(string(b)).To(ContainSubstring(`"tenant": "acme"`))
		Expect(string(b)).To(ContainSubstring(`"expires"`))
	})
})
