package openai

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

type embeddingUsageOpenAIBackend struct {
	grpcPkg.Backend
	result *pb.EmbeddingResult
}

func (b *embeddingUsageOpenAIBackend) HealthCheck(context.Context) (bool, error) { return true, nil }
func (b *embeddingUsageOpenAIBackend) IsBusy() bool                              { return false }
func (b *embeddingUsageOpenAIBackend) Embeddings(context.Context, *pb.PredictOptions, ...ggrpc.CallOption) (*pb.EmbeddingResult, error) {
	return b.result, nil
}

var _ = Describe("Embeddings endpoint usage", func() {
	serve := func(promptTokens int32) (echo.Context, *httptest.ResponseRecorder) {
		fake := &embeddingUsageOpenAIBackend{result: &pb.EmbeddingResult{
			Embeddings:   []float32{1, 2},
			PromptTokens: promptTokens,
			Layout:       pb.EmbeddingLayout_EMBEDDING_LAYOUT_FINAL,
		}}
		loader := model.NewModelLoader(&system.SystemState{})
		loader.SetModelRouter(func(_ context.Context, id string, _, _, _, _ string, _ *pb.ModelOptions, _ bool) (*model.Model, error) {
			return model.NewModelWithClient(id, "test://usage", fake), nil
		})

		threads := 1
		cfg := &config.ModelConfig{
			Name:         "bge-usage",
			Backend:      "test",
			Threads:      &threads,
			InputStrings: []string{"hello", "world"},
		}
		cfg.SetDefaults()
		cfg.Name = "bge-usage"
		cfg.Model = "bge.gguf"

		e := echo.New()
		req := httptest.NewRequest(http.MethodPost, "/v1/embeddings", nil)
		rec := httptest.NewRecorder()
		c := e.NewContext(req, rec)
		input := &schema.OpenAIRequest{Context: context.Background()}
		input.Model = "bge-usage"
		c.Set(middleware.CONTEXT_LOCALS_KEY_LOCALAI_REQUEST, input)
		c.Set(middleware.CONTEXT_LOCALS_KEY_MODEL_CONFIG, cfg)

		appCfg := config.NewApplicationConfig(config.WithSystemState(&system.SystemState{}))
		Expect(EmbeddingsEndpoint(nil, loader, nil, appCfg)(c)).To(Succeed())
		Expect(rec.Code).To(Equal(http.StatusOK))
		return c, rec
	}

	It("sums prompt tokens over inputs and returns them in usage", func() {
		c, rec := serve(7)

		var resp schema.OpenAIResponse
		Expect(json.Unmarshal(rec.Body.Bytes(), &resp)).To(Succeed())
		Expect(resp.Data).To(HaveLen(2))
		Expect(resp.Usage).NotTo(BeNil())
		Expect(resp.Usage.PromptTokens).To(Equal(14))
		Expect(resp.Usage.TotalTokens).To(Equal(14))

		prompt, ok := c.Get(middleware.ContextKeyPromptTokens).(int64)
		Expect(ok).To(BeTrue())
		Expect(prompt).To(Equal(int64(14)))
	})

	It("leaves usage out and stamps zero when the backend reports no count", func() {
		c, rec := serve(0)

		var resp schema.OpenAIResponse
		Expect(json.Unmarshal(rec.Body.Bytes(), &resp)).To(Succeed())
		Expect(resp.Data).To(HaveLen(2))
		Expect(resp.Usage).To(BeNil())

		prompt, ok := c.Get(middleware.ContextKeyPromptTokens).(int64)
		Expect(ok).To(BeTrue())
		Expect(prompt).To(BeZero())
		Expect(c.Get(middleware.ContextKeyResponseModel)).To(Equal("bge-usage"))
	})
})
