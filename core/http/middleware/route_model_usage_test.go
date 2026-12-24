//go:build auth

package middleware_test

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"

	"github.com/labstack/echo/v4"
	"github.com/mudler/LocalAI/core/config"
	"github.com/mudler/LocalAI/core/http/auth"
	httpMiddleware "github.com/mudler/LocalAI/core/http/middleware"
	"github.com/mudler/LocalAI/core/schema"
	"github.com/mudler/LocalAI/core/services/failover"
	"github.com/mudler/LocalAI/core/services/routing/billing"
	"github.com/mudler/LocalAI/core/services/routing/router"
	"github.com/mudler/LocalAI/pkg/model"
	"github.com/mudler/LocalAI/pkg/system"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

// These specs drive the real request parsing, RouteModel and UsageMiddleware
// together, then persist the captured usage record into an isolated auth DB.
// They pin the names a routed request contributes to per-model quota rules.
var _ = Describe("RouteModel usage accounting", func() {
	const (
		routerModel = "router"
		leafModel   = "leaf"
		aliasModel  = "alias"
		chainModel  = "chain"
	)

	routerTo := func(candidate string) string {
		return "name: " + routerModel + "\n" +
			"router:\n" +
			"  classifier: score\n" +
			"  classifier_model: " + leafModel + "\n" +
			"  fallback: " + candidate + "\n" +
			"  policies:\n" +
			"    - label: x\n" +
			"      description: y\n" +
			"  candidates:\n" +
			"    - model: " + candidate + "\n" +
			"      labels: [x]\n"
	}

	checkQuotas := func(userID, label string, captured *auth.UsageRecord, expectedRequests map[string]int64) {
		GinkgoHelper()
		db, err := auth.InitDB(":memory:")
		Expect(err).NotTo(HaveOccurred())
		user := &auth.User{
			ID:       userID,
			Email:    userID + "@example.com",
			Name:     "Quota User",
			Provider: auth.ProviderLocal,
			Role:     auth.RoleUser,
			Status:   auth.StatusActive,
			Subject:  userID,
		}
		Expect(db.Create(user).Error).To(Succeed())
		Expect(auth.RecordUsage(db, captured)).To(Succeed())

		max := int64(10)
		for modelName := range expectedRequests {
			_, err := auth.CreateOrUpdateQuotaRule(db, userID, modelName, &max, nil, 3600)
			Expect(err).NotTo(HaveOccurred(), "%s rule for %q", label, modelName)
		}

		statuses, err := auth.GetQuotaStatuses(db, userID)
		Expect(err).NotTo(HaveOccurred())
		byModel := map[string]auth.QuotaStatus{}
		for _, status := range statuses {
			byModel[status.Model] = status
		}
		for modelName, wantRequests := range expectedRequests {
			status, ok := byModel[modelName]
			Expect(ok).To(BeTrue(), "%s missing status for %q", label, modelName)
			Expect(status.CurrentRequests).To(Equal(wantRequests), "%s model %q", label, modelName)
			if wantRequests == 0 {
				Expect(status.CurrentTokens).To(BeZero(), "%s model %q", label, modelName)
			} else {
				Expect(status.CurrentTokens).To(Equal(captured.TotalTokens), "%s model %q", label, modelName)
			}
		}
	}

	run := func(configs map[string]string, requestedModel, userID string) *auth.UsageRecord {
		GinkgoHelper()
		dir := GinkgoT().TempDir()
		for name, body := range configs {
			Expect(os.WriteFile(filepath.Join(dir, name+".yaml"), []byte(body), 0o600)).To(Succeed())
		}
		ss := &system.SystemState{Model: system.Model{ModelsPath: dir}}
		appConfig := config.NewApplicationConfig()
		appConfig.SystemState = ss
		cl := config.NewModelConfigLoader(dir)
		Expect(cl.LoadModelConfigsFromPath(dir)).To(Succeed())
		re := httpMiddleware.NewRequestExtractor(cl, model.NewModelLoader(ss), appConfig)
		fm := failover.New(cl)
		fm.Sync()
		re.SetFailoverManager(fm)

		cap := &captureBackend{}
		fallbackUser := &auth.User{ID: userID, Name: "Quota User", Provider: auth.ProviderLocal}
		app := echo.New()
		app.POST("/v1/chat/completions", func(c echo.Context) error {
			input, ok := c.Get(httpMiddleware.CONTEXT_LOCALS_KEY_LOCALAI_REQUEST).(*schema.OpenAIRequest)
			Expect(ok).To(BeTrue())
			httpMiddleware.StampUsage(c, input.Model, 4, 3)
			return c.String(http.StatusOK, "ok")
		},
			httpMiddleware.UsageMiddleware(billing.NewRecorder(cap), fallbackUser),
			re.SetModelAndConfig(func() schema.LocalAIRequest { return new(schema.OpenAIRequest) }),
			func(next echo.HandlerFunc) echo.HandlerFunc {
				return func(c echo.Context) error {
					if err := re.SetOpenAIRequest(c); err != nil {
						return err
					}
					return next(c)
				}
			},
			httpMiddleware.RouteModel(cl, appConfig, nil, nil, httpMiddleware.OpenAIProbe, router.SourceChat,
				httpMiddleware.ClassifierDeps{Scorer: stubScorerFactory(&stubScorer{labelToLogProb: map[string]float64{"x": -0.01}})}),
		)

		body := fmt.Sprintf(`{"model":"%s","messages":[{"role":"user","content":"hi"}]}`, requestedModel)
		req := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		app.ServeHTTP(rec, req)
		Expect(rec.Code).To(Equal(http.StatusOK), rec.Body.String())
		Expect(cap.records).To(HaveLen(1), "one request must write exactly one usage row")
		return cap.records[0]
	}

	It("writes alias->router->leaf as requested alias, model leaf and served leaf", func() {
		const userID = "quota-usage-alias"
		captured := run(map[string]string{
			leafModel:   "name: " + leafModel + "\nbackend: fake\n",
			routerModel: routerTo(leafModel),
			aliasModel:  "name: " + aliasModel + "\nalias: " + routerModel + "\n",
		}, aliasModel, userID)

		Expect(captured.RequestedModel).To(Equal(aliasModel))
		Expect(captured.Model).To(Equal(leafModel))
		Expect(captured.ServedModel).To(Equal(leafModel))
		Expect(captured.PromptTokens).To(Equal(int64(4)))
		Expect(captured.CompletionTokens).To(Equal(int64(3)))
		Expect(captured.TotalTokens).To(Equal(int64(7)))

		checkQuotas(userID, "alias->router->leaf", captured, map[string]int64{
			aliasModel:  1,
			leafModel:   1,
			routerModel: 0,
			"":          1,
		})
	})

	It("writes router->chain->leaf as requested router, model chain and served leaf", func() {
		const userID = "quota-usage-chain"
		captured := run(map[string]string{
			leafModel:   "name: " + leafModel + "\nbackend: fake\n",
			"spare":     "name: spare\nbackend: fake\n",
			chainModel:  "name: " + chainModel + "\nfailover:\n  targets:\n    - model: " + leafModel + "\n    - model: spare\n",
			routerModel: routerTo(chainModel),
		}, routerModel, userID)

		Expect(captured.RequestedModel).To(Equal(routerModel))
		Expect(captured.Model).To(Equal(chainModel))
		Expect(captured.ServedModel).To(Equal(leafModel))
		Expect(captured.PromptTokens).To(Equal(int64(4)))
		Expect(captured.CompletionTokens).To(Equal(int64(3)))
		Expect(captured.TotalTokens).To(Equal(int64(7)))

		checkQuotas(userID, "router->chain->leaf", captured, map[string]int64{
			routerModel: 1,
			chainModel:  1,
			leafModel:   1,
			"":          1,
		})
	})

})
