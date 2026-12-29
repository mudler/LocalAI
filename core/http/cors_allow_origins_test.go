package http_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"

	"github.com/mudler/LocalAI/core/application"
	"github.com/mudler/LocalAI/core/config"
	. "github.com/mudler/LocalAI/core/http"
	"github.com/mudler/LocalAI/pkg/system"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

var _ = Describe("CORS allowlist", func() {
	It("accepts every origin of a comma-separated list written with spaces", func() {
		dir := GinkgoT().TempDir()
		models := filepath.Join(dir, "models")
		backends := filepath.Join(dir, "backends")
		Expect(os.Mkdir(models, 0o750)).To(Succeed())
		Expect(os.Mkdir(backends, 0o750)).To(Succeed())

		state, err := system.GetSystemState(
			system.WithModelPath(models),
			system.WithBackendPath(backends),
		)
		Expect(err).NotTo(HaveOccurred())
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		localApp, err := application.New(
			config.WithContext(ctx),
			config.WithSystemState(state),
			config.WithCors(true),
			config.WithCorsAllowOrigins("https://a.example, https://b.example"),
		)
		Expect(err).NotTo(HaveOccurred())
		defer func() { _ = localApp.Shutdown() }()
		app, err := API(localApp)
		Expect(err).NotTo(HaveOccurred())

		for _, origin := range []string{"https://a.example", "https://b.example"} {
			request := httptest.NewRequest(http.MethodOptions, "/v1/models", nil)
			request.Header.Set("Origin", origin)
			request.Header.Set("Access-Control-Request-Method", http.MethodGet)
			response := httptest.NewRecorder()
			app.ServeHTTP(response, request)
			Expect(response.Header().Get("Access-Control-Allow-Origin")).To(Equal(origin), "origin %s", origin)
		}
	})
})
