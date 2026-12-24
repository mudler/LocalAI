package middleware_test

import (
	"context"
	"net/http"
	"os"
	"path/filepath"

	"github.com/labstack/echo/v4"
	"github.com/mudler/LocalAI/core/config"
	"github.com/mudler/LocalAI/core/http/auth"
	. "github.com/mudler/LocalAI/core/http/middleware"
	"github.com/mudler/LocalAI/pkg/system"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

// The allowlist and the quotas must apply to the candidate a router picks, not
// only to the router model the client named.
var _ = Describe("RouteModel candidate access", func() {
	var (
		modelDir  string
		appConfig *config.ApplicationConfig
		loader    *config.ModelConfigLoader
		store     *fakeDecisionStore
		codeHeavy *stubScorer
	)

	BeforeEach(func() {
		d, err := os.MkdirTemp("", "router-access-*")
		Expect(err).NotTo(HaveOccurred())
		modelDir = d
		appConfig = &config.ApplicationConfig{
			Context:     context.Background(),
			SystemState: &system.SystemState{Model: system.Model{ModelsPath: modelDir}},
		}
		loader = config.NewModelConfigLoader(modelDir)
		store = &fakeDecisionStore{}
		writeCandidate(modelDir, "small-model")
		writeCandidate(modelDir, "big-model")
		writeCandidate(modelDir, "qwen3-0.6b")
		// code-generation dominates: only big-model covers it
		codeHeavy = &stubScorer{labelToLogProb: map[string]float64{"code-generation": -0.05, "casual-chat": -3.0, "math-reasoning": -4.0}}
	})

	AfterEach(func() { _ = os.RemoveAll(modelDir) })

	deny := func(models ...string) func(echo.Context, string) *auth.ModelDenied {
		return func(_ echo.Context, m string) *auth.ModelDenied {
			for _, d := range models {
				if d == m {
					return &auth.ModelDenied{Status: http.StatusForbidden, Type: "authorization_error", Message: "access denied to model: " + m}
				}
			}
			return nil
		}
	}

	It("serves the chosen candidate when the user may use it", func() {
		cfg := newScoreRouterModel(modelDir, "smart-router")
		rec, err := runRouterWithDeps(loader, appConfig, store, cfg, openAIChat("debug my Go null pointer"),
			ClassifierDeps{Scorer: stubScorerFactory(codeHeavy), CandidateAccess: deny("small-model")})
		Expect(err).NotTo(HaveOccurred())
		Expect(rec.Body.String()).To(Equal("served:big-model"))
	})

	It("serves the router's fallback when the candidate is not allowed", func() {
		cfg := newScoreRouterModel(modelDir, "smart-router")
		rec, err := runRouterWithDeps(loader, appConfig, store, cfg, openAIChat("debug my Go null pointer"),
			ClassifierDeps{Scorer: stubScorerFactory(codeHeavy), CandidateAccess: deny("big-model")})
		Expect(err).NotTo(HaveOccurred())
		Expect(rec.Code).To(Equal(http.StatusOK))
		Expect(rec.Body.String()).To(Equal("served:qwen3-0.6b"))
		Expect(store.records).To(HaveLen(1))
		Expect(store.records[0].ServedModel).To(Equal("qwen3-0.6b"))
	})

	It("refuses the request when neither the candidate nor the fallback is allowed", func() {
		cfg := newScoreRouterModel(modelDir, "smart-router")
		rec, err := runRouterWithDeps(loader, appConfig, store, cfg, openAIChat("debug my Go null pointer"),
			ClassifierDeps{Scorer: stubScorerFactory(codeHeavy), CandidateAccess: deny("big-model", "qwen3-0.6b")})
		Expect(err).NotTo(HaveOccurred())
		Expect(rec.Code).To(Equal(http.StatusForbidden))
		Expect(rec.Body.String()).To(ContainSubstring("access denied to model: big-model"))
	})

	It("passes a quota refusal on with Retry-After", func() {
		cfg := newScoreRouterModel(modelDir, "smart-router")
		quota := func(_ echo.Context, m string) *auth.ModelDenied {
			return &auth.ModelDenied{Status: http.StatusTooManyRequests, Type: "quota_exceeded", Message: "quota exceeded for " + m, RetryAfter: 60}
		}
		rec, err := runRouterWithDeps(loader, appConfig, store, cfg, openAIChat("debug my Go null pointer"),
			ClassifierDeps{Scorer: stubScorerFactory(codeHeavy), CandidateAccess: quota})
		Expect(err).NotTo(HaveOccurred())
		Expect(rec.Code).To(Equal(http.StatusTooManyRequests))
		Expect(rec.Header().Get("Retry-After")).To(Equal("60"))
	})

	It("does not serve a fallback that is itself a router", func() {
		cfg := newScoreRouterModel(modelDir, "smart-router")
		Expect(os.WriteFile(filepath.Join(modelDir, "nested-router.yaml"), []byte(`name: nested-router
router:
  candidates:
    - model: big-model
      labels: [code-generation]
`), 0o600)).To(Succeed())
		cfg.Router.Fallback = "nested-router"
		_, err := runRouterWithDeps(loader, appConfig, store, cfg, openAIChat("debug my Go null pointer"),
			ClassifierDeps{Scorer: stubScorerFactory(codeHeavy), CandidateAccess: deny("big-model")})
		Expect(err).To(MatchError(ContainSubstring("depth-1 invariant")))
	})
})
