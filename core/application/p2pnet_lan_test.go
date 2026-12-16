//go:build auth

package application

import (
	"bytes"
	"context"
	"net/http"
	"strconv"
	"time"

	p2papi "github.com/mudler/LocalAI/core/http/endpoints/p2p"
	"github.com/mudler/LocalAI/core/services/p2pnet"
	"github.com/mudler/LocalAI/core/services/p2ppair"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

var _ = Describe("LAN pairing on the P2P identity owner", func() {
	ctx := context.Background()
	nonces := func() ([]byte, []byte) { return bytes.Repeat([]byte{1}, 32), bytes.Repeat([]byte{2}, 32) }
	decision := func(p p2papi.LANPeer, yes bool) p2papi.LANDecision {
		return p2papi.LANDecision{PeerID: p.PeerID, SessionID: p.SessionID, Approve: &yes}
	}
	// Exercise the real share host without advertising the test on the LAN.
	enable := func(a *Application) *p2pRuntime {
		cfg := &a.ApplicationConfig().P2P
		cfg.DisableMDNS, cfg.LANPairing = false, true
		cfg.LANName = "desk"
		factory := a.p2p().newHost
		a.p2p().newHost = func(ctx context.Context, pc p2pnet.Config) (*p2pnet.Host, error) {
			Expect(pc.MDNS).To(BeTrue())
			if !cfg.LANPairing {
				Expect(pc.LANPair).To(BeNil())
			} else {
				Expect(pc.LANPair).NotTo(BeNil())
				Expect(pc.LANPair.Name).To(Equal("desk"))
			}
			pc.MDNS = false
			pc.LANPair = nil
			return factory(ctx, pc)
		}
		Expect(a.RestartP2PNet()).To(Succeed())
		rt, _ := a.p2p().runtime()
		return rt
	}

	It("requires both decisions and opens the existing HTTP transport in both directions", func() {
		a, _ := shareServer()
		b, _ := shareServer()
		x, y := enable(a), enable(b)
		na, nb := nonces()
		ca, fa, ok := x.lan.begin(x.host.ID(), y.host.ID(), "other", "1", "", na, nb)
		Expect(ok).To(BeTrue())
		cb, fb, ok := y.lan.begin(y.host.ID(), x.host.ID(), "desk", "2", "", nb, na)
		Expect(ok).To(BeTrue())
		sa, err := a.P2P().LAN(ctx)
		Expect(err).NotTo(HaveOccurred())
		sb, err := b.P2P().LAN(ctx)
		Expect(err).NotTo(HaveOccurred())
		Expect(sa.Peers).To(HaveLen(1))
		Expect(sb.Peers).To(HaveLen(1))
		Expect(sa.Peers[0].Words).To(HaveLen(4))
		Expect(sa.Peers[0].Words).To(Equal(sb.Peers[0].Words))
		Expect(a.P2P().DecideLAN(ctx, decision(sa.Peers[0], true))).To(Succeed())
		Expect(<-ca).To(BeTrue())
		Expect(a.P2P().ListDevices(ctx, "")).To(BeEmpty())
		Expect(a.P2P().DecideLAN(ctx, decision(sa.Peers[0], true))).To(MatchError(p2papi.ErrConflict))
		Expect(b.P2P().DecideLAN(ctx, decision(sb.Peers[0], true))).To(Succeed())
		Expect(<-cb).To(BeTrue())
		fa(true)
		fb(true)
		devices, err := a.P2P().ListDevices(ctx, "")
		Expect(err).NotTo(HaveOccurred())
		Expect(devices).To(HaveLen(1))
		Expect(devices[0].LANPaired).To(BeTrue())
		for from, to := range map[*p2pRuntime]*p2pRuntime{x: y, y: x} {
			c := from.host.HTTPClient(to.host.ID(), p2pnet.WithAddrs(to.host.Libp2p().Addrs()...))
			c.Timeout = 10 * time.Second
			code, body, err := get(c, to, "/api/models")
			Expect(err).NotTo(HaveOccurred())
			Expect(code).To(Equal(http.StatusOK))
			Expect(body).To(Equal("main"))
		}
		a.ApplicationConfig().P2P.LANPairing = false
		Expect(a.RestartP2PNet()).To(Succeed())
		state, err := a.P2P().LAN(ctx)
		Expect(err).NotTo(HaveOccurred())
		Expect(state.Enabled).To(BeFalse())
		Expect(a.P2P().ListDevices(ctx, "")).To(HaveLen(1))
		Expect(a.P2P().RevokeDevice(ctx, devices[0].ID, "admin")).To(Succeed())
	})

	It("rejects stale approvals, resets words with a fresh nonce and limits repeated attempts", func() {
		a, _ := shareServer()
		x := enable(a)
		remote := hintPeer()
		na, nb := nonces()
		var previous p2papi.LANPeer
		for i := range p2ppair.MaxFailuresPerPeer {
			nb[0] = byte(i)
			ch, finish, ok := x.lan.begin(x.host.ID(), remote, "other", "1", "", na, nb)
			Expect(ok).To(BeTrue())
			state, err := a.P2P().LAN(ctx)
			Expect(err).NotTo(HaveOccurred())
			Expect(state.Peers).To(HaveLen(1))
			p := state.Peers[0]
			if i > 0 {
				Expect(p.Words).NotTo(Equal(previous.Words))
				Expect(a.P2P().DecideLAN(ctx, decision(previous, true))).To(MatchError(p2papi.ErrConflict))
			}
			yes := i%2 == 0
			Expect(a.P2P().DecideLAN(ctx, decision(p, yes))).To(Succeed())
			Expect(<-ch).To(Equal(yes))
			finish(false)
			previous = p
		}
		_, _, ok := x.lan.begin(x.host.ID(), remote, "other", "1", "", na, nb)
		Expect(ok).To(BeFalse())
		Expect(a.P2P().ListDevices(ctx, "")).To(BeEmpty())
	})

	It("caps the comparisons that wait for a decision per source and in total", func() {
		a, _ := shareServer()
		x := enable(a)
		na, nb := nonces()
		finishes := []func(bool){}
		begin := func(source string) bool {
			_, finish, ok := x.lan.begin(x.host.ID(), hintPeer(), "other", "1", source, na, nb)
			if ok {
				finishes = append(finishes, finish)
			}
			return ok
		}
		for range maxLANPendingPerSource {
			Expect(begin("192.168.1.2")).To(BeTrue())
		}
		Expect(begin("192.168.1.2")).To(BeFalse())
		for i := range maxLANPending - maxLANPendingPerSource {
			Expect(begin("192.168.2." + strconv.Itoa(i/maxLANPendingPerSource))).To(BeTrue())
		}
		Expect(begin("192.168.9.9")).To(BeFalse())
		state, err := a.P2P().LAN(ctx)
		Expect(err).NotTo(HaveOccurred())
		Expect(state.Peers).To(HaveLen(maxLANPending))
		finishes[0](false)
		Expect(begin("192.168.9.9")).To(BeTrue())
	})
})
