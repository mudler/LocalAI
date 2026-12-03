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

	// addons enables add-ons on the frontends the spec starts; detached
	// leaves their cluster settings unattached, as when the database is not
	// reachable at start.
	var addons, detached bool
	BeforeEach(func() { addons, detached = false, false })

	// startIn starts a frontend on the configuration directory dir.
	startIn := func(dir string, opts ...config.AppOption) *frontend {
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
		app.ApplicationConfig().Addons.Enabled = addons
		if !detached {
			Expect(app.StartClusterSettings(ctx, bus, store)).To(Succeed())
			DeferCleanup(func() { _ = app.ClusterSettings().Close() })
		}
		e := echo.New()
		e.GET("/api/settings", GetSettingsEndpoint(app))
		e.POST("/api/settings", UpdateSettingsEndpoint(app))
		return &frontend{app: app, dir: dir, e: e}
	}

	// newFrontend starts a frontend whose runtime_settings.json holds file.
	newFrontend := func(file string, opts ...config.AppOption) *frontend {
		dir := GinkgoT().TempDir()
		Expect(os.WriteFile(filepath.Join(dir, "runtime_settings.json"), []byte(file), 0o600)).To(Succeed())
		return startIn(dir, opts...)
	}

	// restart stops f and starts it again on its directory, as after a pod
	// restart.
	restart := func(f *frontend, opts ...config.AppOption) *frontend {
		Expect(f.app.ClusterSettings().Close()).To(Succeed())
		return startIn(f.dir, opts...)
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
		a := newFrontend(`{}`)
		b := newFrontend(`{}`)
		Expect(post(b, `{"chats_host_exec": "on"}`).Code).To(Equal(http.StatusOK))
		Expect(a.app.ApplicationConfig().ChatSelectionSnapshot().HostExec).To(Equal("on"))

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

		// The file is left as it is, so a rollback to a version without
		// cluster settings still finds its settings there.
		persisted, err := os.ReadFile(filepath.Join(b.dir, "runtime_settings.json"))
		Expect(err).ToNot(HaveOccurred())
		Expect(string(persisted)).To(ContainSubstring("chats_host_exec"))
		Expect(string(persisted)).To(ContainSubstring("sk-b"))
	})

	It("does not bring back a revoked API key with a frontend that joins later", func() {
		a := newFrontend(`{"api_keys": ["sk-old"]}`)
		Expect(post(a, `{"api_keys": []}`).Code).To(Equal(http.StatusOK))

		c := newFrontend(`{"api_keys": ["sk-old"]}`)
		Expect(a.app.ApplicationConfig().ApiKeys).ToNot(ContainElement("sk-old"))
		Expect(c.app.ApplicationConfig().ApiKeys).ToNot(ContainElement("sk-old"))
	})

	It("does not loosen a security setting for the cluster from one frontend's file", func() {
		a := newFrontend(`{"chats_host_exec": "on", "client_jobs_allow_all_tools": true}`)
		b := newFrontend(`{}`)

		doc, _ := a.app.ClusterSettings().Runtime()
		Expect(doc.ChatsHostExec).To(BeNil())
		Expect(doc.ClientJobsAllowAllTools).To(BeNil())
		for _, f := range []*frontend{a, b} {
			cfg := f.app.ApplicationConfig()
			Expect(cfg.ChatSelectionSnapshot().HostExec).ToNot(Equal("on"))
			Expect(cfg.ClientJobsAllowAllTools).To(BeFalse())
		}
	})

	It("keeps a change made in Settings when a frontend with a stricter file restarts", func() {
		a := newFrontend(`{"chats_host_exec": "off"}`)
		Expect(post(a, `{"chats_host_exec": "ask"}`).Code).To(Equal(http.StatusOK))

		a = restart(a)
		Expect(a.app.ApplicationConfig().ChatSelectionSnapshot().HostExec).To(Equal("ask"))
		doc, _ := a.app.ClusterSettings().Runtime()
		Expect(*doc.ChatsHostExec).To(Equal("ask"))
	})

	It("keeps the add-on owner's settings out of the cluster settings when add-ons are enabled", func() {
		addons = true
		a := newFrontend(`{"auto_upgrade_addons": true, "chats_egress_extra_registries": "a.example", "instance_name": "a"}`)
		doc, _ := a.app.ClusterSettings().Runtime()
		Expect(doc.AutoUpgradeAddons).To(BeNil())
		Expect(doc.ChatsEgressExtraRegistries).To(BeNil())
		Expect(*doc.InstanceName).To(Equal("a"))

		// A value in the document (from a frontend without add-ons) does
		// not reach a frontend with add-ons: the owner is its authority.
		before := a.app.ApplicationConfig().ChatsEgressExtraRegistries
		_, _, err := a.app.ClusterSettings().UpdateRuntime(ctx, config.RuntimeSettings{ChatsEgressExtraRegistries: new("b.example")}, nil, "other")
		Expect(err).ToNot(HaveOccurred())
		Expect(a.app.ApplicationConfig().ChatsEgressExtraRegistries).To(Equal(before))

		// The assistant cannot set them past the owner either.
		Expect(a.app.UpdateRuntimeSettings(ctx, config.RuntimeSettings{ChatsEgressCeiling: new("all")}, "assistant")).
			To(MatchError(ContainSubstring("add-on owner")))
		doc, _ = a.app.ClusterSettings().Runtime()
		Expect(doc.ChatsEgressCeiling).To(BeNil())
	})

	It("refuses a cluster settings save with 503 until the cluster settings are attached", func() {
		detached = true
		a := newFrontend(`{}`)
		rec := post(a, `{"chats_host_exec": "off"}`)
		Expect(rec.Code).To(Equal(http.StatusServiceUnavailable), rec.Body.String())
		Expect(post(a, `{"model_swap": false}`).Code).To(Equal(http.StatusServiceUnavailable))
		Expect(a.app.UpdateRuntimeSettings(ctx, config.RuntimeSettings{ChatsHostExec: new("off")}, "assistant")).ToNot(Succeed())
		persisted, err := os.ReadFile(filepath.Join(a.dir, "runtime_settings.json"))
		Expect(err).ToNot(HaveOccurred())
		Expect(string(persisted)).ToNot(ContainSubstring("chats_host_exec"))

		threads := a.app.ApplicationConfig().Threads + 1
		body, _ := json.Marshal(map[string]any{"threads": threads})
		Expect(post(a, string(body)).Code).To(Equal(http.StatusOK), "a setting of the frontend is saved")

		Expect(a.app.StartClusterSettings(ctx, bus, store)).To(Succeed())
		DeferCleanup(func() { _ = a.app.ClusterSettings().Close() })
		Expect(post(a, `{"chats_host_exec": "off"}`).Code).To(Equal(http.StatusOK))
	})

	It("keeps a security value that the environment sets explicitly, even to the default", func() {
		a := newFrontend(`{}`)
		b := newFrontend(`{}`, config.WithExplicitSettings("automations_skip_approvals"))

		Expect(post(a, `{"automations_skip_approvals": true}`).Code).To(Equal(http.StatusOK))
		Expect(a.app.ApplicationConfig().AutomationsSkipApprovals).To(BeTrue())
		Expect(b.app.ApplicationConfig().AutomationsSkipApprovals).To(BeFalse())
	})

	It("does not bring a removed key back when a frontend restarts", func() {
		a := newFrontend(`{"api_keys": ["sk-shared"]}`)
		b := newFrontend(`{"api_keys": ["sk-shared"]}`)
		Expect(post(a, `{"api_keys": []}`).Code).To(Equal(http.StatusOK))

		b = restart(b)
		Expect(b.app.ApplicationConfig().ApiKeys).ToNot(ContainElement("sk-shared"))
	})

	It("keeps a stricter value from a frontend's environment on that frontend", func() {
		a := newFrontend(`{}`)
		b := newFrontend(`{}`, config.WithChatsHostExec("off"))
		Expect(post(a, `{"chats_host_exec": "on"}`).Code).To(Equal(http.StatusOK))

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

	It("saves neither the memory nor the other cluster settings when one revision is stale", func() {
		a := newFrontend(`{}`)
		b := newFrontend(`{}`)
		before := get(b)
		Expect(post(a, `{"chats_host_exec": "off"}`).Code).To(Equal(http.StatusOK))

		body, _ := json.Marshal(map[string]any{
			"model_swap": false, "memory_revision": before["memory_revision"],
			"chats_host_exec": "on", "settings_revision": before["settings_revision"],
		})
		rec := post(b, string(body))
		Expect(rec.Code).To(Equal(http.StatusConflict), rec.Body.String())
		doc, rev := a.app.ClusterSettings().Memory()
		Expect(doc.ModelSwap).To(BeNil(), "the memory settings were saved although the save was refused")
		Expect(float64(rev)).To(Equal(before["memory_revision"]))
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

