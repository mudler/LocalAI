package p2prelaymgr_test

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"sync"
	"time"

	"github.com/libp2p/go-libp2p"
	"github.com/libp2p/go-libp2p/core/host"
	"github.com/libp2p/go-libp2p/core/network"
	"github.com/libp2p/go-libp2p/core/peer"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/mudler/LocalAI/core/services/p2prelay/relayproto"
	"github.com/mudler/LocalAI/core/services/p2prelay/relaytoken"
	"github.com/mudler/LocalAI/core/services/p2prelaymgr"
)

// teeReader copies what it reads into a buffer, so a spec can look at every
// byte a fake relay received.
type teeReader struct {
	r  network.Stream
	fn func([]byte)
}

func (t teeReader) Read(p []byte) (int, error) {
	n, err := t.r.Read(p)
	if n > 0 {
		t.fn(p[:n])
	}
	return n, err
}

// fakeRelay speaks the relay protocols just enough for the manager: a status,
// a replace and, in token mode, the enrol stream.
type fakeRelay struct {
	h host.Host

	mu sync.Mutex
	// tokens is the Tokens flag of the status. Off makes a version 1 relay.
	tokens bool
	// closedToStrangers resets the admin stream of a peer that did not
	// enrol, as a relay in token mode does.
	closedToStrangers bool
	// accept is whether an enrol succeeds; lifetime is what it grants.
	accept bool
	// resetEnrol resets the enrol stream after the request, with no answer.
	resetEnrol bool
	lifetime   time.Duration
	// clock gives the expiry that the relay returns.
	clock *fakeClock

	enrolled map[peer.ID]bool
	members  []peer.ID
	enrols   []relayproto.EnrolRequest
	admin    []relayproto.Request
	replaces int
	raw      bytes.Buffer
}

func newFakeRelay(tokens bool, clock *fakeClock) *fakeRelay {
	h, err := libp2p.New(libp2p.ListenAddrStrings("/ip4/127.0.0.1/tcp/0"))
	Expect(err).ToNot(HaveOccurred())
	DeferCleanup(h.Close)
	f := &fakeRelay{h: h, tokens: tokens, accept: true, lifetime: time.Hour, clock: clock, enrolled: map[peer.ID]bool{}}
	h.SetStreamHandler(relayproto.AdminID, f.handleAdmin)
	if tokens {
		h.SetStreamHandler(relayproto.EnrolID, f.handleEnrol)
	}
	return f
}

func (f *fakeRelay) addr() string {
	return "/ip4/127.0.0.1/tcp/" + portOf(f.h) + "/p2p/" + f.h.ID().String()
}

func (f *fakeRelay) id() string { return f.h.ID().String() }

func (f *fakeRelay) record(b []byte) {
	f.mu.Lock()
	f.raw.Write(b)
	f.mu.Unlock()
}

func (f *fakeRelay) handleAdmin(s network.Stream) {
	defer func() { _ = s.Close() }()
	var req relayproto.Request
	if err := relayproto.Read(teeReader{s, f.record}, &req); err != nil {
		_ = s.Reset()
		return
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.admin = append(f.admin, req)
	if f.closedToStrangers && !f.enrolled[s.Conn().RemotePeer()] {
		_ = s.Reset()
		return
	}
	resp := relayproto.Response{V: req.V, OK: true, Admin: true}
	switch req.Op {
	case relayproto.OpReplace:
		f.replaces++
		f.members = nil
		for _, p := range req.Peers {
			id, err := peer.Decode(p.ID)
			Expect(err).ToNot(HaveOccurred())
			f.members = append(f.members, id)
		}
	case relayproto.OpStatus:
		resp.Status = &relayproto.Status{Mode: relayproto.ModeGated, Admins: 1, Tokens: f.tokens}
	}
	resp.Digest = relayproto.Digest(f.members)
	resp.Count = len(f.members)
	_ = relayproto.Write(s, resp)
}

func (f *fakeRelay) handleEnrol(s network.Stream) {
	defer func() { _ = s.Close() }()
	var req relayproto.EnrolRequest
	if err := relayproto.Read(teeReader{s, f.record}, &req); err != nil {
		_ = s.Reset()
		return
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.enrols = append(f.enrols, req)
	if f.resetEnrol {
		_ = s.Reset()
		return
	}
	if !f.accept {
		_ = relayproto.Write(s, relayproto.EnrolResponse{V: req.V, Err: "enrol refused"})
		return
	}
	f.enrolled[s.Conn().RemotePeer()] = true
	_ = relayproto.Write(s, relayproto.EnrolResponse{V: req.V, OK: true, ExpiresUnix: f.clock.Now().Add(f.lifetime).Unix()})
}

func (f *fakeRelay) set(fn func(f *fakeRelay)) {
	f.mu.Lock()
	defer f.mu.Unlock()
	fn(f)
}

func (f *fakeRelay) enrolCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.enrols)
}

