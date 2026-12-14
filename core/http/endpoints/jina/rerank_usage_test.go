package jina

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"

	"github.com/labstack/echo/v4"
	"github.com/mudler/LocalAI/core/config"
	"github.com/mudler/LocalAI/core/http/middleware"
	"github.com/mudler/LocalAI/core/schema"
	grpcPkg "github.com/mudler/LocalAI/pkg/grpc"
	pb "github.com/mudler/LocalAI/pkg/grpc/proto"
	"github.com/mudler/LocalAI/pkg/model"
	"github.com/mudler/LocalAI/pkg/system"
	ggrpc "google.golang.org/grpc"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

type rerankUsageBackend struct {
	grpcPkg.Backend
	result *pb.RerankResult
}

func (b *rerankUsageBackend) HealthCheck(context.Context) (bool, error) { return true, nil }
func (b *rerankUsageBackend) IsBusy() bool                              { return false }
func (b *rerankUsageBackend) Rerank(context.Context, *pb.RerankRequest, ...ggrpc.CallOption) (*pb.RerankResult, error) {
	return b.result, nil
}

var _ = Describe("Rerank endpoint usage", func() {
	serve := func(usage *pb.Usage) (echo.Context, *httptest.ResponseRecorder) {
		fake := &rerankUsageBackend{result: &pb.RerankResult{
			Usage: usage,
			Results: []*pb.DocumentResult{
				{Index: 0, Text: "first", RelevanceScore: 0.9},
			},
		}}
		loader := model.NewModelLoader(&system.SystemState{})
		loader.SetModelRouter(func(_ context.Context, id string, _, _, _, _ string, _ *pb.ModelOptions, _ bool) (*model.Model, error) {
			return model.NewModelWithClient(id, "test://usage", fake), nil
		})

		threads := 1
		cfg := &config.ModelConfig{
			Name:    "reranker-usage",
			Backend: "test",
			Threads: &threads,
		}
		cfg.SetDefaults()
		cfg.Name = "reranker-usage"
		cfg.Model = "reranker.gguf"

		e := echo.New()
		req := httptest.NewRequest(http.MethodPost, "/v1/rerank", nil)
		rec := httptest.NewRecorder()
		c := e.NewContext(req, rec)
		input := &schema.JINARerankRequest{
			Query:     "query",
			Documents: []string{"first", "second"},
		}
		input.Model = "reranker-usage"
		c.Set(middleware.CONTEXT_LOCALS_KEY_LOCALAI_REQUEST, input)
		c.Set(middleware.CONTEXT_LOCALS_KEY_MODEL_CONFIG, cfg)

		appCfg := config.NewApplicationConfig(config.WithSystemState(&system.SystemState{}))
		Expect(JINARerankEndpoint(nil, loader, appCfg)(c)).To(Succeed())
		Expect(rec.Code).To(Equal(http.StatusOK))
		return c, rec
	}

	It("returns the prompt tokens the backend reported", func() {
		_, rec := serve(&pb.Usage{PromptTokens: 42, TotalTokens: 42})

		var resp schema.JINARerankResponse
		Expect(json.Unmarshal(rec.Body.Bytes(), &resp)).To(Succeed())
		Expect(resp.Usage.PromptTokens).To(Equal(42))
		Expect(resp.Usage.TotalTokens).To(Equal(42))
	})

	It("returns zero usage when the backend omits the usage message", func() {
		_, rec := serve(nil)

		var resp schema.JINARerankResponse
		Expect(json.Unmarshal(rec.Body.Bytes(), &resp)).To(Succeed())
		Expect(resp.Usage.PromptTokens).To(BeZero())
		Expect(resp.Usage.TotalTokens).To(BeZero())
	})
})
