package p2prelaymgr_test

// End-to-end specs of enrolment tokens: real relays and real libp2p hosts on
// loopback, the real relay and manager code, a fixture issuer. The relay reads
// the wall clock, so expiry is tested with short token lifetimes; the
// boundaries of a token are tested on the verifier with a fixed clock. Nothing
// here leaves the machine.
//
// The specs sit in this package rather than in p2prelay because they need the
// manager, the server fixture and the fake relay of the neighbouring specs.

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"fmt"
	"log/slog"
	"sync"
	"time"

	"github.com/libp2p/go-libp2p"
	"github.com/libp2p/go-libp2p/core/host"
	"github.com/libp2p/go-libp2p/core/network"
	"github.com/libp2p/go-libp2p/core/peer"
	"github.com/libp2p/go-libp2p/p2p/protocol/circuitv2/client"
	"github.com/mudler/xlog"
	ma "github.com/multiformats/go-multiaddr"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/mudler/LocalAI/core/services/p2ppair"
	"github.com/mudler/LocalAI/core/services/p2prelay"
	"github.com/mudler/LocalAI/core/services/p2prelay/relayproto"
	"github.com/mudler/LocalAI/core/services/p2prelay/relaytoken"
	"github.com/mudler/LocalAI/core/services/p2prelaymgr"
)

// lockedBuffer is a log sink that many goroutines write to.
type lockedBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (l *lockedBuffer) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.Write(p)
}

func (l *lockedBuffer) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.String()
}

// issuer is the fixture issuer: a key pair and the claims it signs.
type issuer struct {
	priv ed25519.PrivateKey
	keys relaytoken.KeySet
}

func newIssuer() *issuer {
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	Expect(err).ToNot(HaveOccurred())
	return &issuer{priv: priv, keys: relaytoken.KeySet{"k1": pub}}
}

// mint signs a token for a peer. iat and exp are offsets from now.
func (i *issuer) mint(peerID, tenant string, iat, exp time.Duration) string {
	now := time.Now()
	tok, err := relaytoken.Sign(i.priv, relaytoken.Claims{
		Issuer: "example.test", KeyID: "k1", Tenant: tenant, Peer: peerID,
		IssuedAt: now.Add(iat), Expires: now.Add(exp),
		MaxMembers: 10, MaxPasses: 5, MaxCircuits: 4,
	})
	Expect(err).ToNot(HaveOccurred())
	return tok
}

// mintingCreds mints a new token on every ask, as an issuer service would,
// until it is stopped. The peer and tenant are those of one server.
type mintingCreds struct {
	iss      *issuer
	peerID   string
	tenant   string
	lifetime time.Duration
	// forPeer overrides the peer the token names (a token for another peer).
	forPeer string

	mu      sync.Mutex
	stopped bool
	minted  []string
}

func (c *mintingCreds) RelayCredential(_ context.Context, _ string) (string, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.stopped {
		return "", false
	}
	p := c.peerID
	if c.forPeer != "" {
		p = c.forPeer
	}
	tok := c.iss.mint(p, c.tenant, -time.Minute, c.lifetime)
	c.minted = append(c.minted, tok)
	return tok, true
}

func (c *mintingCreds) stop() {
	c.mu.Lock()
	c.stopped = true
	c.mu.Unlock()
}

func (c *mintingCreds) tokens() []string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return append([]string(nil), c.minted...)
}

func tokenCfg(iss *issuer, operator string) p2prelay.Config {
	cfg := gatedCfg(peerID(operator))
	cfg.IssuerKeys = iss.keys
	return cfg
}

// newDevice is a phone. It knows no address of the server, so only the relay
// can lead it there.
func newDevice() host.Host {
	h, err := libp2p.New(libp2p.ListenAddrStrings("/ip4/127.0.0.1/tcp/0"))
	Expect(err).ToNot(HaveOccurred())
	DeferCleanup(h.Close)
	return h
}

func relayInfo(r *testRelay) peer.AddrInfo {
	return peer.AddrInfo{ID: r.h.ID(), Addrs: r.h.Addrs()}
}

// redeem connects a device to the relay and uses a pass there.
func redeem(dev host.Host, r *testRelay, code string) error {
	if err := dev.Connect(ctx10(), relayInfo(r)); err != nil {
		return err
	}
	_, err := relayproto.UsePass(ctx10(), dev, r.h.ID(), code)
	return err
}

