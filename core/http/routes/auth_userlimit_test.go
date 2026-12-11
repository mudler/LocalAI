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
	authpkg "github.com/mudler/LocalAI/core/http/auth"
	"github.com/mudler/LocalAI/pkg/system"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

var _ = Describe("POST /api/auth/register at the user limit", func() {
	const password = "correct-horse-battery-staple-42"
	var (
		app    *echo.Echo
		appAt  *application.Application
		cancel context.CancelFunc
	)

	BeforeEach(func() {
		dir := GinkgoT().TempDir()
		models, backends := filepath.Join(dir, "models"), filepath.Join(dir, "backends")
		Expect(os.Mkdir(models, 0750)).To(Succeed())
		Expect(os.Mkdir(backends, 0750)).To(Succeed())
		state, err := system.GetSystemState(system.WithBackendPath(backends), system.WithModelPath(models))
		Expect(err).ToNot(HaveOccurred())

		var ctx context.Context
		ctx, cancel = context.WithCancel(context.Background())
		appAt, err = application.New(
			config.WithContext(ctx),
			config.WithSystemState(state),
			config.WithAuthEnabled(true),
			config.WithAuthDatabaseURL(":memory:"),
			config.WithAuthAPIKeyHMACSecret("test-secret-user-limit"),
		)
		Expect(err).ToNot(HaveOccurred())
		app, err = API(appAt)
		Expect(err).ToNot(HaveOccurred())
		DeferCleanup(func() { authpkg.SetUserLimitSource(nil) })
	})

	AfterEach(func() { cancel() })

	post := func(path, email string) (int, map[string]any) {
		body := `{"email":"` + email + `","password":"` + password + `"}`
		req := httptest.NewRequest(http.MethodPost, path, strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Sec-Fetch-Site", "same-origin")
		rec := httptest.NewRecorder()
		app.ServeHTTP(rec, req)
		var out map[string]any
		_ = json.Unmarshal(rec.Body.Bytes(), &out)
		return rec.Code, out
	}

	It("refuses a new email, keeps the duplicate response, and lets an existing user sign in", func() {
		authpkg.SetUserLimitSource(func() int { return 1 })

		code, out := post("/api/auth/register", "first@example.test")
		Expect(code).To(Equal(http.StatusCreated), "%v", out)

		code, out = post("/api/auth/register", "second@example.test")
		Expect(code).To(Equal(http.StatusForbidden), "%v", out)
		Expect(out["error"]).To(Equal("user_limit_reached"))
		Expect(out["message"]).To(Equal("This server has reached its user limit. Ask an administrator."))

		var n int64
		Expect(appAt.AuthDB().Model(&authpkg.User{}).Count(&n).Error).To(Succeed())
		Expect(n).To(Equal(int64(1)))

		code, out = post("/api/auth/register", "first@example.test")
		Expect(code).To(Equal(http.StatusCreated), "%v", out)
		Expect(out["message"]).To(Equal("registration processed"))

		code, out = post("/api/auth/login", "first@example.test")
		Expect(code).To(Equal(http.StatusOK), "%v", out)
	})
})
