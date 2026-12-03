package application

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"sync/atomic"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"gorm.io/driver/sqlite"
	"gorm.io/gorm"

	"github.com/mudler/LocalAI/core/config"
	"github.com/mudler/LocalAI/core/services/clustersettings"
	"github.com/mudler/LocalAI/core/services/testutil"
	"github.com/mudler/LocalAI/pkg/system"
)

// Every frontend of a cluster must run the same memory settings: the cluster
// document, then the built-in default. Neither the runtime_settings.json of a
// frontend nor its env may make one frontend differ from another.
var _ = Describe("Cluster memory settings on several frontends", func() {
	var (
		ctx   context.Context
		bus   *testutil.FakeBus
		store *clustersettings.DBStore
	)

	BeforeEach(func() {
		var cancel context.CancelFunc
		ctx, cancel = context.WithCancel(context.Background())
		DeferCleanup(cancel)
		bus = testutil.NewFakeBus()
		db, err := gorm.Open(sqlite.Open(filepath.Join(GinkgoT().TempDir(), "cluster.db")), &gorm.Config{})
		Expect(err).ToNot(HaveOccurred())
		store, err = clustersettings.NewDBStore(db)
		Expect(err).ToNot(HaveOccurred())
	})

	// newFrontend starts a frontend whose runtime_settings.json holds file and
	// whose env sets env.
	newFrontend := func(file string, env ...config.AppOption) *Application {
		dir := GinkgoT().TempDir()
		Expect(os.WriteFile(filepath.Join(dir, "runtime_settings.json"), []byte(file), 0o600)).To(Succeed())
		st, err := system.GetSystemState(
			system.WithModelPath(filepath.Join(dir, "models")),
			system.WithBackendPath(filepath.Join(dir, "backends")),
		)
		Expect(err).ToNot(HaveOccurred())
		opts := append([]config.AppOption{
			config.WithContext(ctx), config.WithSystemState(st), config.WithDynamicConfigDir(dir),
		}, env...)
		app, err := New(opts...)
		Expect(err).ToNot(HaveOccurred())
		Expect(app.StartClusterSettings(ctx, bus, store)).To(Succeed())
		DeferCleanup(func() { _ = app.ClusterSettings().Close() })
		return app
	}

	It("gives the same effective policy on frontends with different files and env", func() {
		a := newFrontend(`{"size_aware_eviction": true, "max_active_backends": 7}`,
			config.SetMaxActiveBackends(2))
		b := newFrontend(`{"force_eviction_when_busy": true, "lru_eviction_max_retries": 3}`,
			config.SetMaxActiveBackends(5), config.DisableModelSwap)

		pa, pb := a.ClusterMemoryPolicy(), b.ClusterMemoryPolicy()

		Expect(pa).To(Equal(pb))
		Expect(pa.MaxActiveBackends).To(Equal(2), "the first frontend seeded the limit")
		Expect(pa.ModelSwap).To(BeFalse(), "a key the document lacked comes from the env of a later frontend")
		Expect(pa.SizeAwareEviction).To(BeFalse(), "a frontend's file does not apply in distributed mode")
		Expect(pa.ForceEvictionWhenBusy).To(BeFalse(), "a frontend's file does not apply in distributed mode")
		Expect(pa.LRUMaxRetries).To(Equal(config.DefaultRuntimeBaseline().LRUEvictionMaxRetries))
	})

	It("resolves a key the document lacks to the default, not to a local value", func() {
		a := newFrontend(`{}`, config.SetMaxActiveBackends(2))
		b := newFrontend(`{}`)
		// A local value that is neither in the document nor in the env of
		// the frontend at its start (a stale apply of an old document).
		b.ApplicationConfig().SizeAwareEviction = true

		_, _, err := a.ClusterSettings().UpdateMemory(ctx, config.RuntimeSettings{ModelSwap: new(false)}, nil, "admin")
		Expect(err).ToNot(HaveOccurred())

		Expect(b.ClusterMemoryPolicy()).To(Equal(a.ClusterMemoryPolicy()))
		Expect(b.ApplicationConfig().SizeAwareEviction).To(BeFalse())
	})
})

