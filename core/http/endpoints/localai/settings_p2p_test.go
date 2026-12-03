package localai_test

import (
	"bytes"
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"

	"github.com/labstack/echo/v4"
	"github.com/mudler/LocalAI/core/application"
	"github.com/mudler/LocalAI/core/config"
	. "github.com/mudler/LocalAI/core/http/endpoints/localai"
	"github.com/mudler/LocalAI/pkg/system"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

var _ = Describe("Settings endpoints: enabling P2P", func() {
	It("starts the P2P layer when the config watcher applies the saved file first", func() {
		// Not GinkgoT().TempDir(): the application may still write below it
		// while it shuts down, which would fail the cleanup.
		tmp, err := os.MkdirTemp("", "settings-p2p-*")
		Expect(err).ToNot(HaveOccurred())
		DeferCleanup(func() { _ = os.RemoveAll(tmp) })

		ctx, cancel := context.WithCancel(context.Background())
		DeferCleanup(cancel)
		st, err := system.GetSystemState(
			system.WithModelPath(filepath.Join(tmp, "models")),
			system.WithBackendPath(filepath.Join(tmp, "backends")),
		)
		Expect(err).ToNot(HaveOccurred())
		app, err := application.New(
			config.WithContext(ctx),
			config.WithSystemState(st),
			config.WithDataPath(filepath.Join(tmp, "data")),
		)
		Expect(err).ToNot(HaveOccurred())
		DeferCleanup(app.Shutdown)
		cfg := app.ApplicationConfig()
		cfg.DynamicConfigsDir = tmp
		cfg.P2P.DisablePublicDHT = true
		cfg.P2P.DisableMDNS = true

		// What the watcher of runtime_settings.json does, at the moment that
		// makes the race deterministic.
		DeferCleanup(OnSettingsPersisted(func(appConfig *config.ApplicationConfig) {
			persisted, err := appConfig.ReadPersistedSettings()
			Expect(err).ToNot(HaveOccurred())
			appConfig.ApplyRuntimeSettingsAtStartup(&persisted)
		}))

		e := echo.New()
		e.POST("/api/settings", UpdateSettingsEndpoint(app))
		req := httptest.NewRequest(http.MethodPost, "/api/settings", bytes.NewBufferString(`{"p2p_mode":"connect"}`))
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		e.ServeHTTP(rec, req)
		Expect(rec.Code).To(Equal(http.StatusOK), rec.Body.String())

		status, err := app.P2P().Status(context.Background())
		Expect(err).ToNot(HaveOccurred())
		Expect(status.Running).To(BeTrue(), "saved mode connect, status %+v", status)
		Expect(status.Mode).To(Equal("connect"))
	})
})
