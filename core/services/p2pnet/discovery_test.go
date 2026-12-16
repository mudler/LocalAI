package p2pnet

import (
	"context"
	"path/filepath"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/libp2p/go-libp2p/core/network"
	"github.com/libp2p/go-libp2p/core/peer"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

type testPrompt struct {
	name, version string
	local, remote [32]byte
	approve       chan bool
	result        chan bool
}

func testLANConfig(name string, prompts chan testPrompt) *LANPairing {
	return &LANPairing{Name: name, Version: "v1", Begin: func(local, remote peer.ID, name, version, source string, a, b []byte) (<-chan bool, func(bool), bool) {
		prompt := testPrompt{name, version, [32]byte(a), [32]byte(b), make(chan bool, 1), make(chan bool, 1)}
		prompts <- prompt
		return prompt.approve, func(ok bool) { prompt.result <- ok }, true
	}}
}

func discoveryHost(cfg *LANPairing) *Host {
	GinkgoHelper()
	n, err := New(context.Background(), Config{
		IdentityPath: filepath.Join(GinkgoT().TempDir(), "key"),
		ListenAddrs:  []string{"/ip4/127.0.0.1/tcp/0"},
		LANPair:      cfg,
	})
	Expect(err).NotTo(HaveOccurred())
	DeferCleanup(n.Close)
	return n
}

var _ = Describe("LAN pairing", func() {
	It("keeps the protocol off without mDNS", func() {
		n := discoveryHost(testLANConfig("A", nil))
		Expect(n.lan).To(BeNil())
		Expect(n.h.Mux().Protocols()).NotTo(ContainElement(ProtoDiscovery))
	})

	It("only learns capable, unpaired LAN peers from DNS-SD", func() {
		a, b := discoveryHost(nil), discoveryHost(nil)
		if a.ID() < b.ID() {
			a, b = b, a
		}
		a.lan = newLANDiscovery(LANPairing{}, a.ID())
		service := lanMDNS{n: a}
		addr := mustAddr("/ip4/192.168.1.10/tcp/1000")
		txt := []string{"dnsaddr=" + addr.String() + "/p2p/" + b.ID().String(), "name=desk", "version=v1"}
		service.receive(txt)
		Expect(a.lan.matches(b.ID(), addr)).To(BeFalse())
		service.receive(append(txt, lanCapability))
		Expect(a.lan.matches(b.ID(), addr)).To(BeTrue())
		Expect(a.gate.AdmitConn(b.ID())).To(BeFalse())
		Expect(a.gate.AdmitStream(b.ID(), ProtoHTTP)).To(BeFalse())
	})

	It("requires both the authenticated ID and a recent direct LAN address", func() {
		l := newLANDiscovery(LANPairing{}, peer.ID("zzz"))
		id := peer.ID("device")
		a := mustAddr("/ip4/192.168.1.10/tcp/1000")
		Expect(l.matches(id, a)).To(BeFalse())
		Expect(l.remember(peer.AddrInfo{ID: id, Addrs: []Multiaddr{a}})).To(BeTrue())
		Expect(l.matches(id, mustAddr("/ip4/192.168.1.10/tcp/3000"))).To(BeTrue())
		Expect(l.matches(peer.ID("other"), a)).To(BeFalse())
		Expect(l.matches(id, mustAddr("/ip4/192.168.1.11/tcp/1000"))).To(BeFalse())
		Expect(l.matches(id, mustAddr("/ip4/192.168.1.10/tcp/1000/p2p-circuit"))).To(BeFalse())
		l.seen[id].expires = time.Now()
		Expect(l.matches(id, a)).To(BeFalse())
	})

	It("bounds the unpaired inbound connections a made-up advert can open", func() {
		l := newLANDiscovery(LANPairing{}, peer.ID("zzz"))
		dropped := 0
		l.dropLater = func(peer.ID) { dropped++ }
		advertise := func(id string, ip string) Multiaddr {
			a := mustAddr("/ip4/" + ip + "/tcp/1000")
			Expect(l.remember(peer.AddrInfo{ID: peer.ID(id), Addrs: []Multiaddr{a}})).To(BeTrue())
			return a
		}
		// A peer ID above ours never dials us, so it is never admitted.
		Expect(l.admit(peer.ID("zzzz"), advertise("zzzz", "192.168.1.20"))).To(BeFalse())
		// Without an advert there is no admission.
		Expect(l.admit(peer.ID("a0"), mustAddr("/ip4/192.168.1.20/tcp/1000"))).To(BeFalse())
		Expect(l.admit(peer.ID("a1"), advertise("a1", "192.168.1.20"))).To(BeTrue())
		Expect(l.admit(peer.ID("a2"), advertise("a2", "192.168.1.20"))).To(BeTrue())
		Expect(l.admit(peer.ID("a3"), advertise("a3", "192.168.1.20"))).To(BeFalse(), "per source address")
		Expect(dropped).To(Equal(2))
		for i := range maxUnpairedConns - 2 {
			ip := "192.168.2." + string(rune('1'+i))
			Expect(l.admit(peer.ID("b"+ip), advertise("b"+ip, ip))).To(BeTrue())
		}
		Expect(l.admit(peer.ID("c1"), advertise("c1", "192.168.3.1"))).To(BeFalse(), "in total")
		l.admitted[0].at = time.Now().Add(-2 * unpairedConnWindow)
		Expect(l.admit(peer.ID("c1"), advertise("c1", "192.168.3.1"))).To(BeTrue(), "the window moves on")
	})

	It("keeps TXT labels printable and within the device label byte limit", func() {
		name := lanLabel("\n" + strings.Repeat("猫", 30))
		Expect(utf8.ValidString(name)).To(BeTrue())
		Expect(name).To(Equal(strings.Repeat("猫", 21)))
	})

	DescribeTable("exchanges fresh nonces on a real libp2p stream", func(accept bool) {
		left, right := make(chan testPrompt, 1), make(chan testPrompt, 1)
		cfgA, cfgB := testLANConfig("A", left), testLANConfig("B", right)
		a, b := discoveryHost(cfgA), discoveryHost(cfgB)
		// Inject discovery after address validation: loopback is deliberately
		// excluded from LAN advertisements in production.
		a.lan, b.lan = newLANDiscovery(*cfgA, a.ID()), newLANDiscovery(*cfgB, b.ID())
		b.gate.(*Allowlist).AllowConn(a.ID())
		exchange := func(n *Host, s network.Stream) {
			if n.exchangeDiscovery(s, s.Conn().RemotePeer(), "127.0.0.1") {
				_ = s.Close()
			} else {
				_ = s.Reset()
			}
		}
		b.h.SetStreamHandler(ProtoDiscovery, func(s network.Stream) { exchange(b, s) })
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		Expect(a.h.Connect(ctx, peer.AddrInfo{ID: b.ID(), Addrs: b.h.Addrs()})).To(Succeed())
		s, err := a.h.NewStream(ctx, b.ID(), ProtoDiscovery)
		Expect(err).NotTo(HaveOccurred())
		go exchange(a, s)
		var x, y testPrompt
		Eventually(left, 5*time.Second).Should(Receive(&x))
		Eventually(right, 5*time.Second).Should(Receive(&y))
		Expect(x.name).To(Equal("B"))
		Expect(y.name).To(Equal("A"))
		Expect(x.version).To(Equal("v1"))
		Expect(x.local).To(Equal(y.remote))
		Expect(y.local).To(Equal(x.remote))
		Expect(x.local).NotTo(Equal(y.local))
		Expect(b.gate.AdmitStream(a.ID(), ProtoHTTP)).To(BeFalse())
		Expect(b.gate.AdmitStream(a.ID(), ProtoTunnelInference)).To(BeFalse())
		x.approve <- true
		Consistently(x.result, 100*time.Millisecond).ShouldNot(Receive())
		y.approve <- accept
		Eventually(x.result, 5*time.Second).Should(Receive(Equal(accept)))
		Eventually(y.result, 5*time.Second).Should(Receive(Equal(accept)))
	}, Entry("persists only after both approve", true), Entry("clears both prompts on refusal", false))
})
