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

var _ = Describe("Embeddings endpoint encoding_format", func() {
	serve := func(encodingFormat string) (*httptest.ResponseRecorder, error) {
		fake := &embeddingUsageOpenAIBackend{result: &pb.EmbeddingResult{
			Embeddings: []float32{1, 2},
			Layout:     pb.EmbeddingLayout_EMBEDDING_LAYOUT_FINAL,
		}}
		loader := model.NewModelLoader(&system.SystemState{})
		loader.SetModelRouter(func(_ context.Context, id string, _, _, _, _ string, _ *pb.ModelOptions, _ bool) (*model.Model, error) {
			return model.NewModelWithClient(id, "test://encoding", fake), nil
		})

		threads := 1
		cfg := &config.ModelConfig{
			Name:         "bge-encoding",
			Backend:      "test",
			Threads:      &threads,
			InputStrings: []string{"hello"},
		}
		cfg.SetDefaults()
		cfg.Name = "bge-encoding"
		cfg.Model = "bge.gguf"

		e := echo.New()
		req := httptest.NewRequest(http.MethodPost, "/v1/embeddings", nil)
		rec := httptest.NewRecorder()
		c := e.NewContext(req, rec)
		input := &schema.OpenAIRequest{Context: context.Background()}
		input.Model = "bge-encoding"
		input.EncodingFormat = encodingFormat
		c.Set(middleware.CONTEXT_LOCALS_KEY_LOCALAI_REQUEST, input)
		c.Set(middleware.CONTEXT_LOCALS_KEY_MODEL_CONFIG, cfg)

		appCfg := config.NewApplicationConfig(config.WithSystemState(&system.SystemState{}))
		return rec, EmbeddingsEndpoint(nil, loader, nil, appCfg)(c)
	}

	It("rejects an unknown encoding_format with 400", func() {
		_, err := serve("base_64")
		var httpErr *echo.HTTPError
		Expect(err).To(HaveOccurred())
		Expect(errors.As(err, &httpErr)).To(BeTrue())
		Expect(httpErr.Code).To(Equal(http.StatusBadRequest))
		Expect(httpErr.Message).To(ContainSubstring("encoding_format"))
	})

	It("still returns a float array by default and for float", func() {
		for _, f := range []string{"", "float"} {
			rec, err := serve(f)
			Expect(err).To(Succeed())
			Expect(rec.Code).To(Equal(http.StatusOK))
			Expect(rec.Body.String()).To(ContainSubstring(`"embedding":[1,2]`))
		}
	})

	It("still returns a base64 string for base64", func() {
		rec, err := serve("base64")
		Expect(err).To(Succeed())
		Expect(rec.Code).To(Equal(http.StatusOK))
		// float32 1 and 2 little-endian: 0000803f 00000040
		Expect(rec.Body.String()).To(ContainSubstring(`"embedding":"AACAPwAAAEA="`))
	})
})
