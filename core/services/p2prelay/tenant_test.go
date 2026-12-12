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
