package middleware

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"

	"github.com/labstack/echo/v4"
	"github.com/mudler/LocalAI/core/backend"
	"github.com/mudler/LocalAI/core/config"
	"github.com/mudler/LocalAI/core/schema"
	"github.com/mudler/LocalAI/core/services/failover"
	"github.com/mudler/LocalAI/core/services/routing/router"
	"github.com/mudler/LocalAI/pkg/model"
	"github.com/mudler/LocalAI/pkg/system"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

// unavailableScorer sends every router to its fallback.
type unavailableScorer struct{}

func (unavailableScorer) Score(context.Context, string, int, []string) ([]backend.CandidateScore, error) {
	return nil, errors.New("no scorer")
}

var _ = Describe("routers and failover chains together", func() {
	const leaf = "backend: fake\n"
	routerTo := func(candidate string) string {
		return "router:\n  classifier: score\n  classifier_model: a\n  fallback: " + candidate +
			"\n  policies:\n    - label: x\n      description: y\n  candidates:\n    - model: " + candidate + "\n      labels: [x]\n"
	}
	chain := func(a, b string) string {
		return "failover:\n  targets:\n    - model: " + a + "\n    - model: " + b + "\n"
	}

	// run sends one chat for the model "outer" and returns the response and
	// the models that were tried.
	run := func(configs map[string]string, down ...string) (*httptest.ResponseRecorder, []string, *failover.Manager) {
		dir := GinkgoT().TempDir()
		for name, body := range configs {
			Expect(os.WriteFile(filepath.Join(dir, name+".yaml"), []byte("name: "+name+"\n"+body), 0o600)).To(Succeed())
		}
		ss := &system.SystemState{Model: system.Model{ModelsPath: dir}}
		appConfig := config.NewApplicationConfig()
		appConfig.SystemState = ss
		cl := config.NewModelConfigLoader(dir)
		Expect(cl.LoadModelConfigsFromPath(dir)).To(Succeed())
		re := NewRequestExtractor(cl, model.NewModelLoader(ss), appConfig)
		fm := failover.New(cl)
		fm.Sync()
		re.SetFailoverManager(fm)

		var calls []string
		app := echo.New()
		app.POST("/v1/chat/completions", func(c echo.Context) error {
			name := c.Get(CONTEXT_LOCALS_KEY_MODEL_CONFIG).(*config.ModelConfig).Name
			calls = append(calls, name)
			// A retry loop that does not end fails the spec, not the suite.
			if len(calls) >= 50 {
				return c.JSON(http.StatusBadRequest, "runaway")
			}
			for _, d := range down {
				if d == name {
					return errors.New("dial tcp: connection refused")
				}
			}
			return c.JSON(http.StatusOK, name)
		}, re.SetModelAndConfig(func() schema.LocalAIRequest { return new(schema.OpenAIRequest) }),
			RouteModel(cl, appConfig, nil, nil, OpenAIProbe, router.SourceChat, ClassifierDeps{
				Scorer: func(string) backend.Scorer { return unavailableScorer{} },
			}))
		req := httptest.NewRequest(http.MethodPost, "/v1/chat/completions",
			strings.NewReader(`{"model":"outer","messages":[{"role":"user","content":"hi"}]}`))
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		app.ServeHTTP(rec, req)
		return rec, calls, fm
	}

	It("moves a chain past a router whose plain candidate is down", func() {
		rec, calls, _ := run(map[string]string{"a": leaf, "p": leaf, "r": routerTo("a"), "outer": chain("r", "p")}, "a")
		Expect(rec.Code).To(Equal(http.StatusOK), rec.Body.String())
		Expect(calls).To(Equal([]string{"a", "p"}))
	})

	// One request cannot carry the retries of two chains, so the outer chain
	// does not use the router and does not count a failure against it.
	It("does not use a router that routes to a chain as a chain target", func() {
		rec, calls, fm := run(map[string]string{
			"a": leaf, "b": leaf, "p": leaf, "r": routerTo("inner"),
			"inner": chain("a", "b"), "outer": chain("r", "p"),
		}, "a", "b")
		Expect(rec.Code).To(Equal(http.StatusOK), rec.Body.String())
		Expect(calls).To(Equal([]string{"p"}))
		status, ok := fm.ChainStatus("outer")
		Expect(ok).To(BeTrue())
		Expect(status.Targets[0].State).To(Equal(failover.StateMissing))
	})

	It("refuses the request when no other target is left", func() {
		rec, calls, _ := run(map[string]string{
			"a": leaf, "b": leaf, "p": leaf, "r": routerTo("inner"),
			"inner": chain("a", "b"), "outer": chain("r", "p"),
		}, "a", "b", "p")
		Expect(rec.Code).To(BeNumerically(">=", 500))
		Expect(calls).To(Equal([]string{"p"}))
	})

	// The manager reads the configs when it syncs, so a router can still
	// reach a request before the next one.
	It("answers a late nesting with a request error that is not retried", func() {
		e := echo.New()
		c := e.NewContext(httptest.NewRequest(http.MethodPost, "/", nil), httptest.NewRecorder())
		nested := config.ModelConfig{Name: "inner", Failover: &config.FailoverConfig{}}
		_, err := resolveCandidateChain(c, &router.ResolveResult{ChosenConfig: &nested, RouterModel: "r"})
		Expect(err).To(MatchError(errNestedChain))
	})

	It("ends when every target of a chain candidate is down", func() {
		rec, calls, _ := run(map[string]string{"a": leaf, "b": leaf, "outer": routerTo("inner"), "inner": chain("a", "b")}, "a", "b")
		Expect(rec.Code).To(BeNumerically(">=", 500))
		Expect(calls).To(Equal([]string{"a", "b"}))
	})
})
