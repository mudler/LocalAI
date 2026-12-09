//go:build auth

package http_test

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"

	"github.com/labstack/echo/v4"
	"github.com/mudler/LocalAI/core/application"
	"github.com/mudler/LocalAI/core/config"
	. "github.com/mudler/LocalAI/core/http"
	"github.com/mudler/LocalAI/core/http/auth"
	"github.com/mudler/LocalAI/core/services/reclaim"
	"github.com/mudler/LocalAI/pkg/system"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

// The storage routes are for administrators. This runs them on a real
// application with a real models directory, so it also proves that the models
// collector is wired: the plan lists an installed model and a real run
// removes its files.
var _ = Describe("Storage reclaim routes", func() {
	const secret = "storage-secret"

	var (
		e      *echo.Echo
		admin  string
		user   string
		models string
	)

	do := func(method, path, key string, body any) (int, map[string]any) {
		var rd *bytes.Reader
		if body != nil {
			b, err := json.Marshal(body)
			Expect(err).NotTo(HaveOccurred())
			rd = bytes.NewReader(b)
		} else {
			rd = bytes.NewReader(nil)
		}
		req := httptest.NewRequest(method, path, rd)
		req.Header.Set("Content-Type", "application/json")
		if key != "" {
			req.Header.Set("Authorization", "Bearer "+key)
		}
		rec := httptest.NewRecorder()
		e.ServeHTTP(rec, req)
		out := map[string]any{}
		_ = json.Unmarshal(rec.Body.Bytes(), &out)
		return rec.Code, out
	}

	install := func(name string, size int) {
		Expect(os.WriteFile(filepath.Join(models, name+".yaml"),
			[]byte("name: "+name+"\nbackend: llama-cpp\nparameters:\n  model: "+name+".gguf\n"), 0o644)).To(Succeed())
		Expect(os.WriteFile(filepath.Join(models, name+".gguf"), make([]byte, size), 0o644)).To(Succeed())
	}

	BeforeEach(func() {
		dir, err := filepath.EvalSymlinks(GinkgoT().TempDir())
		Expect(err).NotTo(HaveOccurred())
		models = filepath.Join(dir, "models")
		backends := filepath.Join(dir, "backends")
		Expect(os.Mkdir(models, 0o750)).To(Succeed())
		Expect(os.Mkdir(backends, 0o750)).To(Succeed())
		install("first", 600)
		install("second", 600)
		state, err := system.GetSystemState(system.WithModelPath(models), system.WithBackendPath(backends))
		Expect(err).NotTo(HaveOccurred())
		ctx, cancel := context.WithCancel(context.Background())
		DeferCleanup(cancel)
		DeferCleanup(func() { config.SetProxyKeyResolver(nil) })

		app, err := application.New(
			config.WithContext(ctx), config.WithSystemState(state), config.WithDataPath(filepath.Join(dir, "data")),
			config.WithReclaim(config.ReclaimConfig{Models: reclaim.Settings{Enabled: true, MaxSize: "1000", MinFree: "0"}}),
			config.WithAuthEnabled(true), config.WithAuthDatabaseURL(":memory:"), config.WithAuthAPIKeyHMACSecret(secret),
		)
		Expect(err).NotTo(HaveOccurred())
		DeferCleanup(func() { _ = app.Shutdown() })

		db := app.AuthDB()
		keyFor := func(id, role string) string {
			Expect(db.Create(&auth.User{ID: id, Email: id + "@example.test", Name: id, Role: role, Status: auth.StatusActive, Provider: auth.ProviderLocal}).Error).To(Succeed())
			plain, _, err := auth.CreateAPIKey(db, id, "test", role, secret, nil)
			Expect(err).NotTo(HaveOccurred())
			return plain
		}
		admin, user = keyFor("root", auth.RoleAdmin), keyFor("plain", auth.RoleUser)

		e, err = API(app)
		Expect(err).NotTo(HaveOccurred())
	})

	It("refuses an anonymous caller and a plain user", func() {
		for _, r := range [][2]string{{http.MethodGet, "/api/storage"}, {http.MethodPost, "/api/storage/reclaim"}} {
			code, _ := do(r[0], r[1], "", map[string]any{"category": "models", "dry_run": false})
			Expect(code).To(Equal(http.StatusUnauthorized), r[1])
			code, _ = do(r[0], r[1], user, map[string]any{"category": "models", "dry_run": false})
			Expect(code).To(Equal(http.StatusForbidden), r[1])
		}
		Expect(filepath.Join(models, "first.gguf")).To(BeAnExistingFile())
	})

	It("shows the installed models to an administrator", func() {
		code, body := do(http.MethodGet, "/api/storage", admin, nil)
		Expect(code).To(Equal(http.StatusOK))
		m := body["categories"].([]any)[0].(map[string]any)
		Expect(m["category"]).To(Equal("models"))
		Expect(m["available"]).To(BeTrue())
		Expect(m["enabled"]).To(BeTrue())
		Expect(m["item_count"]).To(BeEquivalentTo(2))
		Expect(m["used_bytes"]).To(BeEquivalentTo(1200))
	})

	It("plans, then deletes the least recently used model", func() {
		code, body := do(http.MethodPost, "/api/storage/reclaim", admin, map[string]any{"category": "models", "dry_run": true})
		Expect(code).To(Equal(http.StatusOK))
		Expect(body["evict"].([]any)).To(HaveLen(1))
		Expect(filepath.Join(models, "first.gguf")).To(BeAnExistingFile())
		Expect(filepath.Join(models, "second.gguf")).To(BeAnExistingFile())

		code, body = do(http.MethodPost, "/api/storage/reclaim", admin, map[string]any{"category": "models", "dry_run": false})
		Expect(code).To(Equal(http.StatusOK), body)
		Expect(body["deleted"].([]any)).To(HaveLen(1))
		gone := body["deleted"].([]any)[0].(map[string]any)["id"].(string)
		Expect(filepath.Join(models, gone+".yaml")).NotTo(BeAnExistingFile())
		Expect(filepath.Join(models, gone+".gguf")).NotTo(BeAnExistingFile())
		_, status := do(http.MethodGet, "/api/storage", admin, nil)
		Expect(status["recent_events"].([]any)).To(HaveLen(1))
	})
})
