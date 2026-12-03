package application

import (
	"context"
	"os"
	"path/filepath"
	"sync/atomic"
	"time"

	sqlite "github.com/glebarez/sqlite"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"gorm.io/gorm"

	"github.com/mudler/LocalAI/core/config"
	"github.com/mudler/LocalAI/core/services/advisorylock"
	"github.com/mudler/LocalAI/core/services/p2pnet"
	"github.com/mudler/LocalAI/pkg/system"
)

// Two frontends that share a data path share identity.key, so they would run
// one peer ID. In distributed mode the second one must refuse to run P2P and
// say why.
var _ = Describe("P2P identity of frontends", func() {
	var (
		db   *gorm.DB
		data string
	)

	BeforeEach(func() {
		var err error
		db, err = gorm.Open(sqlite.Open(filepath.Join(GinkgoT().TempDir(), "cluster.db")), &gorm.Config{})
		Expect(err).ToNot(HaveOccurred())
		// The P2P host may still write below the data path while it stops.
		data, err = os.MkdirTemp("", "p2p-shared-data-*")
		Expect(err).ToNot(HaveOccurred())
		DeferCleanup(func() { _ = os.RemoveAll(data) })
	})

	start := func() *Application {
		ctx, cancel := context.WithCancel(context.Background())
		DeferCleanup(cancel)
		dir := GinkgoT().TempDir()
		st, err := system.GetSystemState(
			system.WithModelPath(filepath.Join(dir, "models")),
			system.WithBackendPath(filepath.Join(dir, "backends")),
		)
		Expect(err).ToNot(HaveOccurred())
		app, err := New(config.WithContext(ctx), config.WithSystemState(st), config.WithDataPath(data))
		Expect(err).ToNot(HaveOccurred())
		DeferCleanup(app.Shutdown)
		app.p2p().identityLockDB = func() *gorm.DB { return db }
		cfg := app.ApplicationConfig()
		cfg.P2P.Mode = string(config.P2PModeConnect)
		cfg.P2P.DisablePublicDHT = true
		cfg.P2P.DisableMDNS = true
		n := app.p2p()
		n.identityCheckInterval = 20 * time.Millisecond
		n.identityRetryBase = 20 * time.Millisecond
		return app
	}

	running := func(app *Application) bool {
		st, err := app.P2P().Status(context.Background())
		Expect(err).ToNot(HaveOccurred())
		return st.Running
	}

	It("refuses to run a peer identity that another frontend runs", func() {
		a, b := start(), start()
		b.p2p().identityRetryBase = time.Hour

		Expect(a.RestartP2PNet()).To(Succeed())
		err := b.RestartP2PNet()
		Expect(err).To(MatchError(ContainSubstring("another frontend already runs this peer identity")))
		status, err := b.P2P().Status(context.Background())
		Expect(err).ToNot(HaveOccurred())
		Expect(status.Running).To(BeFalse())
		Expect(status.Error).To(ContainSubstring("--p2p-identity"))

		// Once A stops, B can run the identity.
		a.StopP2PNet()
		Expect(b.RestartP2PNet()).To(Succeed())
	})

	It("takes the lock before the host starts", func() {
		a, b := start(), start()
		b.p2p().identityRetryBase = time.Hour
		Expect(a.RestartP2PNet()).To(Succeed())

		var started atomic.Int32
		newHost := b.p2p().newHost
		b.p2p().newHost = func(ctx context.Context, c p2pnet.Config) (*p2pnet.Host, error) {
			started.Add(1)
			return newHost(ctx, c)
		}
		Expect(b.RestartP2PNet()).ToNot(Succeed())
		Expect(started.Load()).To(BeZero(), "a host started with an identity another frontend runs")
	})

	It("starts on its own once the other frontend gives the identity up", func() {
		a, b := start(), start()
		Expect(a.RestartP2PNet()).To(Succeed())
		Expect(b.RestartP2PNet()).ToNot(Succeed())

		a.StopP2PNet()
		Eventually(func() bool { return running(b) }, 5*time.Second, 20*time.Millisecond).Should(BeTrue())
	})

	It("stops when it loses the lock, and starts again once it can take it", func() {
		a := start()
		var lost atomic.Bool
		a.p2p().verifyIdentityLock = func(l *advisorylock.HeldLock, ctx context.Context) bool {
			if lost.Load() {
				return false
			}
			return l.Verify(ctx)
		}
		Expect(a.RestartP2PNet()).To(Succeed())

		lost.Store(true)
		Eventually(func() bool { return running(a) }, 5*time.Second, 20*time.Millisecond).Should(BeFalse())
		st, err := a.P2P().Status(context.Background())
		Expect(err).ToNot(HaveOccurred())
		Expect(st.Error).To(ContainSubstring("lost the lock"))

		lost.Store(false)
		Eventually(func() bool { return running(a) }, 5*time.Second, 20*time.Millisecond).Should(BeTrue())
	})
})
