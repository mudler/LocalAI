// SPDX-License-Identifier: MIT

package routes_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	goruntime "runtime"

	"github.com/labstack/echo/v4"
	"github.com/mudler/LocalAI/core/application"
	"github.com/mudler/LocalAI/core/config"
	"github.com/mudler/LocalAI/core/http/auth"
	"github.com/mudler/LocalAI/core/http/routes"
	"github.com/mudler/LocalAI/core/services/addons/gateway"
	"github.com/mudler/LocalAI/pkg/addons/contract"
	"github.com/mudler/LocalAI/pkg/system"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

var _ = Describe("GET /api/features and the addons gate", func() {
	// prepare, when set, runs on the application before the request.
	var prepare func(*application.Application)
	BeforeEach(func() { prepare = nil })

	features := func(opts ...config.AppOption) map[string]any {
		dir, err := filepath.EvalSymlinks(GinkgoT().TempDir())
		Expect(err).NotTo(HaveOccurred())
		models, backends := filepath.Join(dir, "models"), filepath.Join(dir, "backends")
		Expect(os.Mkdir(models, 0750)).To(Succeed())
		Expect(os.Mkdir(backends, 0750)).To(Succeed())
		state, err := system.GetSystemState(system.WithBackendPath(backends), system.WithModelPath(models))
		Expect(err).NotTo(HaveOccurred())
		ctx, cancel := context.WithCancel(context.Background())
		DeferCleanup(cancel)
		opts = append([]config.AppOption{config.WithContext(ctx), config.WithSystemState(state)}, opts...)
		app, err := application.New(opts...)
		Expect(err).NotTo(HaveOccurred())
		DeferCleanup(func() { _ = app.Shutdown() })
		if prepare != nil {
			prepare(app)
		}
		e := echo.New()
		routes.RegisterFeatureRoutes(e, app.ApplicationConfig(), app)
		w := httptest.NewRecorder()
		e.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/api/features", nil))
		Expect(w.Code).To(Equal(http.StatusOK))
		var got map[string]any
		Expect(json.Unmarshal(w.Body.Bytes(), &got)).To(Succeed())
		return got
	}

	It("reports addons, fine_tuning and quantization as false with add-ons off", func() {
		got := features()
		Expect(got).To(HaveKeyWithValue("addons", false))
		Expect(got).To(HaveKeyWithValue("addons_enabled", false))
		Expect(got).To(HaveKeyWithValue("fine_tuning", false))
		Expect(got).To(HaveKeyWithValue("quantization", false))
	})

	It("reports chats as true when the chats service runs", func() {
		Expect(features()).To(HaveKeyWithValue("chats", true))
	})

	It("reports them as true with the owner present", func() {
		if goruntime.GOOS != "linux" {
			Skip("the add-on runtime exists on Linux only")
		}
		root, err := filepath.EvalSymlinks(GinkgoT().TempDir())
		Expect(err).NotTo(HaveOccurred())
		root = filepath.Join(root, "addons")
		transport, address, err := gateway.NewLoopbackCarrierConfig("local", root)
		Expect(err).NotTo(HaveOccurred())
		got := features(config.WithAddons(config.AddonConfig{
			Enabled:    true,
			InstanceID: "local", OwnerID: "local", OwnerAddress: transport.OwnerAddress,
			StorageID: "local", Root: root, ListenAddress: address, Transport: transport,
			OwnershipMode: "local-owner",
			Host:          contract.HostCompatibility{Host: 1, API: contract.HostAPIVersion, Protocol: 1, SDK: 1, DataFormat: 1, OS: "linux", Arch: "amd64"},
		}))
		Expect(got).To(HaveKeyWithValue("addons", true))
		Expect(got).To(HaveKeyWithValue("addons_enabled", true))
		Expect(got).To(HaveKeyWithValue("fine_tuning", true))
		Expect(got).To(HaveKeyWithValue("quantization", true))
	})

	It("reports the chats, agents, triggers and connectors as running by default", func() {
		got := features()
		for _, k := range []string{"chats", "agents", "triggers", "connectors", "agent_jobs"} {
			Expect(got).To(HaveKeyWithValue(k, true), k)
		}
	})

	It("reports the whole chats surface off with LOCALAI_DISABLE_CHATS and keeps the collections", func() {
		got := features(config.DisableChats)
		for _, k := range []string{"chats", "agents", "triggers", "connectors", "agent_jobs"} {
			Expect(got).To(HaveKeyWithValue(k, false), k)
		}
		Expect(got).To(HaveKeyWithValue("collections", true))
	})

	It("reports p2p as the P2P mode in effect", func() {
		Expect(features()).To(HaveKeyWithValue("p2p", false))

		prepare = func(app *application.Application) {
			app.ApplicationConfig().P2P = config.P2PSettings{Mode: "connect", DisablePublicDHT: true, DisableMDNS: true}
			Expect(app.RestartP2PNet()).To(Succeed())
		}
		Expect(features(config.WithDataPath(GinkgoT().TempDir()))).To(HaveKeyWithValue("p2p", true))
	})

	It("reports worker_pool only on an instance that accepts workers", func() {
		Expect(features()).To(HaveKeyWithValue("worker_pool", false))
		Expect(features(config.WithDataPath(GinkgoT().TempDir()), config.WithAcceptWorkers)).To(HaveKeyWithValue("worker_pool", true))
	})

	It("reports the worker pool as on in auto mode when it can start, and builds nothing", func() {
		dir := GinkgoT().TempDir()
		got := features(config.WithDataPath(filepath.Join(dir, "data")), config.WithAcceptWorkersAuto)
		Expect(got).To(HaveKeyWithValue("worker_pool", true))
		Expect(got).To(HaveKeyWithValue("worker_pool_state", "auto"))
		Expect(got).To(HaveKeyWithValue("worker_pool_reason", ""))
		Expect(filepath.Join(dir, "data", "workers.db")).ToNot(BeAnExistingFile())
	})

	It("reports the state of the worker pool with true and with no option", func() {
		got := features(config.WithDataPath(GinkgoT().TempDir()), config.WithAcceptWorkers)
		Expect(got).To(HaveKeyWithValue("worker_pool_state", "on"))
		got = features()
		Expect(got).To(HaveKeyWithValue("worker_pool", false))
		Expect(got).To(HaveKeyWithValue("worker_pool_state", "off"))
	})

	It("keeps the worker pool off in auto mode with no data path, and says why", func() {
		got := features(config.WithDataPath(""), config.WithAcceptWorkersAuto)
		Expect(got).To(HaveKeyWithValue("worker_pool", false))
		Expect(got).To(HaveKeyWithValue("worker_pool_state", "off"))
		Expect(got).To(HaveKeyWithValue("worker_pool_reason", config.WorkerPoolReasonNoDataPath))
	})

	It("keeps worker_pool off in distributed mode, which has its own worker pages", func() {
		cfg := &config.ApplicationConfig{AcceptWorkers: true}
		cfg.Distributed.Enabled = true
		Expect(cfg.WorkerPoolEnabled()).To(BeFalse())
	})

	It("switches off the triggers or the connectors alone", func() {
		got := features(config.DisableTriggers)
		Expect(got).To(And(HaveKeyWithValue("chats", true), HaveKeyWithValue("triggers", false), HaveKeyWithValue("connectors", true)))
		got = features(config.DisableConnectors)
		Expect(got).To(And(HaveKeyWithValue("chats", true), HaveKeyWithValue("triggers", true), HaveKeyWithValue("connectors", false)))
	})
})

