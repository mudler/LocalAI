package localai_test

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"

	sqlite "github.com/glebarez/sqlite"
	"github.com/labstack/echo/v4"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"gorm.io/gorm"

	"github.com/mudler/LocalAI/core/application"
	"github.com/mudler/LocalAI/core/config"
	. "github.com/mudler/LocalAI/core/http/endpoints/localai"
	"github.com/mudler/LocalAI/core/services/clustersettings"
	"github.com/mudler/LocalAI/core/services/testutil"
	"github.com/mudler/LocalAI/pkg/system"
)

// Two frontends of one cluster, each with its own runtime_settings.json (as
// replicas that do not share a volume have). A cluster-wide setting saved
// through one must be in force on the other.
var _ = Describe("Cluster-wide settings on two frontends", func() {
	type frontend struct {
		app *application.Application
		dir string
		e   *echo.Echo
	}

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

	// newFrontend starts a frontend whose runtime_settings.json holds file.
	newFrontend := func(file string, opts ...config.AppOption) *frontend {
		dir := GinkgoT().TempDir()
		Expect(os.WriteFile(filepath.Join(dir, "runtime_settings.json"), []byte(file), 0o600)).To(Succeed())
		st, err := system.GetSystemState(
			system.WithModelPath(filepath.Join(dir, "models")),
			system.WithBackendPath(filepath.Join(dir, "backends")),
		)
		Expect(err).ToNot(HaveOccurred())
		all := append([]config.AppOption{
			config.WithContext(ctx), config.WithSystemState(st), config.WithDynamicConfigDir(dir),
		}, opts...)
		app, err := application.New(all...)
		Expect(err).ToNot(HaveOccurred())
		app.ApplicationConfig().Distributed.Enabled = true
		Expect(app.StartClusterSettings(ctx, bus, store)).To(Succeed())
		DeferCleanup(func() { _ = app.ClusterSettings().Close() })
		e := echo.New()
		e.GET("/api/settings", GetSettingsEndpoint(app))
		e.POST("/api/settings", UpdateSettingsEndpoint(app))
		return &frontend{app: app, dir: dir, e: e}
	}

	post := func(f *frontend, body string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodPost, "/api/settings", bytes.NewBufferString(body))
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		f.e.ServeHTTP(rec, req)
		return rec
	}

	get := func(f *frontend) map[string]any {
		req := httptest.NewRequest(http.MethodGet, "/api/settings", nil)
		rec := httptest.NewRecorder()
		f.e.ServeHTTP(rec, req)
		var out map[string]any
		Expect(json.Unmarshal(rec.Body.Bytes(), &out)).To(Succeed())
		return out
	}

	It("stops accepting an API key on frontend B once it is removed on frontend A", func() {
		a := newFrontend(`{"api_keys": ["sk-shared"]}`)
		b := newFrontend(`{"api_keys": ["sk-shared"]}`)
		Expect(b.app.ApplicationConfig().ApiKeys).To(ContainElement("sk-shared"))

		rec := post(a, `{"api_keys": []}`)
		Expect(rec.Code).To(Equal(http.StatusOK), rec.Body.String())

		Expect(a.app.ApplicationConfig().ApiKeys).ToNot(ContainElement("sk-shared"))
		Expect(b.app.ApplicationConfig().ApiKeys).ToNot(ContainElement("sk-shared"),
			"the key removed on A still works on B")
	})

	It("turns the chats' host bash off on frontend B when it is turned off on frontend A", func() {
		a := newFrontend(`{"chats_host_exec": "on"}`)
		b := newFrontend(`{"chats_host_exec": "on"}`)
		Expect(b.app.ApplicationConfig().ChatSelectionSnapshot().HostExec).To(Equal("on"))

		rec := post(a, `{"chats_host_exec": "off"}`)
		Expect(rec.Code).To(Equal(http.StatusOK), rec.Body.String())

		Expect(a.app.ApplicationConfig().ChatSelectionSnapshot().HostExec).To(Equal("off"))
		Expect(b.app.ApplicationConfig().ChatSelectionSnapshot().HostExec).To(Equal("off"),
			"host bash disabled on A is still on on B")
		Expect(get(b)["chats_host_exec"]).To(Equal("off"))
	})

	It("keeps the stricter security value of two frontends' files on upgrade, whichever starts first", func() {
		a := newFrontend(`{"chats_host_exec": "on", "chats_web_allow_private": false, "instance_name": "first"}`)
		b := newFrontend(`{"chats_host_exec": "off", "chats_web_allow_private": true, "instance_name": "second", "api_keys": ["sk-b"]}`)

		for _, f := range []*frontend{a, b} {
			cfg := f.app.ApplicationConfig()
			Expect(cfg.ChatSelectionSnapshot().HostExec).To(Equal("off"), "the stricter file wins")
			Expect(cfg.ChatsWebAllowPrivate).To(BeFalse(), "the stricter file wins")
			Expect(cfg.Branding.InstanceName).To(Equal("first"), "for other settings the first frontend wins")
			Expect(cfg.ApiKeys).To(ContainElement("sk-b"), "a key only one file held is kept")
		}

		// The cluster settings left the file, which is kept as a backup.
		persisted, err := os.ReadFile(filepath.Join(b.dir, "runtime_settings.json"))
		Expect(err).ToNot(HaveOccurred())
		Expect(string(persisted)).ToNot(ContainSubstring("chats_host_exec"))
		Expect(string(persisted)).ToNot(ContainSubstring("sk-b"))
		backup, err := os.ReadFile(filepath.Join(b.dir, "runtime_settings.json.pre-cluster"))
		Expect(err).ToNot(HaveOccurred())
		Expect(string(backup)).To(ContainSubstring("chats_host_exec"))
	})

	It("does not bring a removed key back when a frontend restarts", func() {
		a := newFrontend(`{"api_keys": ["sk-shared"]}`)
		b := newFrontend(`{"api_keys": ["sk-shared"]}`)
		Expect(post(a, `{"api_keys": []}`).Code).To(Equal(http.StatusOK))
		Expect(b.app.ClusterSettings().Close()).To(Succeed())

		// B starts again on its own directory, as after a pod restart.
		st, err := system.GetSystemState(
			system.WithModelPath(filepath.Join(b.dir, "models")),
			system.WithBackendPath(filepath.Join(b.dir, "backends")),
		)
		Expect(err).ToNot(HaveOccurred())
		app, err := application.New(config.WithContext(ctx), config.WithSystemState(st), config.WithDynamicConfigDir(b.dir))
		Expect(err).ToNot(HaveOccurred())
		app.ApplicationConfig().Distributed.Enabled = true
		Expect(app.StartClusterSettings(ctx, bus, store)).To(Succeed())
		DeferCleanup(func() { _ = app.ClusterSettings().Close() })

		Expect(app.ApplicationConfig().ApiKeys).ToNot(ContainElement("sk-shared"))
	})

	It("keeps a stricter value from a frontend's environment on that frontend", func() {
		a := newFrontend(`{"chats_host_exec": "on"}`)
		b := newFrontend(`{}`, config.WithChatsHostExec("off"))

		Expect(a.app.ApplicationConfig().ChatSelectionSnapshot().HostExec).To(Equal("on"))
		Expect(b.app.ApplicationConfig().ChatSelectionSnapshot().HostExec).To(Equal("off"))

		Expect(post(a, `{"chats_host_exec": "ask"}`).Code).To(Equal(http.StatusOK))
		Expect(a.app.ApplicationConfig().ChatSelectionSnapshot().HostExec).To(Equal("ask"))
		Expect(b.app.ApplicationConfig().ChatSelectionSnapshot().HostExec).To(Equal("off"))
	})

	It("keeps per-frontend settings on the frontend and caches the cluster document", func() {
		a := newFrontend(`{}`)
		b := newFrontend(`{}`)
		threads := b.app.ApplicationConfig().Threads + 1
		body, _ := json.Marshal(map[string]any{"threads": threads, "chats_max_iterations": 7})
		Expect(post(a, string(body)).Code).To(Equal(http.StatusOK))

		Expect(a.app.ApplicationConfig().Threads).To(Equal(threads))
		Expect(b.app.ApplicationConfig().Threads).ToNot(Equal(threads), "threads is a frontend setting")
		Expect(b.app.ApplicationConfig().ChatsMaxIterations).To(Equal(7))

		cache, err := os.ReadFile(filepath.Join(b.dir, "cluster_settings_cache.json"))
		Expect(err).ToNot(HaveOccurred())
		Expect(string(cache)).To(ContainSubstring(`"chats_max_iterations": 7`))
	})

	It("refuses a cluster settings save made from a stale read with 409", func() {
		a := newFrontend(`{}`)
		b := newFrontend(`{}`)
		rev := get(b)["settings_revision"]
		Expect(get(b)["settings_scope"]).To(Equal("cluster"))

		Expect(post(a, `{"chats_host_exec": "off"}`).Code).To(Equal(http.StatusOK))

		body, _ := json.Marshal(map[string]any{"chats_host_exec": "on", "settings_revision": rev})
		rec := post(b, string(body))
		Expect(rec.Code).To(Equal(http.StatusConflict), rec.Body.String())
		Expect(a.app.ApplicationConfig().ChatSelectionSnapshot().HostExec).To(Equal("off"))
	})

	It("starts and stops P2P on frontend B when p2p_mode changes on frontend A, each with its own identity", func() {
		start := func() *frontend {
			// Not GinkgoT().TempDir(): the P2P host may still write below
			// the data path while the application shuts down.
			data, err := os.MkdirTemp("", "settings-p2p-data-*")
			Expect(err).ToNot(HaveOccurred())
			DeferCleanup(func() { _ = os.RemoveAll(data) })
			f := newFrontend(`{}`, config.WithDataPath(data))
			DeferCleanup(f.app.Shutdown)
			cfg := f.app.ApplicationConfig()
			cfg.P2P.DisablePublicDHT = true
			cfg.P2P.DisableMDNS = true
			return f
		}
		a, b := start(), start()

		rec := post(a, `{"p2p_mode": "connect"}`)
		Expect(rec.Code).To(Equal(http.StatusOK), rec.Body.String())

		sa, err := a.app.P2P().Status(context.Background())
		Expect(err).ToNot(HaveOccurred())
		sb, err := b.app.P2P().Status(context.Background())
		Expect(err).ToNot(HaveOccurred())
		Expect(sa.Running).To(BeTrue(), "A: %+v", sa)
		Expect(sb.Running).To(BeTrue(), "the mode saved on A did not start P2P on B: %+v", sb)
		Expect(sb.Mode).To(Equal("connect"))
		Expect(sb.PeerID).ToNot(Equal(sa.PeerID), "each frontend keeps its own identity")

		Expect(post(a, `{"p2p_mode": "off"}`).Code).To(Equal(http.StatusOK))
		sb, err = b.app.P2P().Status(context.Background())
		Expect(err).ToNot(HaveOccurred())
		Expect(sb.Running).To(BeFalse(), "the mode turned off on A left P2P running on B")
	})
})