var _ = Describe("Startup settings in distributed mode", func() {
	It("does not take the memory settings from runtime_settings.json", func() {
		dir := GinkgoT().TempDir()
		Expect(os.WriteFile(filepath.Join(dir, "runtime_settings.json"),
			[]byte(`{"max_active_backends": 4, "model_swap": false, "threads": 3}`), 0o600)).To(Succeed())
		opts := config.NewApplicationConfig(config.WithDynamicConfigDir(dir))
		opts.Distributed.Enabled = true

		loadRuntimeSettingsFromFile(opts)

		Expect(opts.MaxActiveBackends).To(Equal(0))
		Expect(opts.ModelSwapEnabled()).To(BeTrue())
		Expect(opts.Threads).To(Equal(3), "the other settings still load from the file")
	})

	// Before its first join a frontend keeps the cluster-wide settings of
	// its file until the cluster settings attach: the defaults could be
	// looser. Once it has joined it runs the cached cluster document.
	It("takes the cluster-wide settings from the file only before the first join", func() {
		dir := GinkgoT().TempDir()
		Expect(os.WriteFile(filepath.Join(dir, "runtime_settings.json"),
			[]byte(`{"api_keys": ["sk-file"], "chats_host_exec": "off"}`), 0o600)).To(Succeed())
		opts := config.NewApplicationConfig(config.WithDynamicConfigDir(dir))
		opts.Distributed.Enabled = true
		loadRuntimeSettingsFromFile(opts)
		Expect(opts.ApiKeys).To(ContainElement("sk-file"))
		Expect(opts.ChatSelectionSnapshot().HostExec).To(Equal("off"))

		Expect(opts.WriteClusterSettingsCache(config.RuntimeSettings{ApiKeys: &[]string{"sk-cluster"}})).To(Succeed())
		opts = config.NewApplicationConfig(config.WithDynamicConfigDir(dir))
		opts.Distributed.Enabled = true
		loadRuntimeSettingsFromFile(opts)
		Expect(opts.ApiKeys).To(ConsistOf("sk-cluster"))
		Expect(opts.ChatSelectionSnapshot().HostExec).ToNot(Equal("off"))
	})

	// A flag or variable given explicitly, even at the default value, is a
	// floor the cached cluster document cannot lower either.
	It("keeps an explicit stricter value over the cache", func() {
		dir := GinkgoT().TempDir()
		opts := config.NewApplicationConfig(config.WithDynamicConfigDir(dir),
			config.WithExplicitSettings("csrf", "automations_skip_approvals"))
		Expect(opts.WriteClusterSettingsCache(config.RuntimeSettings{CSRF: new(true), AutomationsSkipApprovals: new(true)})).To(Succeed())
		opts.Distributed.Enabled = true
		loadRuntimeSettingsFromFile(opts)
		Expect(opts.DisableCSRF).To(BeFalse())
		Expect(opts.AutomationsSkipApprovals).To(BeFalse())
	})
})

// A frontend whose cluster settings cannot start (the database is not
// reachable yet) must try again, or it runs on its own settings for good.
var _ = Describe("Cluster settings start", func() {
	It("tries again until it attaches", func() {
		ctx, cancel := context.WithCancel(context.Background())
		DeferCleanup(cancel)
		db, err := gorm.Open(sqlite.Open(filepath.Join(GinkgoT().TempDir(), "cluster.db")), &gorm.Config{})
		Expect(err).ToNot(HaveOccurred())
		store, err := clustersettings.NewDBStore(db)
		Expect(err).ToNot(HaveOccurred())
		dir := GinkgoT().TempDir()
		st, err := system.GetSystemState(
			system.WithModelPath(filepath.Join(dir, "models")),
			system.WithBackendPath(filepath.Join(dir, "backends")),
		)
		Expect(err).ToNot(HaveOccurred())
		app, err := New(config.WithContext(ctx), config.WithSystemState(st), config.WithDynamicConfigDir(dir))
		Expect(err).ToNot(HaveOccurred())
		DeferCleanup(func() {
			if cs := app.ClusterSettings(); cs != nil {
				_ = cs.Close()
			}
		})

		var attempts atomic.Int32
		app.retryClusterSettings(ctx, func(ctx context.Context) error {
			if attempts.Add(1) < 3 {
				return errors.New("the database is not reachable")
			}
			return app.StartClusterSettings(ctx, testutil.NewFakeBus(), store)
		}, 10*time.Millisecond)

		Eventually(app.ClusterSettings, 5*time.Second, 10*time.Millisecond).ShouldNot(BeNil())
		Expect(attempts.Load()).To(Equal(int32(3)))
	})
})