func (f *fakeRelay) replaceCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.replaces
}

func (f *fakeRelay) received() []byte {
	f.mu.Lock()
	defer f.mu.Unlock()
	return bytes.Clone(f.raw.Bytes())
}

func portOf(h host.Host) string {
	return portFromAddrs(h)
}

type fakeClock struct {
	mu sync.Mutex
	t  time.Time
}

func newFakeClock() *fakeClock { return &fakeClock{t: time.Now()} }

func (c *fakeClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.t
}

func (c *fakeClock) Advance(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.t = c.t.Add(d)
}

// creds is a CredentialSource that records which relays asked.
type creds struct {
	mu     sync.Mutex
	tokens map[string]string
	asked  []string
}

func (c *creds) RelayCredential(_ context.Context, relayID string) (string, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.asked = append(c.asked, relayID)
	t, ok := c.tokens[relayID]
	return t, ok
}

func (s *server) managerWith(store p2prelaymgr.Store, c p2prelaymgr.CredentialSource, clock *fakeClock) p2prelaymgr.Manager {
	cfg := p2prelaymgr.Config{
		Host: s.host, Store: store, PairedPeers: s.pairedPeers, NodePeers: s.nodePeers, Credentials: c,
		Tick: 100 * time.Millisecond, SyncInterval: 300 * time.Millisecond, Retry: 100 * time.Millisecond,
	}
	if clock != nil {
		cfg.Now = clock.Now
	}
	m, err := p2prelaymgr.New(cfg)
	Expect(err).ToNot(HaveOccurred())
	DeferCleanup(m.Close)
	return m
}

