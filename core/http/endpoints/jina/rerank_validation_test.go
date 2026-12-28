package jina

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"

	"github.com/labstack/echo/v4"
	"github.com/mudler/LocalAI/core/config"
	"github.com/mudler/LocalAI/core/http/middleware"
	"github.com/mudler/LocalAI/core/schema"
	pb "github.com/mudler/LocalAI/pkg/grpc/proto"
	"github.com/mudler/LocalAI/pkg/model"
	"github.com/mudler/LocalAI/pkg/system"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

var _ = Describe("Rerank endpoint validation", func() {
	call := func(query string, documents []string) (error, bool) {
		backendCalled := false
		loader := model.NewModelLoader(&system.SystemState{})
		loader.SetModelRouter(func(_ context.Context, id string, _, _, _, _ string, _ *pb.ModelOptions, _ bool) (*model.Model, error) {
			backendCalled = true
			return model.NewModelWithClient(id, "test://validation", &rerankUsageBackend{result: &pb.RerankResult{}}), nil
		})

		threads := 1
		cfg := &config.ModelConfig{Name: "reranker-validation", Backend: "test", Threads: &threads}
		cfg.SetDefaults()
		cfg.Model = "reranker.gguf"

		e := echo.New()
		c := e.NewContext(httptest.NewRequest(http.MethodPost, "/v1/rerank", nil), httptest.NewRecorder())
		input := &schema.JINARerankRequest{Query: query, Documents: documents}
		input.Model = "reranker-validation"
		c.Set(middleware.CONTEXT_LOCALS_KEY_LOCALAI_REQUEST, input)
		c.Set(middleware.CONTEXT_LOCALS_KEY_MODEL_CONFIG, cfg)

		appCfg := config.NewApplicationConfig(config.WithSystemState(&system.SystemState{}))
		return JINARerankEndpoint(nil, loader, appCfg)(c), backendCalled
	}

	expectBadRequest := func(err error) {
		var he *echo.HTTPError
		Expect(errors.As(err, &he)).To(BeTrue(), "expected an HTTP error, got %v", err)
		Expect(he.Code).To(Equal(http.StatusBadRequest))
	}

	It("rejects an empty documents list with 400 before calling the backend", func() {
		err, backendCalled := call("query", []string{})
		expectBadRequest(err)
		Expect(backendCalled).To(BeFalse())
	})

	It("rejects a missing documents list with 400", func() {
		err, backendCalled := call("query", nil)
		expectBadRequest(err)
		Expect(backendCalled).To(BeFalse())
	})

	It("rejects an empty query with 400", func() {
		err, backendCalled := call("  ", []string{"a", "b"})
		expectBadRequest(err)
		Expect(backendCalled).To(BeFalse())
	})
})
