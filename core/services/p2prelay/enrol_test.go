package p2prelay_test

import (
	"crypto/ed25519"
	"crypto/rand"
	"time"

	"github.com/libp2p/go-libp2p/core/host"
	"github.com/libp2p/go-libp2p/core/protocol"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/mudler/LocalAI/core/services/p2prelay"
	"github.com/mudler/LocalAI/core/services/p2prelay/relayproto"
	"github.com/mudler/LocalAI/core/services/p2prelay/relaytoken"
)

var _ = Describe("relay enrolment", func() {
	const refused = "enrol refused"

	var (
		priv     ed25519.PrivateKey
		operator host.Host
		denied   map[string]bool
		r        *testRelay
		stranger host.Host
	)

	sign := func(p host.Host, tenant string, exp time.Duration, key ed25519.PrivateKey) string {
		now := time.Now()
		tok, err := relaytoken.Sign(key, relaytoken.Claims{
			Issuer: "example.test", KeyID: "k1", Tenant: tenant, Peer: p.ID().String(),
			IssuedAt: now.Add(-time.Minute), Expires: now.Add(exp),
			MaxMembers: 5, MaxPasses: 2, MaxCircuits: 3, RateBPS: 1000,
		})
		Expect(err).ToNot(HaveOccurred())
		return tok
	}

	enrol := func(h host.Host, req relayproto.EnrolRequest) (relayproto.EnrolResponse, error) {
		if err := connect(h, r); err != nil {
			return relayproto.EnrolResponse{}, err
		}
		s, err := h.NewStream(ctxT(10*time.Second), r.h.ID(), relayproto.EnrolID)
		if err != nil {
			return relayproto.EnrolResponse{}, err
		}
		defer func() { _ = s.Close() }()
		if err := relayproto.Write(s, req); err != nil {
			return relayproto.EnrolResponse{}, err
		}
		var resp relayproto.EnrolResponse
		err = relayproto.Read(s, &resp)
		return resp, err
	}

	BeforeEach(func() {
		var pub ed25519.PublicKey
		var err error
		pub, priv, err = ed25519.GenerateKey(rand.Reader)
		Expect(err).ToNot(HaveOccurred())
		operator = newPeer()
		denied = map[string]bool{}
		cfg := testConfig(false, operator)
		cfg.IssuerKeys = relaytoken.KeySet{"k1": pub}
		cfg.DenyTenants = func() map[string]bool { return denied }
		r = startRelay(cfg)
		stranger = newPeer()
	})

	It("enrols a stranger with a token for its own peer and makes it an admin", func() {
		resp, err := enrol(stranger, relayproto.EnrolRequest{V: relayproto.Version, Token: sign(stranger, "acme", time.Hour, priv)})
		Expect(err).ToNot(HaveOccurred())
		Expect(resp.OK).To(BeTrue(), resp.Err)
		Expect(resp.V).To(Equal(relayproto.Version))
		Expect(resp.ExpiresUnix).To(BeNumerically("~", time.Now().Add(time.Hour).Unix(), 5))
		out, err := call(stranger, r, relayproto.Request{V: relayproto.Version, Op: relayproto.OpStatus})
		Expect(err).ToNot(HaveOccurred())
		Expect(out.OK).To(BeTrue())
		Expect(out.Status).ToNot(BeNil())
		Expect(out.Status.Tokens).To(BeTrue())
		Expect(out.Status.Admins).To(Equal(2))
	})

	It("answers a version 1 request in version 1", func() {
		resp, err := enrol(stranger, relayproto.EnrolRequest{V: 1, Token: sign(stranger, "acme", time.Hour, priv)})
		Expect(err).ToNot(HaveOccurred())
		Expect(resp.OK).To(BeTrue())
		Expect(resp.V).To(Equal(1))
	})

	It("refuses every failure with the same text", func() {
		_, otherPriv, err := ed25519.GenerateKey(rand.Reader)
		Expect(err).ToNot(HaveOccurred())
		other := newPeer()
		denied["bad"] = true
		cases := map[string]relayproto.EnrolRequest{
			"another peer":   {V: 2, Token: sign(other, "acme", time.Hour, priv)},
			"expired":        {V: 2, Token: sign(stranger, "acme", -time.Second, priv)},
			"unknown key":    {V: 2, Token: sign(stranger, "acme", time.Hour, otherPriv)},
			"denied tenant":  {V: 2, Token: sign(stranger, "bad", time.Hour, priv)},
			"malformed":      {V: 2, Token: "not-a-token"},
			"oversize":       {V: 2, Token: string(make([]byte, 5000))},
			"future version": {V: 99, Token: sign(stranger, "acme", time.Hour, priv)},
		}
		for name, req := range cases {
			// A fresh peer per case, as the per-peer limit is not under test.
			h := newPeer()
			if name != "another peer" && name != "malformed" && name != "oversize" {
				// Tokens name the stranger, so use it for those cases.
				h = stranger
			}
			resp, err := enrol(h, req)
			Expect(err).ToNot(HaveOccurred(), name)
			Expect(resp.OK).To(BeFalse(), name)
			Expect(resp.Err).To(Equal(refused), name)
		}
		Expect(r.Status().Admins).To(Equal(1))
	})

	It("refuses a token that lives longer than the maximum lifetime of the relay", func() {
		resp, err := enrol(stranger, relayproto.EnrolRequest{V: 2, Token: sign(stranger, "acme", p2prelay.DefaultMaxTokenLife+time.Hour, priv)})
		Expect(err).ToNot(HaveOccurred())
		Expect(resp.OK).To(BeFalse())
		Expect(resp.Err).To(Equal(refused))
		Expect(r.Status().Admins).To(Equal(1))
	})

	It("refuses a peer after too many tries", func() {
		var last relayproto.EnrolResponse
		for range 8 {
			var err error
			last, err = enrol(stranger, relayproto.EnrolRequest{V: 2, Token: "x"})
			Expect(err).ToNot(HaveOccurred())
			Expect(last.Err).To(Equal(refused))
		}
		// Even a good token is refused once the limit is spent.
		resp, err := enrol(stranger, relayproto.EnrolRequest{V: 2, Token: sign(stranger, "acme", time.Hour, priv)})
		Expect(err).ToNot(HaveOccurred())
		Expect(resp.OK).To(BeFalse())
		Expect(resp.Err).To(Equal(refused))
	})

	It("counts unreadable and unsupported requests against the limit of a peer", func() {
		Expect(connect(stranger, r)).To(Succeed())
		garbage := func(raw []byte) {
			s, err := stranger.NewStream(ctxT(10*time.Second), r.h.ID(), relayproto.EnrolID)
			Expect(err).ToNot(HaveOccurred())
			defer func() { _ = s.Close() }()
			_, err = s.Write(raw)
			Expect(err).ToNot(HaveOccurred())
			Expect(s.CloseWrite()).To(Succeed())
			var resp relayproto.EnrolResponse
			Expect(relayproto.Read(s, &resp)).To(Succeed())
			Expect(resp.Err).To(Equal(refused))
		}
		for range 3 {
			garbage([]byte("\x05nope!"))
			// A length far over the cap of an enrolment.
			garbage([]byte{0x80, 0x80, 0x40})
		}
		for range 2 {
			resp, err := enrol(stranger, relayproto.EnrolRequest{V: 99, Token: "x"})
			Expect(err).ToNot(HaveOccurred())
			Expect(resp.Err).To(Equal(refused))
		}
		resp, err := enrol(stranger, relayproto.EnrolRequest{V: 2, Token: sign(stranger, "acme", time.Hour, priv)})
		Expect(err).ToNot(HaveOccurred())
		Expect(resp.OK).To(BeFalse(), "the tries of the peer are spent")
		Expect(resp.Err).To(Equal(refused))
	})

	It("refuses an address after too many tries from different peers", func() {
		refusedBy := 0
		for range 20 {
			h := newPeer()
			resp, err := enrol(h, relayproto.EnrolRequest{V: 2, Token: sign(h, "acme", time.Hour, priv)})
			Expect(err).ToNot(HaveOccurred())
			if !resp.OK {
				Expect(resp.Err).To(Equal(refused))
				refusedBy++
			}
		}
		Expect(refusedBy).To(BeNumerically(">", 0))
	})

	It("does not let a stranger open the admin stream in token mode", func() {
		Expect(connect(stranger, r)).To(Succeed())
		_, err := stranger.NewStream(ctxT(5*time.Second), r.h.ID(), relayproto.AdminID)
		if err == nil {
			// Some transports fail on first read instead of on open.
			s, _ := stranger.NewStream(ctxT(5*time.Second), r.h.ID(), relayproto.AdminID)
			_ = relayproto.Write(s, relayproto.Request{V: 2, Op: relayproto.OpStatus})
			var resp relayproto.Response
			err = relayproto.Read(s, &resp)
		}
		Expect(err).To(HaveOccurred())
	})

	It("does not register the protocol without issuer keys", func() {
		cfg := testConfig(false, operator)
		plain := startRelay(cfg)
		Expect(connect(operator, plain)).To(Succeed())
		protos, err := operator.Peerstore().SupportsProtocols(plain.h.ID(), protocol.ID(relayproto.EnrolID))
		Expect(err).ToNot(HaveOccurred())
		Expect(protos).To(BeEmpty())
		var _ = p2prelay.DefaultSkew
	})
})
