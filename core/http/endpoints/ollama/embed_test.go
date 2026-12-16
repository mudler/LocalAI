package ollama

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

type embedUsageBackend struct {
	grpcPkg.Backend
	promptTokens int32
}

func (b *embedUsageBackend) HealthCheck(context.Context) (bool, error) { return true, nil }
func (b *embedUsageBackend) IsBusy() bool                              { return false }
func (b *embedUsageBackend) Embeddings(context.Context, *pb.PredictOptions, ...ggrpc.CallOption) (*pb.EmbeddingResult, error) {
	return &pb.EmbeddingResult{
		Embeddings:   []float32{1, 2},
		PromptTokens: b.promptTokens,
		Layout:       pb.EmbeddingLayout_EMBEDDING_LAYOUT_FINAL,
	}, nil
}

var _ = Describe("Ollama embed usage", func() {
	DescribeTable("returns and stamps the prompt tokens",
		func(reported int32, expected int) {
			loader := model.NewModelLoader(&system.SystemState{})
			loader.SetModelRouter(func(_ context.Context, id string, _, _, _, _ string, _ *pb.ModelOptions, _ bool) (*model.Model, error) {
				return model.NewModelWithClient(id, "test://usage", &embedUsageBackend{promptTokens: reported}), nil
			})

			threads := 1
			cfg := &config.ModelConfig{Name: "embed-usage", Backend: "test", Threads: &threads}
			cfg.SetDefaults()
			cfg.Model = "embed.gguf"

			rec := httptest.NewRecorder()
			c := echo.New().NewContext(httptest.NewRequest(http.MethodPost, "/api/embed", nil), rec)
			c.Set(middleware.CONTEXT_LOCALS_KEY_LOCALAI_REQUEST, &schema.OllamaEmbedRequest{
				Model: "embed-usage",
				Input: []any{"12345678", "123456789012"},
			})
			c.Set(middleware.CONTEXT_LOCALS_KEY_MODEL_CONFIG, cfg)

			appCfg := config.NewApplicationConfig(config.WithSystemState(&system.SystemState{}))
			Expect(EmbedEndpoint(nil, loader, appCfg)(c)).To(Succeed())
			Expect(rec.Code).To(Equal(http.StatusOK))

			var resp schema.OllamaEmbedResponse
			Expect(json.Unmarshal(rec.Body.Bytes(), &resp)).To(Succeed())
			Expect(resp.Embeddings).To(HaveLen(2))
			Expect(resp.PromptEvalCount).To(Equal(expected))
			Expect(c.Get(middleware.ContextKeyResponseModel)).To(Equal("embed-usage"))
			Expect(c.Get(middleware.ContextKeyPromptTokens)).To(Equal(int64(expected)))
			Expect(c.Get(middleware.ContextKeyCompletionTokens)).To(Equal(int64(0)))
		},
		Entry("as the backend reports them", int32(7), 14),
		// len/4 of each input: 2 + 3.
		Entry("as an estimate when the backend reports none", int32(0), 5),
	)
})
