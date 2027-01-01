package localai_test

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"

	"github.com/labstack/echo/v4"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"gorm.io/driver/sqlite"
	"gorm.io/gorm"

	"github.com/mudler/LocalAI/core/application"
	"github.com/mudler/LocalAI/core/config"
	. "github.com/mudler/LocalAI/core/http/endpoints/localai"
	"github.com/mudler/LocalAI/core/services/clustersettings"
	"github.com/mudler/LocalAI/core/services/testutil"
	"github.com/mudler/LocalAI/pkg/system"
)

// Two frontends of one cluster: the memory settings saved through one are in
// force on the other, never written to a frontend's file, and a save from a
// stale read is refused.
var _ = Describe("Settings endpoints with cluster memory settings", func() {
	type frontend struct {
		app *application.Application
		dir string
		e   *echo.Echo
	}

	var (
		ctx    context.Context
		cancel context.CancelFunc
		bus    *testutil.FakeBus
		store  *clustersettings.DBStore
	)

	newFrontend := func(withAddons ...bool) *frontend {
		dir := GinkgoT().TempDir()
		st, err := system.GetSystemState(
			system.WithModelPath(filepath.Join(dir, "models")),
			system.WithBackendPath(filepath.Join(dir, "backends")),
		)
		Expect(err).ToNot(HaveOccurred())
		app, err := application.New(config.WithContext(ctx), config.WithSystemState(st))
		Expect(err).ToNot(HaveOccurred())
		app.ApplicationConfig().DynamicConfigsDir = dir
		if len(withAddons) > 0 && withAddons[0] {
			app.ApplicationConfig().Addons.Enabled = true
		}
		Expect(app.StartClusterSettings(ctx, bus, store)).To(Succeed())
		DeferCleanup(func() { _ = app.ClusterSettings().Close() })
		e := echo.New()
		e.GET("/api/settings", GetSettingsEndpoint(app))
		e.POST("/api/settings", UpdateSettingsEndpoint(app))
		return &frontend{app: app, dir: dir, e: e}
	}

	do := func(f *frontend, method, body string) (*httptest.ResponseRecorder, map[string]any) {
		req := httptest.NewRequest(method, "/api/settings", bytes.NewBufferString(body))
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		f.e.ServeHTTP(rec, req)
		var out map[string]any
		_ = json.Unmarshal(rec.Body.Bytes(), &out)
		return rec, out
	}

	BeforeEach(func() {
		ctx, cancel = context.WithCancel(context.Background())
		DeferCleanup(cancel)
		bus = testutil.NewFakeBus()
		db, err := gorm.Open(sqlite.Open(filepath.Join(GinkgoT().TempDir(), "cluster.db")), &gorm.Config{})
		Expect(err).ToNot(HaveOccurred())
		store, err = clustersettings.NewDBStore(db)
		Expect(err).ToNot(HaveOccurred())
	})

	It("saves on frontend A and enforces on frontend B", func() {
		a := newFrontend()
		b := newFrontend()

		// The default thread count is the number of cores of the host, so a
		// fixed value can equal it (a 3-core runner defaults to 3). Pick one
		// that differs from the default of B.
		threads := b.app.ApplicationConfig().Threads + 1
		body, _ := json.Marshal(map[string]any{"model_swap": false, "max_active_backends": 2, "threads": threads})
		rec, _ := do(a, http.MethodPost, string(body))
		Expect(rec.Code).To(Equal(http.StatusOK), rec.Body.String())

		Expect(b.app.ApplicationConfig().ModelSwapEnabled()).To(BeFalse())
		Expect(b.app.ApplicationConfig().MaxActiveBackends).To(Equal(2))
		Expect(b.app.ModelLoader().ModelSwapEnabled()).To(BeFalse())
		Expect(b.app.ApplicationConfig().Threads).ToNot(Equal(threads), "threads is a frontend setting")

		_, got := do(b, http.MethodGet, "")
		Expect(got["model_swap"]).To(Equal(false))
		Expect(got["memory_scope"]).To(Equal("cluster"))
		Expect(got["memory_revision"]).To(BeNumerically(">", 0))

		persisted, err := os.ReadFile(filepath.Join(a.dir, "runtime_settings.json"))
		Expect(err).ToNot(HaveOccurred())
		Expect(string(persisted)).ToNot(ContainSubstring("model_swap"))
		Expect(string(persisted)).To(ContainSubstring("threads"))
	})

	It("reports the add-on owner settings in the cluster projection when add-ons are enabled", func() {
		f := newFrontend(true)
		rec, got := do(f, http.MethodGet, "")
		Expect(rec.Code).To(Equal(http.StatusOK), rec.Body.String())
		Expect(got["addon_host_settings_authority"]).To(Equal("owner_required"))
		body, err := json.Marshal(got["addon_owner_settings"])
		Expect(err).ToNot(HaveOccurred())
		var ownerKeys []string
		Expect(json.Unmarshal(body, &ownerKeys)).To(Succeed())
		Expect(ownerKeys).To(Equal(config.AddonOwnerSettingKeys))
		for _, key := range config.AddonOwnerSettingKeys {
			Expect(got).NotTo(HaveKey(key))
		}
	})

	It("refuses a save made from a stale read with 409", func() {
		a := newFrontend()
		b := newFrontend()
		_, read := do(b, http.MethodGet, "")
		rev := read["memory_revision"]

		rec, _ := do(a, http.MethodPost, `{"model_swap": false}`)
		Expect(rec.Code).To(Equal(http.StatusOK))

		body, _ := json.Marshal(map[string]any{"max_active_backends": 4, "memory_revision": rev})
		rec, _ = do(b, http.MethodPost, string(body))

		Expect(rec.Code).To(Equal(http.StatusConflict), rec.Body.String())
		Expect(a.app.ApplicationConfig().MaxActiveBackends).To(Equal(0))
	})

	It("refuses to turn on the cluster copy of the prompt cache when it cannot run, and stores nothing", func() {
		f := newFrontend()
		rec, out := do(f, http.MethodPost, `{"prompt_cache_cluster": true, "prompt_cache_disk": false, "model_swap": false}`)
		Expect(rec.Code).To(Equal(http.StatusConflict), rec.Body.String())
		Expect(out["error"]).To(ContainSubstring("disk_cache_off"))

		// This frontend has no central store.
		rec, out = do(f, http.MethodPost, `{"prompt_cache_cluster": true}`)
		Expect(rec.Code).To(Equal(http.StatusConflict), rec.Body.String())
		Expect(out["error"]).To(ContainSubstring("no_common_store"))

		Expect(f.app.ApplicationConfig().PromptCache.Cluster).To(BeFalse())
		Expect(f.app.ApplicationConfig().ModelSwapEnabled()).To(BeTrue(), "nothing of a refused save is stored")
		doc, _ := f.app.ClusterSettings().Memory()
		Expect(doc.PromptCacheCluster).To(BeNil())

		By("the assistant tool")
		on := true
		Expect(f.app.UpdateMemorySettings(ctx, config.RuntimeSettings{PromptCacheCluster: &on}, "test")).To(MatchError(application.ErrPromptCacheCluster))

		rec, _ = do(f, http.MethodPost, `{"prompt_cache_cluster": false, "prompt_cache_cluster_max_size_mib": 10}`)
		Expect(rec.Code).To(Equal(http.StatusOK), rec.Body.String())
	})
})
