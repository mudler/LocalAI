package application

import (
	"fmt"
	"net"
	"os"
	"time"

	"github.com/mudler/LocalAI/core/services/remotes"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

var _ = Describe("saved P2P tunnel carrier policy", func() {
	It("does not contact the host relay when reconnecting without invite carriers after restart", func() {
		// The listener need not implement libp2p: even a failed TCP handshake
		// with this endpoint would disclose the reconnect to the relay.
		probe, err := net.Listen("tcp4", "127.0.0.1:0")
		Expect(err).NotTo(HaveOccurred())
		DeferCleanup(probe.Close)
		app := newP2PTestApp("connect", GinkgoT().TempDir(), nil)
		app.ApplicationConfig().P2PRelayOverrides = []string{fmt.Sprintf("/ip4/127.0.0.1/tcp/%d/p2p/%s", probe.Addr().(*net.TCPAddr).Port, hintPeer())}
		Expect(app.StartP2PNet()).To(Succeed())
		old, _ := app.p2p().runtime()
		tunnels := app.RemoteTunnels()
		tn := remotes.Tunnel{ID: "saved", Peer: hintPeer().String()}
		port, err := tunnels.Open(tn)
		Expect(err).NotTo(HaveOccurred())
		Expect(app.RestartP2PNet()).To(Succeed())
		fresh, _ := app.p2p().runtime()
		Expect(fresh.host).NotTo(BeIdenticalTo(old.host))
		c, err := net.DialTimeout("tcp4", fmt.Sprintf("127.0.0.1:%d", port), time.Second)
		Expect(err).NotTo(HaveOccurred())
		DeferCleanup(c.Close)
		Eventually(func() remotes.TunnelState { return tunnels.Status(tn.ID).State }, 5*time.Second).Should(Equal(remotes.TunnelDown))
		// Check the accept queue after the forwarder has exhausted its retries.
		Expect(probe.(*net.TCPListener).SetDeadline(time.Now().Add(100 * time.Millisecond))).To(Succeed())
		unexpected, err := probe.Accept()
		if unexpected != nil {
			_ = unexpected.Close()
		}
		Expect(err).To(MatchError(os.ErrDeadlineExceeded))
	})
})
