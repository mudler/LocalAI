package application

import (
	"context"
	"errors"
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
		n := a.p2p()
		// The check fails once, as when the database session ends.
		var lose atomic.Bool
		n.verifyIdentityLock = func(l *advisorylock.HeldLock, ctx context.Context) bool {
			if lose.CompareAndSwap(true, false) {
				return false
			}
			return l.Verify(ctx)
		}
		lostWith := make(chan string, 1)
		n.onIdentityLockLost = func(lastErr string) { lostWith <- lastErr }
		Expect(a.RestartP2PNet()).To(Succeed())

		lose.Store(true)
		Eventually(lostWith, 5*time.Second).Should(Receive(ContainSubstring("lost the lock")))
		Eventually(func() bool { return running(a) }, 5*time.Second, 20*time.Millisecond).Should(BeTrue())
	})

	// The lock is in the database, which can restart: P2P must come back
	// once it is reachable, not stay off, and say why while it waits.
	It("keeps trying while the database cannot take the lock, and says why", func() {
		a := start()
		n := a.p2p()
		var failures atomic.Int32
		failures.Store(3)
		n.tryIdentityLock = func(ctx context.Context, l *advisorylock.HeldLock) (bool, error) {
			if failures.Add(-1) >= 0 {
				return false, errors.New("the database is restarting")
			}
			return l.TryAcquire(ctx)
		}
		n.identityRetryBase = time.Hour
		Expect(a.RestartP2PNet()).To(MatchError(ContainSubstring("the database is restarting")))
		st, err := a.P2P().Status(context.Background())
		Expect(err).ToNot(HaveOccurred())
		Expect(st.Error).To(ContainSubstring("the database is restarting"))

		n.mu.Lock()
		retrying := n.identityRetry != nil
		n.mu.Unlock()
		Expect(retrying).To(BeTrue(), "no retry is scheduled")

		n.mu.Lock()
		n.identityRetryBase = 20 * time.Millisecond
		n.identityRetryDelay = 0
		n.identityRetry.Reset(time.Millisecond)
		n.mu.Unlock()
		Eventually(func() bool { return running(a) }, 5*time.Second, 20*time.Millisecond).Should(BeTrue())
	})
})
