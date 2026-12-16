package application

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"sync/atomic"
	"time"

	sqlite "github.com/glebarez/sqlite"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"gorm.io/gorm"

	"github.com/mudler/LocalAI/core/config"
	"github.com/mudler/LocalAI/core/services/advisorylock"
	"github.com/mudler/LocalAI/core/services/messaging"
	"github.com/mudler/LocalAI/core/services/p2pnet"
	"github.com/mudler/LocalAI/core/services/testutil"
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

	// startCluster is a frontend that also records the identities it runs.
	startCluster := func(instance string, bus *testutil.FakeBus) *Application {
		app := start()
		Expect(migrateP2POwners(context.Background(), db)).To(Succeed())
		app.p2p().cluster.Store(&p2pCluster{self: instance, store: newP2POwnerStore(db), bus: bus})
		return app
	}

	holder := func(app *Application) (string, string) {
		st, err := app.P2P().Status(context.Background())
		Expect(err).ToNot(HaveOccurred())
		rec, _, err := newP2POwnerStore(db).Lookup(context.Background(), st.PeerID)
		Expect(err).ToNot(HaveOccurred())
		return st.PeerID, rec.Instance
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
		Expect(err).To(MatchError(ContainSubstring("another frontend runs this peer identity")))
		status, err := b.P2P().Status(context.Background())
		Expect(err).ToNot(HaveOccurred())
		Expect(status.Running).To(BeFalse())
		Expect(status.Error).To(ContainSubstring("takes over when it stops"))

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

	It("records the frontend that runs the identity, and says when it releases it", func() {
		bus := testutil.NewFakeBus()
		var mu sync.Mutex
		var events []string
		_, err := messaging.SubscribeJSON(bus, messaging.SubjectP2POwnerChanged, func(e messaging.CacheInvalidateEvent) {
			mu.Lock()
			defer mu.Unlock()
			events = append(events, e.Op)
		})
		Expect(err).ToNot(HaveOccurred())
		seen := func() []string {
			mu.Lock()
			defer mu.Unlock()
			return slices.Clone(events)
		}
		a := startCluster("a", bus)
		Expect(a.RestartP2PNet()).To(Succeed())
		peer, by := holder(a)
		Expect(by).To(Equal("a"))
		Expect(seen()).To(Equal([]string{"claimed"}))

		a.StopP2PNet()
		rec, found, err := newP2POwnerStore(db).Lookup(context.Background(), peer)
		Expect(err).ToNot(HaveOccurred())
		Expect(found).To(BeTrue())
		Expect(rec.Instance).To(BeEmpty())
		Expect(seen()).To(Equal([]string{"claimed", "released"}))
	})

	It("takes over at once when the owner releases the identity", func() {
		bus := testutil.NewFakeBus()
		a, b := startCluster("a", bus), startCluster("b", bus)
		Expect(b.p2p().watchOwnerChanges()).To(Succeed())
		b.p2p().identityRetryBase = time.Hour
		Expect(a.RestartP2PNet()).To(Succeed())
		peer, _ := holder(a)
		Expect(b.RestartP2PNet()).ToNot(Succeed())

		a.StopP2PNet()
		Eventually(func() bool { return running(b) }, 10*time.Second, 20*time.Millisecond).Should(BeTrue())
		got, by := holder(b)
		Expect(got).To(Equal(peer))
		Expect(by).To(Equal("b"))
	})

	It("keeps the identity across a restart of the owner", func() {
		bus := testutil.NewFakeBus()
		a, b := startCluster("a", bus), startCluster("b", bus)
		Expect(a.RestartP2PNet()).To(Succeed())
		Expect(b.RestartP2PNet()).ToNot(Succeed())
		for range 10 {
			Expect(a.RestartP2PNet()).To(Succeed())
			time.Sleep(30 * time.Millisecond)
			Expect(running(b)).To(BeFalse(), "the restart of the owner gave the identity away")
		}
		Expect(running(a)).To(BeTrue())
		_, by := holder(a)
		Expect(by).To(Equal("a"))
	})

	It("releases the identity when the owner turns P2P off or its start fails", func() {
		bus := testutil.NewFakeBus()
		a := startCluster("a", bus)
		Expect(a.RestartP2PNet()).To(Succeed())
		peer, _ := holder(a)
		a.p2p().newHost = func(context.Context, p2pnet.Config) (*p2pnet.Host, error) {
			return nil, errors.New("no socket")
		}
		Expect(a.RestartP2PNet()).To(MatchError("no socket"))
		rec, _, err := newP2POwnerStore(db).Lookup(context.Background(), peer)
		Expect(err).ToNot(HaveOccurred())
		Expect(rec.Instance).To(BeEmpty())

		b := startCluster("b", bus)
		Expect(b.RestartP2PNet()).To(Succeed(), "the lock was not released")
		b.ApplicationConfig().P2P.Mode = string(config.P2PModeOff)
		Expect(b.RestartP2PNet()).To(Succeed())
		rec, _, err = newP2POwnerStore(db).Lookup(context.Background(), peer)
		Expect(err).ToNot(HaveOccurred())
		Expect(rec.Instance).To(BeEmpty())
		a.p2p().newHost = p2pnet.New
		Expect(a.RestartP2PNet()).To(Succeed())
	})

	It("retries an identity in use at a fixed delay, and a database error with a growing one", func() {
		a, b := start(), start()
		Expect(a.RestartP2PNet()).To(Succeed())
		n := b.p2p()
		n.identityRetryBase = time.Minute
		delay := func() time.Duration {
			n.mu.Lock()
			defer n.mu.Unlock()
			return n.identityRetryDelay
		}
		again := func() {
			n.mu.Lock()
			defer n.mu.Unlock()
			Expect(n.startLocked(true, nil)).ToNot(Succeed())
		}
		Expect(b.RestartP2PNet()).ToNot(Succeed())
		again()
		again()
		Expect(delay()).To(Equal(time.Minute))

		n.tryIdentityLock = func(context.Context, *advisorylock.HeldLock) (bool, error) {
			return false, errors.New("the database is restarting")
		}
		again()
		again()
		Expect(delay()).To(BeNumerically(">", time.Minute))
	})

	// The relays hold what paired devices were told about, so they go with
	// the identity to the frontend that takes it over.
	It("takes over the relays of the identity with the identity", func() {
		relay := func(label string) config.P2PRelay {
			return config.P2PRelay{
				ID: "12D3KooWQ6jWKvb3LfQwPzbNxQmPqYGSmrW3Fq2PTSaAVoiBAJGm", Label: label,
				Addr: "/ip4/192.0.2.1/tcp/4001/p2p/12D3KooWQ6jWKvb3LfQwPzbNxQmPqYGSmrW3Fq2PTSaAVoiBAJGm",
			}
		}
		bus := testutil.NewFakeBus()
		a, b := startCluster("a", bus), startCluster("b", bus)
		relays := func(app *Application) []config.P2PRelay { return app.ApplicationConfig().P2P.Relays }
		move := func(from, to *Application) {
			from.ApplicationConfig().P2P.Mode = string(config.P2PModeOff)
			Expect(from.RestartP2PNet()).To(Succeed())
			to.ApplicationConfig().P2P.Mode = string(config.P2PModeConnect)
			Expect(to.RestartP2PNet()).To(Succeed())
		}
		Expect(a.RestartP2PNet()).To(Succeed())
		Expect(a.saveP2PRelays([]config.P2PRelay{relay("one")})).To(Succeed())
		move(a, b)
		Expect(relays(b)).To(Equal([]config.P2PRelay{relay("one")}))

		// A removal moves too: the relay does not come back.
		Expect(b.saveP2PRelays(nil)).To(Succeed())
		Expect(relays(a)).ToNot(BeEmpty())
		move(b, a)
		Expect(relays(a)).To(BeEmpty())

		// The frontend that ran it last keeps what was changed since.
		a.ApplicationConfig().P2P.Mode = string(config.P2PModeOff)
		Expect(a.RestartP2PNet()).To(Succeed())
		a.ApplicationConfig().P2P.Relays = []config.P2PRelay{relay("two")}
		a.ApplicationConfig().P2P.Mode = string(config.P2PModeConnect)
		Expect(a.RestartP2PNet()).To(Succeed())
		Expect(relays(a)).To(Equal([]config.P2PRelay{relay("two")}))

		// A startup override wins, and does not replace the stored list.
		b.ApplicationConfig().P2PRelayOverrides = []string{"none"}
		move(a, b)
		Expect(relays(b)).To(BeEmpty())
		b.ApplicationConfig().P2PRelayOverrides = nil
		move(b, a)
		Expect(relays(a)).To(Equal([]config.P2PRelay{relay("two")}))
	})

	// A frontend that forwards is in order: a settings change must not
	// report that P2P did not start there.
	It("does not report a settings change as failed on a frontend that forwards", func() {
		bus := testutil.NewFakeBus()
		a, b := startCluster("a", bus), startCluster("b", bus)
		Expect(a.RestartP2PNet()).To(Succeed())
		base := b.CaptureLiveSettingsBaseline()
		peers := []string{"/ip4/127.0.0.1/tcp/1/p2p/12D3KooWQ6jWKvb3LfQwPzbNxQmPqYGSmrW3Fq2PTSaAVoiBAJGm"}
		_, err := b.ApplyLiveSettings(config.RuntimeSettings{P2PBootstrapPeers: &peers}, base)
		Expect(err).ToNot(HaveOccurred())
	})
})
