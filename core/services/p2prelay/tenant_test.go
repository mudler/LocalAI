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
		return relaytoken.Claims{KeyID: "k1", Tenant: tenant, Expires: exp, MaxMembers: 10, MaxPasses: 2, MaxCircuits: 4, RateBPS: 1000}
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

	It("drops at load an enrolment whose key the relay no longer trusts", func() {
		p, q, m := newID(), newID(), newID()
		Expect(g.enrol(p, claims("acme", now.Add(time.Hour)), now)).To(Succeed())
		c := claims("acme", now.Add(time.Hour))
		c.KeyID = "k2"
		Expect(g.enrol(q, c, now)).To(Succeed())
		add(q, 1, m)
		b, err := os.ReadFile(filepath.Join(cfg.DataDir, stateFile))
		Expect(err).ToNot(HaveOccurred())
		Expect(string(b)).To(ContainSubstring(`"key_id": "k2"`))
		// The operator removes k2, for example after a leak, and restarts.
		g2, err := newGate(&cfg)
		Expect(err).ToNot(HaveOccurred())
		Expect(g2.isAdmin(p)).To(BeTrue())
		Expect(g2.isAdmin(q)).To(BeFalse())
		Expect(g2.admitted(m)).To(BeFalse())
		Expect(g2.st.Admins).ToNot(HaveKey(q.String()))
	})

	It("drops at load an enrolment that names no key", func() {
		p := newID()
		Expect(g.enrol(p, claims("acme", now.Add(time.Hour)), now)).To(Succeed())
		g.st.Admins[p.String()].KeyID = ""
		Expect(g.save()).To(Succeed())
		g2, err := newGate(&cfg)
		Expect(err).ToNot(HaveOccurred())
		Expect(g2.isAdmin(p)).To(BeFalse())
	})

	It("refuses a token that lives longer than the maximum lifetime", func() {
		Expect(cfg.MaxTokenLife).To(Equal(DefaultMaxTokenLife))
		Expect(DefaultMaxTokenLife).To(Equal(7 * 24 * time.Hour))
		p := newID()
		Expect(g.enrol(p, claims("acme", now.Add(DefaultMaxTokenLife+time.Minute)), now)).ToNot(Succeed())
		Expect(g.isAdmin(p)).To(BeFalse())
		Expect(g.enrol(p, claims("acme", now.Add(DefaultMaxTokenLife)), now)).To(Succeed())
	})

	It("drops at load an enrolment that outlives a lowered maximum lifetime", func() {
		p, q := newID(), newID()
		Expect(g.enrol(p, claims("acme", now.Add(48*time.Hour)), now)).To(Succeed())
		Expect(g.enrol(q, claims("acme", now.Add(time.Hour)), now)).To(Succeed())
		cfg.MaxTokenLife = 24 * time.Hour
		g2, err := newGate(&cfg)
		Expect(err).ToNot(HaveOccurred())
		Expect(g2.isAdmin(p)).To(BeFalse())
		Expect(g2.isAdmin(q)).To(BeTrue())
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

	Describe("quotas", func() {
		withQuota := func(tenant string, exp time.Time, mod func(*relaytoken.Claims)) relaytoken.Claims {
			c := claims(tenant, exp)
			mod(&c)
			return c
		}
		pass := func(a peer.ID, code string, ttl int, at time.Time) relayproto.Response {
			resp, _ := g.apply(a, relayproto.Request{Op: relayproto.OpPass,
				Pass: &relayproto.Pass{Code: code, TTLSeconds: ttl}}, at)
			return resp
		}

		It("caps the members of a tenant over all its admins, pending ones included", func() {
			c := withQuota("acme", now.Add(time.Hour), func(c *relaytoken.Claims) { c.MaxMembers = 3 })
			a, b, o := newID(), newID(), newID()
			Expect(g.enrol(a, c, now)).To(Succeed())
			Expect(g.enrol(b, c, now)).To(Succeed())
			Expect(g.enrol(o, claims("other", now.Add(time.Hour)), now)).To(Succeed())
			add(a, 1, newID(), newID())
			add(b, 1, newID())
			resp, _ := g.apply(b, relayproto.Request{Op: relayproto.OpAdd, Seq: 2, Peers: peers(newID())}, now)
			Expect(resp.OK).To(BeFalse())
			Expect(resp.Err).To(ContainSubstring("too many peers"))
			Expect(resp.MaxPeers).To(Equal(3))
			// Another tenant is not affected.
			add(o, 1, newID(), newID(), newID(), newID())
		})

		It("counts a pending member and refuses a pass redeemed beyond the quota", func() {
			c := withQuota("acme", now.Add(time.Hour), func(c *relaytoken.Claims) { c.MaxMembers = 2 })
			a := newID()
			Expect(g.enrol(a, c, now)).To(Succeed())
			add(a, 1, newID())
			Expect(pass(a, "code-0123456789", 60, now).OK).To(BeTrue())
			Expect(pass(a, "code-9876543210", 60, now).OK).To(BeTrue())
			_, _, ok := g.usePass(newID(), "code-0123456789", now)
			Expect(ok).To(BeTrue())
			q := newID()
			_, _, ok = g.usePass(q, "code-9876543210", now)
			Expect(ok).To(BeFalse())
			Expect(g.st.Admins[a.String()].Peers).ToNot(HaveKey(q.String()))
		})

		It("lets a token lower the member cap but never raise it past the relay default", func() {
			cfg.MaxPeersPerAdmin = 2
			g2, err := newGate(&cfg)
			Expect(err).ToNot(HaveOccurred())
			a, b := newID(), newID()
			Expect(g2.enrol(a, withQuota("acme", now.Add(time.Hour), func(c *relaytoken.Claims) { c.MaxMembers = 50 }), now)).To(Succeed())
			Expect(g2.enrol(b, withQuota("zero", now.Add(time.Hour), func(c *relaytoken.Claims) { c.MaxMembers = 0 }), now)).To(Succeed())
			for _, p := range []peer.ID{a, b} {
				resp, _ := g2.apply(p, relayproto.Request{Op: relayproto.OpAdd, Seq: 1, Peers: peers(newID(), newID(), newID())}, now)
				Expect(resp.OK).To(BeFalse())
				Expect(resp.MaxPeers).To(Equal(2))
				resp, _ = g2.apply(p, relayproto.Request{Op: relayproto.OpAdd, Seq: 1, Peers: peers(newID(), newID())}, now)
				Expect(resp.OK).To(BeTrue(), resp.Err)
			}
		})

		It("lets a tenant that is over its quota remove members", func() {
			a := newID()
			Expect(g.enrol(a, withQuota("acme", now.Add(time.Hour), func(c *relaytoken.Claims) { c.MaxMembers = 3 }), now)).To(Succeed())
			m1, m2, m3 := newID(), newID(), newID()
			add(a, 1, m1, m2, m3)
			Expect(g.enrol(a, withQuota("acme", now.Add(time.Hour), func(c *relaytoken.Claims) { c.MaxMembers = 1 }), now)).To(Succeed())
			resp, _ := g.apply(a, relayproto.Request{Op: relayproto.OpRemove, Seq: 2, Peers: peers(m1)}, now)
			Expect(resp.OK).To(BeTrue(), resp.Err)
			resp, _ = g.apply(a, relayproto.Request{Op: relayproto.OpAdd, Seq: 3, Peers: peers(newID())}, now)
			Expect(resp.OK).To(BeFalse())
		})

		It("caps the open passes of a tenant over all its admins", func() {
			c := withQuota("acme", now.Add(time.Hour), func(c *relaytoken.Claims) { c.MaxPasses = 2 })
			a, b := newID(), newID()
			Expect(g.enrol(a, c, now)).To(Succeed())
			Expect(g.enrol(b, c, now)).To(Succeed())
			Expect(pass(a, "code-aaaaaaaa", 60, now).OK).To(BeTrue())
			Expect(pass(b, "code-bbbbbbbb", 60, now).OK).To(BeTrue())
			resp := pass(b, "code-cccccccc", 60, now)
			Expect(resp.OK).To(BeFalse())
			Expect(resp.Err).To(ContainSubstring("too many open passes"))
			// The same code again is no new pass.
			Expect(pass(a, "code-aaaaaaaa", 60, now).OK).To(BeTrue())
			// After one expires, there is room.
			Expect(pass(b, "code-cccccccc", 60, now.Add(2*time.Minute)).OK).To(BeTrue())
		})

		It("keeps the pass count of a token at the relay default when it is 0", func() {
			cfg.MaxPassesPerAdmin = 1
			g2, err := newGate(&cfg)
			Expect(err).ToNot(HaveOccurred())
			a := newID()
			Expect(g2.enrol(a, withQuota("acme", now.Add(time.Hour), func(c *relaytoken.Claims) { c.MaxPasses = 0 }), now)).To(Succeed())
			resp, _ := g2.apply(a, relayproto.Request{Op: relayproto.OpPass, Pass: &relayproto.Pass{Code: "code-aaaaaaaa", TTLSeconds: 60}}, now)
			Expect(resp.OK).To(BeTrue())
			resp, _ = g2.apply(a, relayproto.Request{Op: relayproto.OpPass, Pass: &relayproto.Pass{Code: "code-bbbbbbbb", TTLSeconds: 60}}, now)
			Expect(resp.OK).To(BeFalse())
			Expect(resp.Err).To(ContainSubstring("too many open passes"))
		})

		It("caps the TTL of a pass to the expiry of the token", func() {
			a := newID()
			exp := now.Add(10 * time.Minute)
			Expect(g.enrol(a, claims("acme", exp), now)).To(Succeed())
			Expect(pass(a, "code-0123456789", 3600, now).OK).To(BeTrue())
			for _, ps := range g.st.Admins[a.String()].Passes {
				Expect(ps.Expires).To(BeTemporally("==", exp))
				Expect(ps.Keep).To(BeTemporally("==", exp))
			}
			// A pass of an operator keeps its TTL.
			Expect(pass(operator, "code-operator-1", 3600, now).OK).To(BeTrue())
			Expect(g.st.Admins[operator.String()].Passes[passHash("code-operator-1")].Expires).To(BeTemporally("==", now.Add(time.Hour)))
		})

		It("refuses a pass redeemed after the expiry of the token and leaves no pending member", func() {
			a, q := newID(), newID()
			Expect(g.enrol(a, claims("acme", now.Add(10*time.Minute)), now)).To(Succeed())
			Expect(pass(a, "code-0123456789", 3600, now).OK).To(BeTrue())
			_, _, ok := g.usePass(q, "code-0123456789", now.Add(11*time.Minute))
			Expect(ok).To(BeFalse())
			Expect(g.st.Admins[a.String()].Peers).To(BeEmpty())
		})

		It("sweeps members, pending members and passes of an expired admin", func() {
			a, m, q, other := newID(), newID(), newID(), newID()
			Expect(g.enrol(a, claims("acme", now.Add(time.Hour)), now)).To(Succeed())
			Expect(g.enrol(other, claims("other", now.Add(3*time.Hour)), now)).To(Succeed())
			add(a, 1, m)
			Expect(pass(a, "code-0123456789", 60, now).OK).To(BeTrue())
			Expect(pass(a, "code-9876543210", 60, now).OK).To(BeTrue())
			_, _, ok := g.usePass(q, "code-0123456789", now)
			Expect(ok).To(BeTrue())
			drop := g.sweep(now.Add(2 * time.Hour))
			Expect(drop).To(ConsistOf(a, m, q))
			Expect(g.st.Admins).ToNot(HaveKey(a.String()))
			Expect(g.passes).To(BeEmpty())
			Expect(g.admitted(m)).To(BeFalse())
			Expect(g.admitted(q)).To(BeFalse())
			Expect(g.isAdmin(other)).To(BeTrue())
		})

		It("keeps members and does not sweep them when the token is renewed before expiry", func() {
			a, m := newID(), newID()
			Expect(g.enrol(a, claims("acme", now.Add(time.Hour)), now)).To(Succeed())
			add(a, 1, m)
			Expect(g.enrol(a, claims("acme", now.Add(24*time.Hour)), now.Add(30*time.Minute))).To(Succeed())
			Expect(g.sweep(now.Add(2 * time.Hour))).To(BeEmpty())
			Expect(g.admitted(m)).To(BeTrue())
			Expect(g.isAdmin(a)).To(BeTrue())
		})
	})

	Describe("circuits", func() {
		// open simulates the relay opening the destination leg of a circuit.
		open := func(src, dest peer.ID) func() {
			Expect(g.AllowConnect(src, nil, dest)).To(BeTrue())
			release := g.circuitOpened(dest)
			return release
		}

		It("refuses circuits beyond the cap of a tenant and leaves another tenant alone", func() {
			a, o := newID(), newID()
			c := claims("acme", time.Now().Add(time.Hour))
			c.MaxCircuits = 2
			Expect(g.enrol(a, c, now)).To(Succeed())
			Expect(g.enrol(o, claims("other", time.Now().Add(time.Hour)), now)).To(Succeed())
			m1, m2, m3, m4 := newID(), newID(), newID(), newID()
			add(a, 1, m1, m2, m3, m4)
			p1, p2 := newID(), newID()
			add(o, 1, p1, p2)
			r1 := open(m1, m2)
			open(m1, m3)
			Expect(g.AllowConnect(m1, nil, m4)).To(BeFalse())
			Expect(g.AllowConnect(p1, nil, p2)).To(BeTrue())
			// A closed circuit frees its slot, and releasing twice frees one.
			r1()
			r1()
			Expect(g.AllowConnect(m1, nil, m4)).To(BeTrue())
			Expect(g.AllowConnect(m2, nil, m4)).To(BeFalse())
		})

		It("counts a circuit before its stream opens, so a burst cannot pass the cap", func() {
			a := newID()
			c := claims("acme", time.Now().Add(time.Hour))
			c.MaxCircuits = 1
			Expect(g.enrol(a, c, now)).To(Succeed())
			m1, m2, m3 := newID(), newID(), newID()
			add(a, 1, m1, m2, m3)
			Expect(g.AllowConnect(m1, nil, m2)).To(BeTrue())
			Expect(g.AllowConnect(m1, nil, m3)).To(BeFalse())
			// A circuit whose destination leg failed to open frees the slot.
			g.circuitFailed(m2)
			Expect(g.AllowConnect(m1, nil, m3)).To(BeTrue())
		})

		It("bounds the bookings of one source and frees them after the TTL", func() {
			a := newID()
			c := claims("acme", now.Add(time.Hour))
			c.MaxCircuits = 8
			Expect(g.enrol(a, c, now)).To(Succeed())
			src, other, unreserved, dest := newID(), newID(), newID(), newID()
			add(a, 1, src, other, unreserved, dest)
			for range maxPendingPerSource {
				Expect(g.allowConnect(src, unreserved, now)).To(BeTrue())
			}
			Expect(g.allowConnect(src, unreserved, now)).To(BeFalse())
			// Another member of the tenant still gets a circuit meanwhile.
			Expect(g.allowConnect(other, dest, now)).To(BeTrue())
			Expect(g.circuitOpened(dest)).ToNot(BeNil())
			// The slots free after the TTL.
			later := now.Add(pendingCircuitTTL)
			Expect(g.allowConnect(src, unreserved, later)).To(BeTrue())
			Expect(g.book.pending).To(HaveLen(1))
		})

		It("lets one source book at most half of a small circuit cap", func() {
			a := newID()
			c := claims("acme", now.Add(time.Hour))
			c.MaxCircuits = 2
			Expect(g.enrol(a, c, now)).To(Succeed())
			src, other, dst := newID(), newID(), newID()
			add(a, 1, src, other, dst)
			// One member that books and never opens holds one slot of two,
			// so the other member still gets a circuit.
			Expect(g.allowConnect(src, dst, now)).To(BeTrue())
			Expect(g.allowConnect(src, dst, now)).To(BeFalse())
			Expect(g.allowConnect(other, dst, now)).To(BeTrue())

			// A cap of one still lets a source book its one circuit.
			b := newID()
			c = claims("beta", now.Add(time.Hour))
			c.MaxCircuits = 1
			Expect(g.enrol(b, c, now)).To(Succeed())
			bs, bd := newID(), newID()
			add(b, 1, bs, bd)
			Expect(g.allowConnect(bs, bd, now)).To(BeTrue())
		})

		It("keeps the bookings bounded when the tenant has no circuit cap", func() {
			a := newID()
			c := claims("acme", now.Add(time.Hour))
			c.MaxCircuits = 0
			Expect(g.enrol(a, c, now)).To(Succeed())
			srcs := make([]peer.ID, 8)
			for i := range srcs {
				srcs[i] = newID()
			}
			dst := newID()
			add(a, 1, append(srcs, dst)...)
			for _, s := range srcs {
				Expect(g.allowConnect(s, dst, now)).To(BeTrue())
			}
			Expect(g.book.pending).To(HaveLen(8))
			Expect(g.allowConnect(srcs[0], dst, now.Add(pendingCircuitTTL))).To(BeTrue())
			Expect(g.book.pending).To(HaveLen(1))
			g.book.claim(dst, now.Add(2*pendingCircuitTTL))
			Expect(g.book.pending).To(BeEmpty())
			g.book.unbook(dst, now.Add(3*pendingCircuitTTL))
		})

		It("lets concurrent connects to one destination each claim a slot", func() {
			a := newID()
			c := claims("acme", now.Add(time.Hour))
			c.MaxCircuits = 2
			Expect(g.enrol(a, c, now)).To(Succeed())
			s1, s2, s3, dest := newID(), newID(), newID(), newID()
			add(a, 1, s1, s2, s3, dest)
			Expect(g.allowConnect(s1, dest, now)).To(BeTrue())
			Expect(g.allowConnect(s2, dest, now)).To(BeTrue())
			Expect(g.allowConnect(s3, dest, now)).To(BeFalse())
			r1, r2 := g.circuitOpened(dest), g.circuitOpened(dest)
			Expect(g.book.pending).To(BeEmpty())
			Expect(g.book.open["acme"]).To(Equal(2))
			r1()
			r2()
			Expect(g.book.open).To(BeEmpty())
		})

		It("sums the circuits over the admins of one tenant", func() {
			a, b := newID(), newID()
			c := claims("acme", time.Now().Add(time.Hour))
			c.MaxCircuits = 1
			Expect(g.enrol(a, c, now)).To(Succeed())
			Expect(g.enrol(b, c, now)).To(Succeed())
			a1, a2, b1, b2 := newID(), newID(), newID(), newID()
			add(a, 1, a1, a2)
			add(b, 1, b1, b2)
			open(a1, a2)
			Expect(g.AllowConnect(b1, nil, b2)).To(BeFalse())
		})

		It("puts no tenant cap on a token with 0 circuits and none on the operator", func() {
			a := newID()
			c := claims("acme", time.Now().Add(time.Hour))
			c.MaxCircuits = 0
			Expect(g.enrol(a, c, now)).To(Succeed())
			ms := []peer.ID{newID(), newID(), newID(), newID()}
			add(a, 1, ms...)
			open(ms[0], ms[1])
			open(ms[0], ms[2])
			open(ms[0], ms[3])
			x, y := newID(), newID()
			add(operator, 1, x, y)
			open(x, y)
		})

		It("never gives two tenants a circuit between them", func() {
			a, b := newID(), newID()
			Expect(g.enrol(a, claims("acme", time.Now().Add(time.Hour)), now)).To(Succeed())
			Expect(g.enrol(b, claims("other", time.Now().Add(time.Hour)), now)).To(Succeed())
			ma, mb := newID(), newID()
			add(a, 1, ma)
			add(b, 1, mb)
			Expect(g.AllowConnect(ma, nil, mb)).To(BeFalse())
			Expect(g.AllowConnect(mb, nil, ma)).To(BeFalse())
			Expect(g.AllowConnect(a, nil, mb)).To(BeFalse())
		})

		It("leaves the relay-wide cap and non-token gates as they were", func() {
			plain := DefaultConfig(false)
			plain.DataDir = GinkgoT().TempDir()
			plain.Admins = []peer.ID{operator}
			pg, err := newGate(&plain)
			Expect(err).ToNot(HaveOccurred())
			x, y := newID(), newID()
			resp, _ := pg.apply(operator, relayproto.Request{Op: relayproto.OpAdd, Seq: 1, Peers: peers(x, y)}, now)
			Expect(resp.OK).To(BeTrue())
			Expect(pg.AllowConnect(x, nil, y)).To(BeTrue())
			Expect(pg.circuitOpened(y)).ToNot(BeNil())
		})
	})

	// A hostile tenant knows the peer IDs of other tenants (an invite carries
	// the instance's ID) and uses every admin operation it has against them.
	Describe("hostile tenant", func() {
		var (
			a, b   peer.ID // instances of tenant acme (hostile) and other
			ma, mb peer.ID // a device of each
		)
		BeforeEach(func() {
			a, b, ma, mb = newID(), newID(), newID(), newID()
			ca := claims("acme", now.Add(time.Hour))
			ca.RateBPS = 10
			cb := claims("other", now.Add(time.Hour))
			cb.RateBPS = 5000
			Expect(g.enrol(a, ca, now)).To(Succeed())
			Expect(g.enrol(b, cb, now)).To(Succeed())
			add(a, 1, ma)
			add(b, 1, mb)
		})

		apply := func(admin peer.ID, op string, seq int64, ids ...peer.ID) (relayproto.Response, []peer.ID) {
			return g.apply(admin, relayproto.Request{Op: op, Seq: seq, Peers: peers(ids...)}, now)
		}

		It("cannot add the instance or a device of another tenant", func() {
			for _, id := range []peer.ID{b, mb, operator} {
				resp, drop := apply(a, relayproto.OpAdd, 2, id)
				Expect(resp.OK).To(BeFalse(), "add of %s", id)
				Expect(resp.Err).To(ContainSubstring("not available"))
				Expect(drop).To(BeEmpty())
			}
			Expect(g.st.Admins[a.String()].Peers).To(HaveLen(1))
			Expect(g.st.Admins[a.String()].Peers).To(HaveKey(ma.String()))
			Expect(g.AllowConnect(ma, nil, b)).To(BeFalse())
			Expect(g.AllowConnect(ma, nil, mb)).To(BeFalse())
			Expect(g.AllowConnect(a, nil, mb)).To(BeFalse())
			// The honest tenant still reaches its own instance.
			Expect(g.AllowConnect(mb, nil, b)).To(BeTrue())
		})

		It("leaves the peers of another tenant out of a replace and keeps the rest", func() {
			x := newID()
			resp, _ := apply(a, relayproto.OpReplace, 2, ma, x, b, mb)
			Expect(resp.OK).To(BeTrue(), resp.Err)
			Expect(g.st.Admins[a.String()].Peers).To(HaveLen(2))
			Expect(g.st.Admins[a.String()].Peers).To(HaveKey(ma.String()))
			Expect(g.st.Admins[a.String()].Peers).To(HaveKey(x.String()))
			Expect(g.AllowConnect(x, nil, b)).To(BeFalse())
			g.mu.RLock()
			Expect(g.vouchers(mb, now)).To(ConsistOf(b))
			g.mu.RUnlock()
		})

		It("keeps the peers of a tenant out of an operator's set too", func() {
			resp, _ := apply(operator, relayproto.OpAdd, 1, mb)
			Expect(resp.OK).To(BeFalse())
			resp, _ = apply(operator, relayproto.OpAdd, 1, b)
			Expect(resp.OK).To(BeFalse())
		})

		It("lets the admins of one tenant share a member", func() {
			a2 := newID()
			Expect(g.enrol(a2, claims("acme", now.Add(time.Hour)), now)).To(Succeed())
			add(a2, 1, ma)
			add(a, 2, a2)
			g.mu.RLock()
			Expect(g.vouchers(ma, now)).To(ConsistOf(a, a2))
			g.mu.RUnlock()
		})

		It("cannot slow the circuits of another tenant", func() {
			Expect(g.tenantRate(mb)).To(BeEquivalentTo(5000))
			Expect(g.tenantRate(b)).To(BeEquivalentTo(5000))
			_, _ = apply(a, relayproto.OpAdd, 2, mb)
			_, _ = apply(a, relayproto.OpAdd, 3, b)
			_, _ = apply(a, relayproto.OpReplace, 4, ma, b, mb)
			Expect(g.tenantRate(mb)).To(BeEquivalentTo(5000))
			Expect(g.tenantRate(b)).To(BeEquivalentTo(5000))
		})

		It("cannot force a device of another tenant off the relay with add and remove", func() {
			_, _ = apply(a, relayproto.OpAdd, 2, mb)
			resp, drop := apply(a, relayproto.OpRemove, 3, mb)
			Expect(resp.OK).To(BeTrue(), resp.Err)
			Expect(drop).To(BeEmpty())
			resp, drop = apply(a, relayproto.OpReplace, 4, ma)
			Expect(resp.OK).To(BeTrue(), resp.Err)
			Expect(drop).To(BeEmpty())
			Expect(g.admitted(mb)).To(BeTrue())
		})

		It("drops a removed member only when no admin vouches for it any more", func() {
			a2 := newID()
			Expect(g.enrol(a2, claims("acme", now.Add(time.Hour)), now)).To(Succeed())
			add(a2, 1, ma)
			resp, drop := apply(a, relayproto.OpRemove, 2, ma)
			Expect(resp.OK).To(BeTrue(), resp.Err)
			Expect(drop).To(BeEmpty())
			Expect(g.admitted(ma)).To(BeTrue())
			resp, drop = apply(a2, relayproto.OpRemove, 2, ma)
			Expect(resp.OK).To(BeTrue(), resp.Err)
			Expect(drop).To(ConsistOf(ma))
		})

		It("does not admit the peers of an expired tenant through another tenant", func() {
			later := now.Add(2 * time.Hour)
			// Tenant other renewed; acme did not.
			Expect(g.enrol(b, claims("other", now.Add(3*time.Hour)), now)).To(Succeed())
			resp, _ := g.apply(b, relayproto.Request{Op: relayproto.OpAdd, Seq: 2, Peers: peers(ma, a)}, later)
			Expect(resp.OK).To(BeFalse())
			g.mu.RLock()
			defer g.mu.RUnlock()
			Expect(g.vouchers(mb, later)).ToNot(BeEmpty())
			Expect(g.vouchers(ma, later)).To(BeEmpty())
			Expect(g.vouchers(a, later)).To(BeEmpty())
		})

		It("refuses a pass of another tenant to an instance", func() {
			resp, _ := g.apply(b, relayproto.Request{Op: relayproto.OpPass,
				Pass: &relayproto.Pass{Code: "code-0123456789", TTLSeconds: 60}}, now)
			Expect(resp.OK).To(BeTrue(), resp.Err)
			_, _, ok := g.usePass(a, "code-0123456789", now)
			Expect(ok).To(BeFalse())
			Expect(g.st.Admins[b.String()].Peers).ToNot(HaveKey(a.String()))
		})

		It("moves a device that redeems a pass out of the tenant that held it", func() {
			// acme took the ID of a device of other before other paired it.
			d := newID()
			resp, _ := apply(a, relayproto.OpAdd, 2, d)
			Expect(resp.OK).To(BeTrue(), resp.Err)
			resp, _ = g.apply(b, relayproto.Request{Op: relayproto.OpPass,
				Pass: &relayproto.Pass{Code: "code-0123456789", TTLSeconds: 60}}, now)
			Expect(resp.OK).To(BeTrue(), resp.Err)
			admin, _, ok := g.usePass(d, "code-0123456789", now)
			Expect(ok).To(BeTrue())
			Expect(admin).To(Equal(b))
			Expect(g.st.Admins[a.String()].Peers).ToNot(HaveKey(d.String()))
			// The confirmation of other keeps it there.
			resp, _ = apply(b, relayproto.OpAdd, 2, d)
			Expect(resp.OK).To(BeTrue(), resp.Err)
			g.mu.RLock()
			Expect(g.vouchers(d, now)).To(ConsistOf(b))
			g.mu.RUnlock()
			Expect(g.AllowConnect(ma, nil, d)).To(BeFalse())
			Expect(g.AllowConnect(d, nil, b)).To(BeTrue())
		})

		It("takes an instance out of the sets of another tenant when it enrols", func() {
			c := newID()
			resp, _ := apply(a, relayproto.OpAdd, 2, c)
			Expect(resp.OK).To(BeTrue(), resp.Err)
			Expect(g.enrol(c, claims("other", now.Add(time.Hour)), now)).To(Succeed())
			Expect(g.st.Admins[a.String()].Peers).ToNot(HaveKey(c.String()))
			Expect(g.AllowConnect(ma, nil, c)).To(BeFalse())
		})

		It("starts an empty set when an instance enrols in another tenant", func() {
			drop, err := g.enrolAndDrop(a, claims("third", now.Add(time.Hour)), now)
			Expect(err).ToNot(HaveOccurred())
			Expect(drop).To(ConsistOf(ma))
			Expect(g.st.Admins[a.String()].Peers).To(BeEmpty())
			Expect(g.admitted(ma)).To(BeFalse())
			tenant, _, _ := g.tenantOf(a)
			Expect(tenant).To(Equal("third"))
		})

		It("repairs a state file that gives one peer to two tenants at load", func() {
			// Write a state that breaks the rule, as hand edits could.
			older := now.Add(-time.Hour)
			g.st.Admins[a.String()].Peers[mb.String()] = member{Added: now}
			g.st.Admins[b.String()].Peers[mb.String()] = member{Added: older}
			g.st.Admins[a.String()].Peers[b.String()] = member{Added: older}
			Expect(g.save()).To(Succeed())
			g2, err := newGate(&cfg)
			Expect(err).ToNot(HaveOccurred())
			g2.mu.RLock()
			Expect(g2.vouchers(mb, now)).To(ConsistOf(b))
			Expect(g2.vouchers(b, now)).To(ConsistOf(b))
			Expect(g2.vouchers(ma, now)).To(ConsistOf(a))
			g2.mu.RUnlock()
			Expect(g2.AllowConnect(ma, nil, mb)).To(BeFalse())
			Expect(g2.AllowConnect(ma, nil, b)).To(BeFalse())
			// The repair is saved.
			g3, err := newGate(&cfg)
			Expect(err).ToNot(HaveOccurred())
			Expect(g3.st.Admins[a.String()].Peers).To(HaveLen(1))
		})
	})

	Describe("rate", func() {
		It("gives the members of a tenant the rate of its token, the lowest of its admins", func() {
			a := newID()
			c := claims("acme", now.Add(time.Hour))
			c.RateBPS = 5000
			Expect(g.enrol(a, c, now)).To(Succeed())
			m := newID()
			add(a, 1, m)
			Expect(g.tenantRate(m)).To(BeEquivalentTo(5000))
			Expect(g.tenantRate(a)).To(BeEquivalentTo(5000))
			Expect(g.tenantRate(newID())).To(BeZero())
			x := newID()
			add(operator, 1, x)
			Expect(g.tenantRate(x)).To(BeZero())
		})

		It("applies the lower of the relay rate and the token rate to a circuit leg", func() {
			Expect(effectiveRate(0, 0)).To(BeZero())
			Expect(effectiveRate(1000, 0)).To(BeEquivalentTo(1000))
			Expect(effectiveRate(0, 500)).To(BeEquivalentTo(500))
			Expect(effectiveRate(1000, 500)).To(BeEquivalentTo(500))
			Expect(effectiveRate(300, 500)).To(BeEquivalentTo(300))
		})
	})
})
