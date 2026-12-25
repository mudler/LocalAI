//go:build auth

package routes_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"

	"github.com/labstack/echo/v4"
	"github.com/mudler/LocalAI/core/application"
	"github.com/mudler/LocalAI/core/config"
	. "github.com/mudler/LocalAI/core/http"
	"github.com/mudler/LocalAI/core/http/auth"
	"github.com/mudler/LocalAI/pkg/system"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

var _ = Describe("Admin quota windows", Label("auth"), func() {
	const (
		staticKey = "static-key-quota-window"
		secret    = "test-secret-quota-window"
	)
	var (
		app     *echo.Echo
		appAt   *application.Application
		cancel  context.CancelFunc
		target  *auth.User
		baseURL string
	)

	BeforeEach(func() {
		dir := GinkgoT().TempDir()
		models, backends := filepath.Join(dir, "models"), filepath.Join(dir, "backends")
		Expect(os.Mkdir(models, 0750)).To(Succeed())
		Expect(os.Mkdir(backends, 0750)).To(Succeed())
		state, err := system.GetSystemState(system.WithBackendPath(backends), system.WithModelPath(models))
		Expect(err).NotTo(HaveOccurred())

		var ctx context.Context
		ctx, cancel = context.WithCancel(context.Background())
		appAt, err = application.New(
			config.WithContext(ctx),
			config.WithSystemState(state),
			config.WithApiKeys([]string{staticKey}),
			config.WithAuthEnabled(true),
			config.WithAuthDatabaseURL(":memory:"),
			config.WithAuthAPIKeyHMACSecret(secret),
		)
		Expect(err).NotTo(HaveOccurred())
		app, err = API(appAt)
		Expect(err).NotTo(HaveOccurred())

		target = &auth.User{
			ID:       "quota-window-target",
			Email:    "quota-window-target@example.test",
			Name:     "Quota Target",
			Provider: auth.ProviderLocal,
			Role:     auth.RoleUser,
			Status:   auth.StatusActive,
		}
		Expect(appAt.AuthDB().Create(target).Error).To(Succeed())
		baseURL = "/api/auth/admin/users/" + target.ID + "/quotas"
	})

	AfterEach(func() { cancel() })

	put := func(body map[string]any) (int, string) {
		raw, err := json.Marshal(body)
		Expect(err).NotTo(HaveOccurred())
		req := httptest.NewRequest(http.MethodPut, baseURL, strings.NewReader(string(raw)))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Authorization", "Bearer "+staticKey)
		req.Header.Set("Sec-Fetch-Site", "same-origin")
		rec := httptest.NewRecorder()
		app.ServeHTTP(rec, req)
		return rec.Code, rec.Body.String()
	}

	rule := func() (auth.QuotaRule, bool) {
		GinkgoHelper()
		var out auth.QuotaRule
		err := appAt.AuthDB().Where("user_id = ? AND model = ?", target.ID, "big-model").First(&out).Error
		if err != nil {
			return auth.QuotaRule{}, false
		}
		return out, true
	}

	It("refuses invalid windows on create and writes no rule", func() {
		for _, window := range []string{"0s", "-1h", "500ms"} {
			code, body := put(map[string]any{
				"model":        "big-model",
				"max_requests": 2,
				"window":       window,
			})
			Expect(code).To(Equal(http.StatusBadRequest), "%s: %s", window, body)
		}
		var count int64
		Expect(appAt.AuthDB().Model(&auth.QuotaRule{}).Where("user_id = ?", target.ID).Count(&count).Error).To(Succeed())
		Expect(count).To(BeZero())
	})

	It("keeps an existing rule on invalid update and saves a valid custom window", func() {
		code, body := put(map[string]any{
			"model":            "big-model",
			"max_requests":     5,
			"max_total_tokens": 100,
			"window":           "90m",
		})
		Expect(code).To(Equal(http.StatusOK), body)
		got, ok := rule()
		Expect(ok).To(BeTrue())
		Expect(got.WindowSeconds).To(Equal(int64(5400)))
		Expect(*got.MaxRequests).To(Equal(int64(5)))
		Expect(*got.MaxTotalTokens).To(Equal(int64(100)))

		for _, window := range []string{"0s", "-1h", "500ms"} {
			code, body = put(map[string]any{
				"model":            "big-model",
				"max_requests":     99,
				"max_total_tokens": 999,
				"window":           window,
			})
			Expect(code).To(Equal(http.StatusBadRequest), "%s: %s", window, body)
			got, ok = rule()
			Expect(ok).To(BeTrue())
			Expect(got.WindowSeconds).To(Equal(int64(5400)), window)
			Expect(*got.MaxRequests).To(Equal(int64(5)), window)
			Expect(*got.MaxTotalTokens).To(Equal(int64(100)), window)
		}

		code, body = put(map[string]any{
			"model":            "big-model",
			"max_requests":     7,
			"max_total_tokens": 200,
			"window":           "45m",
		})
		Expect(code).To(Equal(http.StatusOK), body)
		got, ok = rule()
		Expect(ok).To(BeTrue())
		Expect(got.WindowSeconds).To(Equal(int64(2700)))
		Expect(*got.MaxRequests).To(Equal(int64(7)))
		Expect(*got.MaxTotalTokens).To(Equal(int64(200)))
	})
})