// A seed that fails (the database goes away between the read and the
// write) must not leave the frontend on the defaults: its file's API keys
// would be dropped, and a cache written then would keep the file from being
// offered again.
var _ = Describe("Cluster settings seed", func() {
	var (
		ctx   context.Context
		store *clustersettings.DBStore
	)

	BeforeEach(func() {
		var cancel context.CancelFunc
		ctx, cancel = context.WithCancel(context.Background())
		DeferCleanup(cancel)
		db, err := gorm.Open(sqlite.Open(filepath.Join(GinkgoT().TempDir(), "cluster.db")), &gorm.Config{})
		Expect(err).ToNot(HaveOccurred())
		store, err = clustersettings.NewDBStore(db)
		Expect(err).ToNot(HaveOccurred())
	})

	newApp := func(dir string) *Application {
		st, err := system.GetSystemState(
			system.WithModelPath(filepath.Join(dir, "models")),
			system.WithBackendPath(filepath.Join(dir, "backends")),
		)
		Expect(err).ToNot(HaveOccurred())
		app, err := New(config.WithContext(ctx), config.WithSystemState(st), config.WithDynamicConfigDir(dir))
		Expect(err).ToNot(HaveOccurred())
		app.ApplicationConfig().Distributed.Enabled = true
		DeferCleanup(func() {
			if cs := app.ClusterSettings(); cs != nil {
				_ = cs.Close()
			}
		})
		return app
	}

	It("keeps the file's settings and writes no cache when the seed fails, and seeds on the next attempt", func() {
		dir := GinkgoT().TempDir()
		Expect(os.WriteFile(filepath.Join(dir, "runtime_settings.json"), []byte(`{"api_keys": ["sk-file"]}`), 0o600)).To(Succeed())
		app := newApp(dir)
		Expect(app.ApplicationConfig().ApiKeys).To(ContainElement("sk-file"))

		var fail atomic.Bool
		fail.Store(true)
		app.seedRuntime = func(ctx context.Context, svc *clustersettings.Service, env, file config.RuntimeSettings) (bool, error) {
			if fail.Load() {
				return false, errors.New("the database went away")
			}
			return svc.SeedRuntime(ctx, env, file, "frontend start")
		}
		bus := testutil.NewFakeBus()
		Expect(app.StartClusterSettings(ctx, bus, store)).ToNot(Succeed())
		Expect(app.ClusterSettings()).To(BeNil())
		Expect(app.ApplicationConfig().ApiKeys).To(ContainElement("sk-file"))
		Expect(app.ApplicationConfig().HasClusterSettingsCache()).To(BeFalse())

		fail.Store(false)
		Expect(app.StartClusterSettings(ctx, bus, store)).To(Succeed())
		Expect(app.ApplicationConfig().ApiKeys).To(ContainElement("sk-file"))
		doc, _ := app.ClusterSettings().Runtime()
		Expect(*doc.ApiKeys).To(ConsistOf("sk-file"))
	})

	// A new or emptied store with a frontend that has joined before: the
	// frontend offers its cache, the last document it applied, not its file
	// (which may hold keys removed since).
	It("seeds an empty store from the cache of a frontend that joined before", func() {
		dir := GinkgoT().TempDir()
		Expect(os.WriteFile(filepath.Join(dir, "runtime_settings.json"), []byte(`{"api_keys": ["sk-revoked"]}`), 0o600)).To(Succeed())
		cfg := config.NewApplicationConfig(config.WithDynamicConfigDir(dir))
		Expect(cfg.WriteClusterSettingsCache(config.RuntimeSettings{ApiKeys: &[]string{"sk-cache"}, ChatsHostExec: new("off")})).To(Succeed())
		app := newApp(dir)

		Expect(app.StartClusterSettings(ctx, testutil.NewFakeBus(), store)).To(Succeed())
		doc, _ := app.ClusterSettings().Runtime()
		Expect(*doc.ApiKeys).To(ConsistOf("sk-cache"))
		Expect(*doc.ChatsHostExec).To(Equal("off"))
		Expect(app.ApplicationConfig().ApiKeys).ToNot(ContainElement("sk-revoked"))
	})
})