// reachViaRelay dials srv from dev with the circuit address only. The device
// never learns a direct address of the server, so a success has gone through
// the relay.
func reachViaRelay(dev host.Host, r *testRelay, srv *server) error {
	circuit, err := ma.NewMultiaddr(r.addr() + "/p2p-circuit")
	Expect(err).ToNot(HaveOccurred())
	ctx := network.WithAllowLimitedConn(ctx10(), "e2e")
	return dev.Connect(ctx, peer.AddrInfo{ID: srv.host.ID(), Addrs: []ma.Multiaddr{circuit}})
}

var _ = Describe("Enrolment tokens end to end", func() {
	const (
		poolTenantA = "tenant-a"
		poolTenantB = "tenant-b"
	)
	var (
		iss      *issuer
		operator string
		a, b     *server
		logs     *lockedBuffer
	)

	BeforeEach(func() {
		iss = newIssuer()
		operator = randomPeer()
		a, b = newServer(), newServer()
		logs = &lockedBuffer{}
		xlog.SetLogger(xlog.NewLoggerWithHandler(slog.NewTextHandler(logs, &slog.HandlerOptions{Level: slog.LevelDebug}), xlog.LogLevel("debug")))
		DeferCleanup(func() { xlog.SetLogger(xlog.NewLogger(xlog.LogLevel("info"), "text")) })
	})

	credsFor := func(s *server, tenant string, lifetime time.Duration) *mintingCreds {
		return &mintingCreds{iss: iss, peerID: s.host.ID().String(), tenant: tenant, lifetime: lifetime}
	}
	reserve := func(s *server, r *testRelay) {
		_, err := client.Reserve(ctx10(), s.host.Libp2p(), relayInfo(r))
		ExpectWithOffset(1, err).ToNot(HaveOccurred())
	}
	stateOf := func(m p2prelaymgr.Manager, id string) string {
		for _, r := range m.List() {
			if r.ID == id {
				return r.State
			}
		}
		return ""
	}

	It("keeps two tenants apart: a device reaches its own instance through the relay and no other", func() {
		relay := newTestRelay(tokenCfg(iss, operator))
		ca, cb := credsFor(a, poolTenantA, time.Hour), credsFor(b, poolTenantB, time.Hour)
		mgrA := a.managerWith(nil, ca, nil)
		mgrB := b.managerWith(nil, cb, nil)
		for _, m := range []p2prelaymgr.Manager{mgrA, mgrB} {
			r, err := m.Add(ctx10(), relay.addr(), "", "")
			Expect(err).ToNot(HaveOccurred())
			Expect(r.State).To(Equal(p2prelaymgr.StateInSync), r.Health)
		}
		Expect(relay.relay.Status().Admins).To(Equal(3), "two tenants and the operator")
		reserve(a, relay)
		reserve(b, relay)

		Expect(mgrA.RegisterPass(ctx10(), relay.id(), "pass-of-tenant-a", 5*time.Minute)).To(Succeed())
		Expect(mgrB.RegisterPass(ctx10(), relay.id(), "pass-of-tenant-b", 5*time.Minute)).To(Succeed())
		devA, devB := newDevice(), newDevice()
		Expect(redeem(devA, relay, "pass-of-tenant-a")).To(Succeed())
		Expect(redeem(devB, relay, "pass-of-tenant-b")).To(Succeed())

		Expect(reachViaRelay(devA, relay, a)).To(Succeed())
		Expect(reachViaRelay(devB, relay, b)).To(Succeed())
		Expect(reachViaRelay(devA, relay, b)).ToNot(Succeed())
		Expect(reachViaRelay(devB, relay, a)).ToNot(Succeed())
		Expect(isConnected(devA, b.host.Libp2p())).To(BeFalse())
		Expect(isConnected(devB, a.host.Libp2p())).To(BeFalse())

		// The pass of one tenant does not work as the other's member list.
		Expect(a.members(relay.id())).ToNot(ContainElement(devB.ID().String()))
		Expect(b.members(relay.id())).ToNot(ContainElement(devA.ID().String()))
	})

	It("keeps a hostile tenant from reaching, slowing or cutting off the peers of another tenant", func() {
		relay := newTestRelay(tokenCfg(iss, operator))
		devA, devB := newDevice(), newDevice()
		a.setPaired(devA.ID().String())
		b.setPaired(devB.ID().String())
		mgrA := a.managerWith(nil, credsFor(a, poolTenantA, time.Hour), nil)
		mgrB := b.managerWith(nil, credsFor(b, poolTenantB, time.Hour), nil)
		for _, m := range []p2prelaymgr.Manager{mgrA, mgrB} {
			r, err := m.Add(ctx10(), relay.addr(), "", "")
			Expect(err).ToNot(HaveOccurred())
			Expect(r.State).To(Equal(p2prelaymgr.StateInSync), r.Health)
		}
		reserve(a, relay)
		reserve(b, relay)
		Expect(reachViaRelay(devB, relay, b)).To(Succeed())

		// Tenant A knows the peer IDs of B's instance and device (an invite
		// carries them) and runs every admin operation it has on them.
		seq := time.Now().UnixNano()
		hostile := func(op string, ids ...peer.ID) (relayproto.Response, error) {
			seq++
			ps := make([]relayproto.Peer, 0, len(ids))
			for _, id := range ids {
				ps = append(ps, relayproto.Peer{ID: id.String()})
			}
			return relayproto.Call(ctx10(), a.host.Libp2p(), relay.h.ID(), relayproto.Request{Op: op, Seq: seq, Peers: ps})
		}
		_, err := hostile(relayproto.OpAdd, b.host.ID())
		Expect(err).To(MatchError(ContainSubstring("not available")))
		_, err = hostile(relayproto.OpAdd, devB.ID())
		Expect(err).To(MatchError(ContainSubstring("not available")))
		_, err = hostile(relayproto.OpReplace, devA.ID(), b.host.ID(), devB.ID())
		Expect(err).ToNot(HaveOccurred())
		Expect(a.members(relay.id())).To(ConsistOf(devA.ID().String()))

		// A's device cannot open a circuit to B's instance.
		Expect(reachViaRelay(devA, relay, b)).ToNot(Succeed())
		Expect(isConnected(devA, b.host.Libp2p())).To(BeFalse())

		// Add and remove do not cut B's device off the relay.
		_, _ = hostile(relayproto.OpAdd, devB.ID())
		_, err = hostile(relayproto.OpRemove, devB.ID())
		Expect(err).ToNot(HaveOccurred())
		Expect(isConnected(devB, relay.h)).To(BeTrue())
		Consistently(func() bool { return isConnected(devB, relay.h) }).
			WithTimeout(time.Second).WithPolling(100 * time.Millisecond).Should(BeTrue())
		Expect(b.members(relay.id())).To(ConsistOf(devB.ID().String()))
		Expect(reachViaRelay(devB, relay, b)).To(Succeed())
	})

	It("refuses the token of another peer", func() {
		relay := newTestRelay(tokenCfg(iss, operator))
		// B presents a token that names the peer of A.
		stolen := credsFor(b, poolTenantA, time.Hour)
		stolen.forPeer = a.host.ID().String()
		mb := b.managerWith(nil, stolen, nil)
		r, err := mb.Add(ctx10(), relay.addr(), "", "")
		Expect(err).ToNot(HaveOccurred())
		Expect(r.State).To(Equal(p2prelaymgr.StateUnauthorised))
		Expect(relay.relay.Status().Admins).To(Equal(1), "only the operator")
		Expect(b.members(relay.id())).To(BeEmpty())
		Expect(mb.RegisterPass(ctx10(), relay.id(), "pass-of-the-thief", time.Minute)).ToNot(Succeed())
		Expect(relay.relay.Status().Passes).To(BeZero())
	})

	It("drops the devices when the token expires and refuses a pass redeemed after", func() {
		relay := newTestRelay(tokenCfg(iss, operator))
		c := credsFor(a, poolTenantA, 6*time.Second)
		// The loop is not started: nothing renews the enrolment.
		m := a.managerWith(nil, c, nil)
		dev := newDevice()
		a.setPaired(dev.ID().String())
		r, err := m.Add(ctx10(), relay.addr(), "", "")
		Expect(err).ToNot(HaveOccurred())
		Expect(r.State).To(Equal(p2prelaymgr.StateInSync), r.Health)
		reserve(a, relay)
		Expect(m.RegisterPass(ctx10(), relay.id(), "pass-one-before", time.Hour)).To(Succeed())
		Expect(m.RegisterPass(ctx10(), relay.id(), "pass-two-after", time.Hour)).To(Succeed())

		Expect(reachViaRelay(dev, relay, a)).To(Succeed())
		late := newDevice()
		Expect(redeem(late, relay, "pass-one-before")).To(Succeed())
		Expect(isConnected(dev, relay.h)).To(BeTrue())

		// After the expiry the relay drops the member, the pending device and
		// the admin.
		Eventually(func() bool { return isConnected(dev, relay.h) || isConnected(late, relay.h) }).
			WithTimeout(20 * time.Second).WithPolling(200 * time.Millisecond).Should(BeFalse())
		Eventually(func() int { return relay.relay.Status().Admins }).WithTimeout(5 * time.Second).Should(Equal(1))

		after := newDevice()
		Expect(redeem(after, relay, "pass-two-after")).ToNot(Succeed())
		st := relay.relay.Status()
		Expect(st.Pending).To(BeZero())
		Expect(st.Members).To(BeZero())
		Expect(st.Passes).To(BeZero())
		Expect(reachViaRelay(after, relay, a)).ToNot(Succeed())
	})

	It("keeps the circuit when the enrolment is renewed before the expiry", func() {
		relay := newTestRelay(tokenCfg(iss, operator))
		c := credsFor(a, poolTenantA, 6*time.Second)
		m := a.managerWith(nil, c, nil)
		dev := newDevice()
		a.setPaired(dev.ID().String())
		_, err := m.Add(ctx10(), relay.addr(), "", "")
		Expect(err).ToNot(HaveOccurred())
		Expect(m.Start(ctx10())).To(Succeed())
		reserve(a, relay)
		Expect(reachViaRelay(dev, relay, a)).To(Succeed())

		// Well past the first expiry. The loop renews at about half the
		// lifetime, so the tenant is still there.
		Eventually(func() int { return len(c.tokens()) }).WithTimeout(20 * time.Second).Should(BeNumerically(">=", 3))
		time.Sleep(7 * time.Second)
		Expect(relay.relay.Status().Admins).To(Equal(2))
		Expect(isConnected(dev, relay.h)).To(BeTrue())
		Expect(stateOf(m, relay.id())).To(Equal(p2prelaymgr.StateInSync))
		Expect(a.members(relay.id())).To(ConsistOf(dev.ID().String()))
		fresh := newDevice()
		a.setPaired(dev.ID().String(), fresh.ID().String())
		m.PeerAdded(fresh.ID().String())
		Eventually(func() []string { return a.members(relay.id()) }).WithTimeout(10 * time.Second).Should(ConsistOf(dev.ID().String(), fresh.ID().String()))
		Expect(reachViaRelay(fresh, relay, a)).To(Succeed())
	})

	It("checks the token at the second: one second before exp passes, one second after fails", func() {
		base := time.Unix(1_900_000_000, 0)
		exp := base.Add(time.Hour)
		tok, err := relaytoken.Sign(iss.priv, relaytoken.Claims{
			Issuer: "example.test", KeyID: "k1", Tenant: "t", Peer: a.host.ID().String(),
			IssuedAt: base, Expires: exp,
		})
		Expect(err).ToNot(HaveOccurred())
		skew := p2prelay.DefaultSkew

		_, err = iss.keys.Verify(tok, exp.Add(-time.Second), skew)
		Expect(err).ToNot(HaveOccurred())
		_, err = iss.keys.Verify(tok, exp.Add(time.Second), skew)
		Expect(err).To(MatchError(relaytoken.ErrExpired))
		_, err = iss.keys.Verify(tok, exp, skew)
		Expect(err).To(MatchError(relaytoken.ErrExpired), "the expiry is exact, the skew does not extend it")
		// The issue time may lie in the future by the skew and not more.
		_, err = iss.keys.Verify(tok, base.Add(-skew+time.Second), skew)
		Expect(err).ToNot(HaveOccurred())
		_, err = iss.keys.Verify(tok, base.Add(-skew-time.Second), skew)
		Expect(err).To(MatchError(relaytoken.ErrNotYetValid))
	})

	It("applies the same bounds at a real relay", func() {
		relay := newTestRelay(tokenCfg(iss, operator))
		try := func(s *server, iat, exp time.Duration) p2prelaymgr.Relay {
			c := &fixedCreds{tokens: map[string]string{relay.id(): iss.mint(s.host.ID().String(), "t-"+s.host.ID().String()[:8], iat, exp)}}
			r, err := s.managerWith(nil, c, nil).Add(ctx10(), relay.addr(), "", "")
			ExpectWithOffset(1, err).ToNot(HaveOccurred())
			return r
		}
		// Issued ten minutes ahead: beyond the skew of two minutes.
		Expect(try(newServer(), 10*time.Minute, time.Hour).State).To(Equal(p2prelaymgr.StateUnauthorised))
		// Expired one second ago.
		Expect(try(newServer(), -time.Hour, -time.Second).State).To(Equal(p2prelaymgr.StateUnauthorised))
		// Issued one minute ahead, inside the skew, and valid for a while.
		Expect(try(newServer(), time.Minute, time.Hour).State).To(Equal(p2prelaymgr.StateInSync))
		// Ten seconds to live: valid now.
		Expect(try(newServer(), -time.Minute, 10*time.Second).State).To(Equal(p2prelaymgr.StateInSync))
	})

	It("keeps tenants and their members over a relay restart", func() {
		relay := newTestRelay(tokenCfg(iss, operator))
		c := credsFor(a, poolTenantA, time.Hour)
		m := a.managerWith(nil, c, nil)
		dev := newDevice()
		a.setPaired(dev.ID().String())
		r, err := m.Add(ctx10(), relay.addr(), "", "")
		Expect(err).ToNot(HaveOccurred())
		Expect(r.State).To(Equal(p2prelaymgr.StateInSync), r.Health)

		relay.restart(false)

		// No new enrolment and no loop: only the saved state speaks.
		Expect(relay.relay.Status().Admins).To(Equal(2))
		Eventually(func() []string { return a.members(relay.id()) }).WithTimeout(10 * time.Second).Should(ConsistOf(dev.ID().String()))
		reserve(a, relay)
		Expect(reachViaRelay(dev, relay, a)).To(Succeed())
	})

	It("sends no enrol and no token bytes to a relay without a credential", func() {
		withCred := newTestRelay(tokenCfg(iss, operator))
		without := newFakeRelay(true, newFakeClock())
		c := credsFor(a, poolTenantA, time.Hour)
		// The source holds a token for the first relay only.
		only := &relayOnlyCreds{inner: c, relayID: withCred.id()}
		m := a.managerWith(nil, only, nil)
		r, err := m.Add(ctx10(), withCred.addr(), "", "")
		Expect(err).ToNot(HaveOccurred())
		Expect(r.State).To(Equal(p2prelaymgr.StateInSync), r.Health)
		r, err = m.Add(ctx10(), without.addr(), "", "")
		Expect(err).ToNot(HaveOccurred())
		Expect(r.State).To(Equal(p2prelaymgr.StateInSync))
		Expect(without.enrolCount()).To(Equal(0))
		Expect(without.received()).ToNot(BeEmpty(), "the admin calls did arrive")
		for _, tok := range c.tokens() {
			Expect(string(without.received())).ToNot(ContainSubstring(tok))
		}
	})

	It("leaves a manager without a credential as it was, and shows no_tokens for a relay of version 1", func() {
		relay := newTestRelay(tokenCfg(iss, operator))
		// A manager without a credential source: the token relay shuts it out.
		plain := a.manager(nil, false)
		r, err := plain.Add(ctx10(), relay.addr(), "", "")
		Expect(err).ToNot(HaveOccurred())
		Expect(r.State).To(BeElementOf(p2prelaymgr.StateDenied, p2prelaymgr.StateUnauthorised, p2prelaymgr.StateNotAdmin), r.Health)
		Expect(relay.relay.Status().Admins).To(Equal(1))
		Expect(relay.relay.Status().Members).To(BeZero())

		// A manager with a credential, against a relay that takes no tokens.
		v1 := newTestRelay(gatedCfg(b.host.ID()))
		c := credsFor(b, poolTenantB, time.Hour)
		r, err = b.managerWith(nil, c, nil).Add(ctx10(), v1.addr(), "", "")
		Expect(err).ToNot(HaveOccurred())
		Expect(r.State).To(Equal(p2prelaymgr.StateNoTokens))
		// The bytes a version 1 relay receives hold no token.
		old := newFakeRelay(false, newFakeClock())
		r, err = b.managerWith(nil, c, nil).Add(ctx10(), old.addr(), "", "")
		Expect(err).ToNot(HaveOccurred())
		Expect(r.State).To(Equal(p2prelaymgr.StateNoTokens))
		Expect(old.enrolCount()).To(BeZero())
		for _, tok := range c.tokens() {
			Expect(string(old.received())).ToNot(ContainSubstring(tok))
		}
	})

	It("keeps the token out of the logs, the status answers and the invite link", func() {
		relay := newTestRelay(tokenCfg(iss, operator))
		c := credsFor(a, poolTenantA, time.Hour)
		m := a.managerWith(nil, c, nil)
		dev := newDevice()
		a.setPaired(dev.ID().String())
		r, err := m.Add(ctx10(), relay.addr(), "", "")
		Expect(err).ToNot(HaveOccurred())
		Expect(r.State).To(Equal(p2prelaymgr.StateInSync), r.Health)
		reserve(a, relay)
		// A refused token goes through the logs of the relay as well.
		bad := credsFor(b, poolTenantB, time.Hour)
		bad.forPeer = a.host.ID().String()
		_, err = b.managerWith(nil, bad, nil).Add(ctx10(), relay.addr(), "", "")
		Expect(err).ToNot(HaveOccurred())
		chk, err := m.Check(ctx10(), relay.id())
		Expect(err).ToNot(HaveOccurred())

		reg := p2prelaymgr.NewPassRegistrar(m)
		pass, err := reg.RegisterPass(ctx10(), p2ppair.PassRequest{Relay: p2ppair.Relay{ID: relay.id()}, InviteID: "inv-e2e", TTL: time.Minute})
		Expect(err).ToNot(HaveOccurred())
		link := (&p2ppair.Link{
			V: 1, Kind: p2ppair.Kind("device"), Peer: a.host.ID(), Code: "code", Expires: time.Now().Add(time.Hour),
			Relays: []peer.AddrInfo{{ID: relay.h.ID(), Addrs: relay.h.Addrs()}}, Pass: pass,
		}).String()

		lst, err := json.Marshal(m.List())
		Expect(err).ToNot(HaveOccurred())
		chkJSON, err := json.Marshal(chk)
		Expect(err).ToNot(HaveOccurred())
		st, err := json.Marshal(relay.relay.Status())
		Expect(err).ToNot(HaveOccurred())
		remote, err := relayproto.Call(ctx10(), a.host.Libp2p(), relay.h.ID(), relayproto.Request{Op: relayproto.OpStatus})
		Expect(err).ToNot(HaveOccurred())
		remoteJSON, err := json.Marshal(remote)
		Expect(err).ToNot(HaveOccurred())

		tokens := append(c.tokens(), bad.tokens()...)
		Expect(tokens).ToNot(BeEmpty())
		for _, tok := range tokens {
			// A slice of the signature part is enough to be unique.
			for name, text := range map[string]string{
				"logs": logs.String(), "list": string(lst), "check": string(chkJSON), "status": string(st),
				"admin status": string(remoteJSON), "link": link, "pass": pass,
			} {
				Expect(text).ToNot(ContainSubstring(tok), fmt.Sprintf("the token is in the %s", name))
			}
		}
		Expect(logs.String()).ToNot(BeEmpty())
	})
})

// fixedCreds returns the token it holds for a relay.
type fixedCreds struct{ tokens map[string]string }

func (f *fixedCreds) RelayCredential(_ context.Context, relayID string) (string, bool) {
	t, ok := f.tokens[relayID]
	return t, ok
}

// relayOnlyCreds gives a token for one relay and none for any other.
type relayOnlyCreds struct {
	inner   *mintingCreds
	relayID string
}

func (r *relayOnlyCreds) RelayCredential(ctx context.Context, relayID string) (string, bool) {
	if relayID != r.relayID {
		return "", false
	}
	return r.inner.RelayCredential(ctx, relayID)
}

// isConnected reports whether a has a live connection to b.
func isConnected(a, b host.Host) bool {
	return a.Network().Connectedness(b.ID()) == network.Connected
}
