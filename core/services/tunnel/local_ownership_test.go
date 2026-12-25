package tunnel_test

import (
	"context"
	"errors"
	"io"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/mudler/LocalAI/core/services/cluster"
	"github.com/mudler/LocalAI/core/services/tunnel"
)

// A single frontend keeps the record of its tunnels in memory. The registry and
// the dialer must behave on it as they do on the table, with no database.
var _ = Describe("The tunnel registry of a single frontend", func() {
	var (
		ctx     context.Context
		own     *cluster.LocalOwnership
		tunnels *tunnel.Registry
		worker  *scriptedWorker
	)

	BeforeEach(func() {
		ctx = context.Background()
		own = cluster.NewLocalOwnership()
		tunnels = tunnel.NewRegistryOn(own, "frontend")
		worker = &scriptedWorker{}
		DeferCleanup(tunnels.Close)
	})

	attach := func() (int64, *tunnel.Session) {
		GinkgoHelper()
		front, back := sessionPair(tunnel.LaneInference)
		worker.serve(back)
		token, err := tunnels.Attach(ctx, "w1", tunnel.LaneInference, front)
		Expect(err).ToNot(HaveOccurred())
		return token, front
	}

	It("claims the tunnel, carries a stream to the worker, and records the departure", func() {
		token, _ := attach()
		Expect(tunnels.Holds("w1")).To(BeTrue())
		owner, _, err := own.Owner(ctx, "w1")
		Expect(err).ToNot(HaveOccurred())
		Expect(owner).To(Equal("frontend"))

		conn, err := tunnel.NewWorkerDialer(tunnels, nil).Dial(ctx, "w1", tunnel.StreamTagGRPC, "127.0.0.1:50051")
		Expect(err).ToNot(HaveOccurred())
		_, err = conn.Write([]byte("ping"))
		Expect(err).ToNot(HaveOccurred())
		got := make([]byte, 4)
		Expect(conn.SetReadDeadline(time.Now().Add(5 * time.Second))).To(Succeed())
		_, err = io.ReadFull(conn, got)
		Expect(err).ToNot(HaveOccurred())
		Expect(string(got)).To(Equal("ping"))
		Expect(conn.Close()).To(Succeed())
		Expect(worker.seen()).To(Equal([]workerRequest{{tunnel.StreamTagGRPC, "127.0.0.1:50051"}}))

		tunnels.Detach("w1", tunnel.LaneInference, token)
		Expect(tunnels.Holds("w1")).To(BeFalse())
		_, _, err = own.Owner(ctx, "w1")
		Expect(errors.Is(err, cluster.ErrNoConnection)).To(BeTrue(), "got %v", err)
		p, err := own.Presence(ctx, "w1", time.Minute)
		Expect(err).ToNot(HaveOccurred())
		Expect(p).To(Equal(cluster.PresenceReconnecting))
	})

	It("reports no route, and no absence, for a worker that holds no tunnel", func() {
		_, err := tunnel.NewWorkerDialer(tunnels, nil).Dial(ctx, "never", tunnel.StreamTagGRPC, "127.0.0.1:1")
		Expect(errors.Is(err, tunnel.ErrNoRoute)).To(BeTrue(), "got %v", err)
		Expect(errors.Is(err, cluster.ErrNoConnection)).To(BeFalse(), "an absence claim must not reach the caller: %v", err)
	})

	It("keeps the claim of a worker that dials again when the old session is detached", func() {
		oldToken, _ := attach()
		_, _ = attach()
		tunnels.Detach("w1", tunnel.LaneInference, oldToken)

		Expect(tunnels.Holds("w1")).To(BeTrue())
		p, err := own.Presence(ctx, "w1", time.Minute)
		Expect(err).ToNot(HaveOccurred())
		Expect(p).To(Equal(cluster.PresenceConnected))
	})
})