// A document that arrives over the bus while a frontend attaches must not be
// overwritten by the older document the start read: the resync would not
// repair it, since the service already holds the newer revision.
var _ = Describe("Cluster settings start with a concurrent update", func() {
	var (
		ctx   context.Context
		bus   *testutil.FakeBus
		store *clustersettings.DBStore
	)

	BeforeEach(func() {
		var cancel context.CancelFunc
		ctx, cancel = context.WithCancel(context.Background())
		DeferCleanup(cancel)
		bus = testutil.NewFakeBus()
		db, err := gorm.Open(sqlite.Open(filepath.Join(GinkgoT().TempDir(), "cluster.db")), &gorm.Config{})
		Expect(err).ToNot(HaveOccurred())
		store, err = clustersettings.NewDBStore(db)
		Expect(err).ToNot(HaveOccurred())
	})

	newApp := func() *Application {
		dir := GinkgoT().TempDir()
		st, err := system.GetSystemState(
			system.WithModelPath(filepath.Join(dir, "models")),
			system.WithBackendPath(filepath.Join(dir, "backends")),
		)
		Expect(err).ToNot(HaveOccurred())
		// The reclaimer threshold as local-ai run sets it, so the env of
		// these frontends seeds no memory setting.
		app, err := New(config.WithContext(ctx), config.WithSystemState(st), config.WithDynamicConfigDir(dir),
			config.WithMemoryReclaimer(false, 0.95))
		Expect(err).ToNot(HaveOccurred())
		app.ApplicationConfig().Distributed.Enabled = true
		DeferCleanup(func() {
			if cs := app.ClusterSettings(); cs != nil {
				_ = cs.Close()
			}
		})
		return app
	}

	It("keeps a runtime document that arrives while it starts", func() {
		other := newApp()
		Expect(other.StartClusterSettings(ctx, bus, store)).To(Succeed())
		_, _, err := other.ClusterSettings().UpdateRuntime(ctx, config.RuntimeSettings{ChatsHostExec: new("ask")}, nil, "admin")
		Expect(err).ToNot(HaveOccurred())

		app := newApp()
		app.clusterStartHook = func(stage string) {
			if stage == "runtime" {
				_, _, err := other.ClusterSettings().UpdateRuntime(ctx, config.RuntimeSettings{ChatsHostExec: new("off")}, nil, "admin")
				Expect(err).ToNot(HaveOccurred())
			}
		}
		Expect(app.StartClusterSettings(ctx, bus, store)).To(Succeed())

		Expect(app.ApplicationConfig().ChatSelectionSnapshot().HostExec).To(Equal("off"))
		cached, err := app.ApplicationConfig().ReadClusterSettingsCache()
		Expect(err).ToNot(HaveOccurred())
		Expect(*cached.ChatsHostExec).To(Equal("off"))
	})

	It("keeps a memory document that arrives while it starts", func() {
		other := newApp()
		app := newApp()
		Expect(other.StartClusterSettings(ctx, bus, store)).To(Succeed())
		var hooked bool
		app.clusterStartHook = func(stage string) {
			if stage == "memory" {
				hooked = true
				_, _, err := other.ClusterSettings().UpdateMemory(ctx, config.RuntimeSettings{MaxActiveBackends: new(3)}, nil, "admin")
				Expect(err).ToNot(HaveOccurred())
			}
		}
		Expect(app.StartClusterSettings(ctx, bus, store)).To(Succeed())

		Expect(hooked).To(BeTrue(), "the start found a memory document already")
		Expect(app.ApplicationConfig().GetEffectiveMaxActiveBackends()).To(Equal(3))
	})
})
