// SPDX-License-Identifier: MIT
package openresponses

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync"

	"github.com/labstack/echo/v4"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/mudler/LocalAI/core/backend"
	"github.com/mudler/LocalAI/core/config"
	"github.com/mudler/LocalAI/core/http/middleware"
	"github.com/mudler/LocalAI/core/schema"
	"github.com/mudler/LocalAI/core/templates"
	"github.com/mudler/LocalAI/pkg/model"
)

var _ = Describe("a background Open Responses request", func() {
	var (
		requestCtx context.Context
		endRequest context.CancelFunc
		started    chan context.Context
		release    func()
		returned   chan struct{}
	)

	BeforeEach(func() {
		requestCtx, endRequest = context.WithCancel(context.WithValue(context.Background(), middleware.CorrelationIDKey, "corr-background"))
		DeferCleanup(func() { endRequest() })

		// The inference parks until released, the way a model load or a long
		// generation keeps it busy after the queued reply has gone out.
		started = make(chan context.Context, 1)
		released := make(chan struct{})
		release = sync.OnceFunc(func() { close(released) })
		returned = make(chan struct{})
		original := backend.ModelInferenceFunc
		DeferCleanup(func() { backend.ModelInferenceFunc = original })
		backend.ModelInferenceFunc = func(
			ctx context.Context, prompt string, messages schema.Messages,
			images, videos, audios []string, loader *model.ModelLoader,
			cfg *config.ModelConfig, cl *config.ModelConfigLoader, app *config.ApplicationConfig,
			tokenCallback func(string, backend.TokenUsage) bool, tools, toolChoice string,
			logprobs, topLogprobs *int, logitBias map[string]float64, metadata map[string]string,
		) (func() (backend.LLMResponse, error), error) {
			defer close(returned)
			started <- ctx
			select {
			case <-released:
			case <-ctx.Done():
			}
			if err := ctx.Err(); err != nil {
				return nil, err
			}
			return func() (backend.LLMResponse, error) {
				return backend.LLMResponse{Response: "done"}, nil
			}, nil
		}
	})

	queue := func() string {
		req := httptest.NewRequest(http.MethodPost, "/v1/responses", nil).WithContext(requestCtx)
		rec := httptest.NewRecorder()
		c := echo.New().NewContext(req, rec)
		background := true
		input := &schema.OpenResponsesRequest{Model: "test-model", Input: "hello", Background: &background, Context: requestCtx, Cancel: endRequest}
		c.Set(middleware.CONTEXT_LOCALS_KEY_LOCALAI_REQUEST, input)
		c.Set(middleware.CONTEXT_LOCALS_KEY_MODEL_CONFIG, &config.ModelConfig{Name: "test-model"})
		handler := ResponsesEndpoint(nil, nil, templates.NewEvaluator(""), config.NewApplicationConfig(), nil)
		Expect(handler(c)).To(Succeed())
		Expect(rec.Code).To(Equal(http.StatusOK), rec.Body.String())

		var queued schema.ORResponseResource
		Expect(json.Unmarshal(rec.Body.Bytes(), &queued)).To(Succeed())
		Expect(queued.Status).To(Equal(schema.ORStatusQueued))
		DeferCleanup(func() {
			release()
			Eventually(returned).Should(BeClosed())
			GetGlobalStore().Delete(queued.ID)
		})
		return queued.ID
	}

	It("replies that the response is queued", func() {
		queue()
	})
})
