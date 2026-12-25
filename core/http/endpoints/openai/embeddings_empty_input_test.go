package openai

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

var _ = Describe("Embeddings endpoint empty input", func() {
	// serve runs the endpoint with the inputs the request middleware would
	// have left on the per-request config: nothing for "", [] or a missing
	// input, since the middleware drops an empty string and an empty array
	// adds no entries.
	serve := func(inputStrings []string, inputTokens [][]int) (*httptest.ResponseRecorder, error) {
		fake := &embeddingUsageOpenAIBackend{result: &pb.EmbeddingResult{
			Embeddings: []float32{1, 2},
			Layout:     pb.EmbeddingLayout_EMBEDDING_LAYOUT_FINAL,
		}}
		loader := model.NewModelLoader(&system.SystemState{})
		loader.SetModelRouter(func(_ context.Context, id string, _, _, _, _ string, _ *pb.ModelOptions, _ bool) (*model.Model, error) {
			return model.NewModelWithClient(id, "test://empty", fake), nil
		})

		threads := 1
		cfg := &config.ModelConfig{
			Name:         "bge-empty",
			Backend:      "test",
			Threads:      &threads,
			InputStrings: inputStrings,
			InputToken:   inputTokens,
		}
		cfg.SetDefaults()
		cfg.Name = "bge-empty"
		cfg.Model = "bge.gguf"

		e := echo.New()
		req := httptest.NewRequest(http.MethodPost, "/v1/embeddings", nil)
		rec := httptest.NewRecorder()
		c := e.NewContext(req, rec)
		input := &schema.OpenAIRequest{Context: context.Background()}
		input.Model = "bge-empty"
		c.Set(middleware.CONTEXT_LOCALS_KEY_LOCALAI_REQUEST, input)
		c.Set(middleware.CONTEXT_LOCALS_KEY_MODEL_CONFIG, cfg)

		appCfg := config.NewApplicationConfig(config.WithSystemState(&system.SystemState{}))
		return rec, EmbeddingsEndpoint(nil, loader, nil, appCfg)(c)
	}

	It("rejects a request with nothing to embed with 400", func() {
		_, err := serve(nil, nil)
		var httpErr *echo.HTTPError
		Expect(err).To(HaveOccurred())
		Expect(errors.As(err, &httpErr)).To(BeTrue())
		Expect(httpErr.Code).To(Equal(http.StatusBadRequest))
		Expect(httpErr.Message).To(ContainSubstring("input is required"))
	})

	It("still embeds a single string", func() {
		rec, err := serve([]string{"hello"}, nil)
		Expect(err).To(Succeed())
		Expect(rec.Code).To(Equal(http.StatusOK))
		Expect(rec.Body.String()).To(ContainSubstring(`"embedding":[1,2]`))
	})

	It("still embeds a single array of token ids", func() {
		rec, err := serve(nil, [][]int{{1, 2, 3}})
		Expect(err).To(Succeed())
		Expect(rec.Code).To(Equal(http.StatusOK))
		Expect(rec.Body.String()).To(ContainSubstring(`"embedding":[1,2]`))
	})
})