var _ = Describe("Manager with enrolment tokens", func() {
	const secret = "tok.SECRET-ENROLMENT-TOKEN-bytes"
	var (
		srv   *server
		alice string
		clock *fakeClock
	)
	BeforeEach(func() {
		srv = newServer()
		alice = randomPeer()
		srv.setPaired(alice)
		clock = newFakeClock()
	})

	state := func(m p2prelaymgr.Manager, id string) string {
		for _, r := range m.List() {
			if r.ID == id {
				return r.State
			}
		}
		return ""
	}

	It("enrols once with the token of that relay, then syncs", func() {
		f := newFakeRelay(true, clock)
		f.set(func(f *fakeRelay) { f.closedToStrangers = true })
		c := &creds{tokens: map[string]string{f.id(): secret}}
		m := srv.managerWith(nil, c, clock)

		r, err := m.Add(ctx10(), f.addr(), "", "")
		Expect(err).ToNot(HaveOccurred())
		Expect(r.State).To(Equal(p2prelaymgr.StateInSync))
		Expect(f.enrolCount()).To(Equal(1))
		f.mu.Lock()
		Expect(f.enrols[0].Token).To(Equal(secret))
		f.mu.Unlock()
		Expect(f.replaceCount()).To(Equal(1))
		f.mu.Lock()
		Expect(f.members).To(ConsistOf(peerID(alice)))
		f.mu.Unlock()
	})

	It("sends version 2 once the status showed tokens", func() {
		f := newFakeRelay(true, clock)
		c := &creds{tokens: map[string]string{f.id(): secret}}
		m := srv.managerWith(nil, c, clock)
		_, err := m.Add(ctx10(), f.addr(), "", "")
		Expect(err).ToNot(HaveOccurred())
		f.mu.Lock()
		defer f.mu.Unlock()
		Expect(f.enrols).To(HaveLen(1))
		Expect(f.enrols[0].V).To(Equal(relayproto.Version))
	})

	It("sends no enrol and no token bytes to a relay without a credential", func() {
		withCred := newFakeRelay(true, clock)
		without := newFakeRelay(true, clock)
		c := &creds{tokens: map[string]string{withCred.id(): secret}}
		m := srv.managerWith(nil, c, clock)

		_, err := m.Add(ctx10(), withCred.addr(), "", "")
		Expect(err).ToNot(HaveOccurred())
		r, err := m.Add(ctx10(), without.addr(), "", "")
		Expect(err).ToNot(HaveOccurred())
		Expect(r.State).To(Equal(p2prelaymgr.StateInSync))
		Expect(without.enrolCount()).To(Equal(0))
		Expect(string(without.received())).ToNot(ContainSubstring(secret))
		Expect(without.replaceCount()).To(Equal(1))
		Expect(string(withCred.received())).To(ContainSubstring(secret))
	})

	It("shows unauthorised, skips the sync and does not hammer a relay that refuses the token", func() {
		f := newFakeRelay(true, clock)
		f.set(func(f *fakeRelay) { f.accept, f.closedToStrangers = false, true })
		c := &creds{tokens: map[string]string{f.id(): secret}}
		m := srv.managerWith(nil, c, clock)
		Expect(m.Start(ctx10())).To(Succeed())

		r, err := m.Add(ctx10(), f.addr(), "", "")
		Expect(err).ToNot(HaveOccurred())
		Expect(r.State).To(Equal(p2prelaymgr.StateUnauthorised))
		Expect(r.Health).ToNot(ContainSubstring(secret))
		Expect(f.replaceCount()).To(Equal(0))

		// The clock stands still, so the backoff never ends: a loop that
		// ticks every 100 ms and does not back off would try again and again.
		tries := f.enrolCount()
		Expect(tries).To(BeNumerically(">=", 1))
		Consistently(f.enrolCount).WithTimeout(time.Second).WithPolling(50 * time.Millisecond).Should(Equal(tries))
		Expect(f.replaceCount()).To(Equal(0))

		// Once the backoff is over, the loop tries again and gets in.
		f.set(func(f *fakeRelay) { f.accept = true })
		clock.Advance(time.Hour)
		Eventually(func() string { return state(m, f.id()) }).WithTimeout(10 * time.Second).Should(Equal(p2prelaymgr.StateInSync))
		Expect(f.replaceCount()).To(Equal(1))
	})

	It("does not show a relay that reset the enrolment as one that refused the token", func() {
		f := newFakeRelay(true, clock)
		f.set(func(f *fakeRelay) { f.resetEnrol, f.closedToStrangers = true, true })
		c := &creds{tokens: map[string]string{f.id(): secret}}
		m := srv.managerWith(nil, c, clock)
		r, err := m.Add(ctx10(), f.addr(), "", "")
		Expect(err).ToNot(HaveOccurred())
		Expect(f.enrolCount()).To(Equal(1))
		Expect(r.State).To(Equal(p2prelaymgr.StateUnreachable), r.Health)
		Expect(r.Health).ToNot(ContainSubstring("refused"))
		Expect(r.Health).ToNot(ContainSubstring(secret))
		// The next try gets in.
		f.set(func(f *fakeRelay) { f.resetEnrol = false })
		m.Resync()
		Eventually(func() string { return state(m, f.id()) }).WithTimeout(5 * time.Second).Should(Equal(p2prelaymgr.StateInSync))
	})

	It("renews at half the lifetime, keeps in_sync and writes no new set", func() {
		f := newFakeRelay(true, clock)
		c := &creds{tokens: map[string]string{f.id(): secret}}
		m := srv.managerWith(nil, c, clock)
		_, err := m.Add(ctx10(), f.addr(), "", "")
		Expect(err).ToNot(HaveOccurred())
		Expect(m.Start(ctx10())).To(Succeed())
		Expect(f.enrolCount()).To(Equal(1))

		clock.Advance(29 * time.Minute)
		Consistently(f.enrolCount).WithTimeout(700 * time.Millisecond).WithPolling(50 * time.Millisecond).Should(Equal(1))

		clock.Advance(2 * time.Minute)
		Eventually(f.enrolCount).WithTimeout(5 * time.Second).Should(Equal(2))
		Consistently(func() string { return state(m, f.id()) }, 800*time.Millisecond, 50*time.Millisecond).Should(Equal(p2prelaymgr.StateInSync))
		Expect(f.replaceCount()).To(Equal(1))
	})

	It("enrols again on Resync", func() {
		f := newFakeRelay(true, clock)
		c := &creds{tokens: map[string]string{f.id(): secret}}
		m := srv.managerWith(nil, c, clock)
		_, err := m.Add(ctx10(), f.addr(), "", "")
		Expect(err).ToNot(HaveOccurred())
		m.Resync()
		Eventually(f.enrolCount).WithTimeout(5 * time.Second).Should(Equal(2))
		Expect(state(m, f.id())).To(Equal(p2prelaymgr.StateInSync))
	})

	It("keeps the old enrolment and shows the error when a renewal is refused", func() {
		f := newFakeRelay(true, clock)
		c := &creds{tokens: map[string]string{f.id(): secret}}
		m := srv.managerWith(nil, c, clock)
		_, err := m.Add(ctx10(), f.addr(), "", "")
		Expect(err).ToNot(HaveOccurred())
		Expect(m.Start(ctx10())).To(Succeed())

		f.set(func(f *fakeRelay) { f.accept = false })
		clock.Advance(31 * time.Minute)
		Eventually(f.enrolCount).WithTimeout(5 * time.Second).Should(Equal(2))
		Eventually(func() string {
			for _, r := range m.List() {
				return r.Health
			}
			return ""
		}).WithTimeout(5 * time.Second).Should(ContainSubstring("renew"))
		Expect(state(m, f.id())).To(Equal(p2prelaymgr.StateInSync))

		// Once the enrolment has ended the relay is unauthorised.
		clock.Advance(40 * time.Minute)
		Eventually(func() string { return state(m, f.id()) }).WithTimeout(10 * time.Second).Should(Equal(p2prelaymgr.StateUnauthorised))
	})

	It("shows no_tokens for a version 1 relay when a credential exists, and skips it", func() {
		f := newFakeRelay(false, clock)
		c := &creds{tokens: map[string]string{f.id(): secret}}
		m := srv.managerWith(nil, c, clock)

		r, err := m.Add(ctx10(), f.addr(), "", "")
		Expect(err).ToNot(HaveOccurred())
		Expect(r.State).To(Equal(p2prelaymgr.StateNoTokens))
		Expect(f.replaceCount()).To(Equal(0))
		Expect(string(f.received())).ToNot(ContainSubstring(secret))
	})

	It("syncs a version 1 relay without a credential as before", func() {
		f := newFakeRelay(false, clock)
		m := srv.managerWith(nil, &creds{tokens: map[string]string{}}, clock)
		r, err := m.Add(ctx10(), f.addr(), "", "")
		Expect(err).ToNot(HaveOccurred())
		Expect(r.State).To(Equal(p2prelaymgr.StateInSync))
		Expect(f.replaceCount()).To(Equal(1))
	})

	It("keeps the token out of List, the store and the logs", func() {
		var logs bytes.Buffer
		captureLogs(&logs)

		f := newFakeRelay(true, clock)
		f.set(func(f *fakeRelay) { f.accept, f.closedToStrangers = false, true })
		c := &creds{tokens: map[string]string{f.id(): secret}}
		path := GinkgoT().TempDir() + "/relays.json"
		m := srv.managerWith(p2prelaymgr.NewFileStore(path), c, clock)
		_, err := m.Add(ctx10(), f.addr(), "", "")
		Expect(err).ToNot(HaveOccurred())
		f.set(func(f *fakeRelay) { f.accept = true })
		_, err = m.Sync(ctx10(), f.id())
		Expect(err).ToNot(HaveOccurred())

		b, err := json.Marshal(m.List())
		Expect(err).ToNot(HaveOccurred())
		Expect(string(b)).ToNot(ContainSubstring(secret))
		stored, err := readFile(path)
		Expect(err).ToNot(HaveOccurred())
		Expect(string(stored)).ToNot(ContainSubstring(secret))
		Expect(logs.String()).ToNot(ContainSubstring(secret))
	})
	It("enrols with a real relay in token mode and syncs the paired set", func() {
		pub, priv, err := ed25519.GenerateKey(rand.Reader)
		Expect(err).ToNot(HaveOccurred())
		cfg := gatedCfg(newServer().host.ID())
		cfg.IssuerKeys = relaytoken.KeySet{"k1": pub}
		relay := newTestRelay(cfg)
		now := time.Now()
		tok, err := relaytoken.Sign(priv, relaytoken.Claims{
			Issuer: "example.test", KeyID: "k1", Tenant: "t1", Peer: srv.host.ID().String(),
			IssuedAt: now.Add(-time.Minute), Expires: now.Add(time.Hour),
			MaxMembers: 5, MaxPasses: 2, MaxCircuits: 3, RateBPS: 1000,
		})
		Expect(err).ToNot(HaveOccurred())
		c := &creds{tokens: map[string]string{relay.id(): tok}}
		m := srv.managerWith(nil, c, nil)

		r, err := m.Add(ctx10(), relay.addr(), "", "")
		Expect(err).ToNot(HaveOccurred())
		Expect(r.State).To(Equal(p2prelaymgr.StateInSync), r.Health)
		Expect(srv.members(relay.id())).To(ConsistOf(alice))
	})
})