var _ = Describe("the chats switched off", func() {
	It("starts nothing and answers every chats path with chats_off", func() {
		dir := GinkgoT().TempDir()
		models, backends := filepath.Join(dir, "models"), filepath.Join(dir, "backends")
		Expect(os.Mkdir(models, 0750)).To(Succeed())
		Expect(os.Mkdir(backends, 0750)).To(Succeed())
		state, err := system.GetSystemState(system.WithBackendPath(backends), system.WithModelPath(models))
		Expect(err).NotTo(HaveOccurred())
		ctx, cancel := context.WithCancel(context.Background())
		DeferCleanup(cancel)
		app, err := application.New(config.WithContext(ctx), config.WithSystemState(state), config.DisableChats, config.WithDataPath(filepath.Join(dir, "data")))
		Expect(err).NotTo(HaveOccurred())
		DeferCleanup(func() { _ = app.Shutdown() })
		Expect(app.StudioService()).To(BeNil())
		Expect(app.StudioTriggers()).To(BeNil(), "no trigger runner may start")
		Expect(app.StudioConnectors()).To(BeNil(), "no bot may start")
		Expect(app.StudioJobs()).To(BeNil(), "no job host may start")
		Expect(app.StudioStore()).To(BeNil())

		e := echo.New()
		routes.RegisterStudioRoutes(e, app.StudioService(), nil, auth.NoopMiddleware())
		for _, path := range []string{"/api/chats", "/api/chats/agents", "/api/chats/triggers", "/api/chats/connectors/x/test", "/api/workspace/events", "/api/agent/tasks", "/api/agent/jobs/execute"} {
			w := httptest.NewRecorder()
			e.ServeHTTP(w, httptest.NewRequest(http.MethodGet, path, nil))
			Expect(w.Code).To(Equal(http.StatusNotFound), path)
			Expect(w.Body.String()).To(ContainSubstring("chats_off"), path)
		}
	})
})
