// SPDX-License-Identifier: MIT
package openresponses

import (
	"context"
	"encoding/json"
	"errors"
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
		shutdown   context.CancelFunc
		appConfig  *config.ApplicationConfig
	)

	BeforeEach(func() {
		requestCtx, endRequest = context.WithCancel(context.WithValue(context.Background(), middleware.CorrelationIDKey, "corr-background"))
		DeferCleanup(func() { endRequest() })
		var appCtx context.Context
		appCtx, shutdown = context.WithCancel(context.Background())
		DeferCleanup(func() { shutdown() })
		appConfig = config.NewApplicationConfig(config.WithContext(appCtx))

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

	queue := func(stream bool) string {
		req := httptest.NewRequest(http.MethodPost, "/v1/responses", nil).WithContext(requestCtx)
		rec := httptest.NewRecorder()
		c := echo.New().NewContext(req, rec)
		background := true
		input := &schema.OpenResponsesRequest{Model: "test-model", Input: "hello", Background: &background, Stream: stream, Context: requestCtx, Cancel: endRequest}
		c.Set(middleware.CONTEXT_LOCALS_KEY_LOCALAI_REQUEST, input)
		c.Set(middleware.CONTEXT_LOCALS_KEY_MODEL_CONFIG, &config.ModelConfig{Name: "test-model"})
		handler := ResponsesEndpoint(nil, nil, templates.NewEvaluator(""), appConfig, nil)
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

	statusOf := func(id string) func() string {
		return func() string {
			stored, err := GetGlobalStore().Get(id)
			Expect(err).ToNot(HaveOccurred())
			stored.mu.RLock()
			defer stored.mu.RUnlock()
			return stored.Response.Status
		}
	}

	It("replies that the response is queued", func() {
		queue(false)
	})

	DescribeTable("completes after the request that queued it has ended", func(stream bool) {
		id := queue(stream)
		// net/http cancels a request's context once its handler returns.
		endRequest()

		var inferenceCtx context.Context
		Eventually(started).Should(Receive(&inferenceCtx))
		release()

		Eventually(statusOf(id)).Should(Equal(schema.ORStatusCompleted))
		Expect(inferenceCtx.Value(middleware.CorrelationIDKey)).To(Equal("corr-background"))
	},
		Entry("without streaming", false),
		Entry("streaming", true),
	)

	DescribeTable("records why it failed when the inference fails", func(stream bool) {
		backend.ModelInferenceFunc = func(
			ctx context.Context, prompt string, messages schema.Messages,
			images, videos, audios []string, loader *model.ModelLoader,
			cfg *config.ModelConfig, cl *config.ModelConfigLoader, app *config.ApplicationConfig,
			tokenCallback func(string, backend.TokenUsage) bool, tools, toolChoice string,
			logprobs, topLogprobs *int, logitBias map[string]float64, metadata map[string]string,
		) (func() (backend.LLMResponse, error), error) {
			defer close(returned)
			return nil, errors.New("backend exploded")
		}
		id := queue(stream)
		Eventually(statusOf(id)).Should(Equal(schema.ORStatusFailed))

		stored, err := GetGlobalStore().Get(id)
		Expect(err).ToNot(HaveOccurred())
		stored.mu.RLock()
		respErr := stored.Response.Error
		stored.mu.RUnlock()
		Expect(respErr).ToNot(BeNil())
		Expect(respErr.Message).To(ContainSubstring("backend exploded"))

		if stream {
			events, err := GetGlobalStore().GetEventsAfter(id, 0)
			Expect(err).ToNot(HaveOccurred())
			Expect(events).ToNot(BeEmpty())
			last := events[len(events)-1]
			Expect(last.EventType).To(Equal("response.failed"))
			Expect(last.SequenceNumber).To(BeNumerically(">", events[0].SequenceNumber))
			var event schema.ORStreamEvent
			Expect(json.Unmarshal(last.Data, &event)).To(Succeed())
			Expect(event.Response).ToNot(BeNil())
			Expect(event.Response.Status).To(Equal(schema.ORStatusFailed))
			Expect(event.Response.Error).ToNot(BeNil())
			Expect(event.Response.Error.Message).To(ContainSubstring("backend exploded"))
		}
	},
		Entry("without streaming", false),
		Entry("streaming", true),
	)

	It("stops the inference when the application shuts down", func() {
		id := queue(false)

		var inferenceCtx context.Context
		Eventually(started).Should(Receive(&inferenceCtx))
		shutdown()

		Eventually(inferenceCtx.Done()).Should(BeClosed())
		Eventually(statusOf(id)).Should(Equal(schema.ORStatusFailed))
	})

	It("stops the inference when the response is cancelled", func() {
		id := queue(false)

		var inferenceCtx context.Context
		Eventually(started).Should(Receive(&inferenceCtx))
		_, err := GetGlobalStore().Cancel(id)
		Expect(err).ToNot(HaveOccurred())

		Eventually(inferenceCtx.Done()).Should(BeClosed())
		Consistently(statusOf(id)).Should(Equal(schema.ORStatusCancelled))
	})
})
