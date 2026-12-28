package openai

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"time"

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

type embeddingCancelOpenAIBackend struct {
	grpcPkg.Backend
	calls  atomic.Int32
	onCall func(callNum int)
}

func (b *embeddingCancelOpenAIBackend) HealthCheck(context.Context) (bool, error) {
	return true, nil
}

func (b *embeddingCancelOpenAIBackend) IsBusy() bool { return false }

func (b *embeddingCancelOpenAIBackend) Embeddings(context.Context, *pb.PredictOptions, ...ggrpc.CallOption) (*pb.EmbeddingResult, error) {
	n := int(b.calls.Add(1))
	if b.onCall != nil {
		b.onCall(n)
	}
	return &pb.EmbeddingResult{
		Embeddings:   []float32{float32(n), float32(n + 1)},
		PromptTokens: 3,
		Layout:       pb.EmbeddingLayout_EMBEDDING_LAYOUT_FINAL,
	}, nil
}

var _ = Describe("Embeddings endpoint cancellation", func() {
	invoke := func(reqCtx, inputCtx context.Context, inputStrings []string, inputTokens [][]int, onCall func(callNum int)) (*httptest.ResponseRecorder, error, int, int) {
		fake := &embeddingCancelOpenAIBackend{onCall: onCall}
		var routerCalls atomic.Int32
		loader := model.NewModelLoader(&system.SystemState{})
		loader.SetModelRouter(func(_ context.Context, id string, _, _, _, _ string, _ *pb.ModelOptions, _ bool) (*model.Model, error) {
			routerCalls.Add(1)
			return model.NewModelWithClient(id, "test://cancel", fake), nil
		})

		threads := 1
		cfg := &config.ModelConfig{
			Name:         "bge-cancel",
			Backend:      "test",
			Threads:      &threads,
			InputStrings: inputStrings,
			InputToken:   inputTokens,
		}
		cfg.SetDefaults()
		cfg.Name = "bge-cancel"
		cfg.Model = "bge.gguf"

		e := echo.New()
		req := httptest.NewRequest(http.MethodPost, "/v1/embeddings", nil)
		if reqCtx != nil {
			req = req.WithContext(reqCtx)
		}
		rec := httptest.NewRecorder()
		c := e.NewContext(req, rec)
		input := &schema.OpenAIRequest{Context: inputCtx}
		input.Model = "bge-cancel"
		c.Set(middleware.CONTEXT_LOCALS_KEY_LOCALAI_REQUEST, input)
		c.Set(middleware.CONTEXT_LOCALS_KEY_MODEL_CONFIG, cfg)

		appCfg := config.NewApplicationConfig(config.WithSystemState(&system.SystemState{}))
		err := EmbeddingsEndpoint(nil, loader, nil, appCfg)(c)
		return rec, err, int(fake.calls.Load()), int(routerCalls.Load())
	}

	It("stops InputStrings computation after input.Context is canceled mid-list", func() {
		inputCtx, cancel := context.WithCancel(context.Background())
		defer cancel()

		rec, err, calls, _ := invoke(context.Background(), inputCtx, []string{"a", "b", "c", "d", "e"}, nil, func(n int) {
			if n == 2 {
				cancel()
			}
		})
		Expect(err).To(MatchError(context.Canceled))
		Expect(calls).To(Equal(2))
		Expect(rec.Body.Len()).To(BeZero())
	})

	It("stops InputStrings computation when the HTTP request context is canceled while input.Context is still live", func() {
		reqCtx, cancel := context.WithCancel(context.Background())
		defer cancel()

		rec, err, calls, _ := invoke(reqCtx, context.Background(), []string{"a", "b", "c", "d", "e"}, nil, func(n int) {
			if n == 1 {
				cancel()
			}
		})
		Expect(err).To(MatchError(context.Canceled))
		Expect(calls).To(Equal(1))
		Expect(rec.Body.Len()).To(BeZero())
	})

	It("stops InputToken computation after input.Context is canceled mid-list", func() {
		inputCtx, cancel := context.WithCancel(context.Background())
		defer cancel()

		rec, err, calls, _ := invoke(context.Background(), inputCtx, nil, [][]int{{1, 2}, {3, 4}, {5, 6}, {7, 8}}, func(n int) {
			if n == 1 {
				cancel()
			}
		})
		Expect(err).To(MatchError(context.Canceled))
		Expect(calls).To(Equal(1))
		Expect(rec.Body.Len()).To(BeZero())
	})

	It("does not load or invoke the backend when input.Context is already canceled", func() {
		inputCtx, cancel := context.WithCancel(context.Background())
		cancel()

		rec, err, calls, routerCalls := invoke(context.Background(), inputCtx, []string{"a", "b", "c"}, nil, nil)
		Expect(err).To(MatchError(context.Canceled))
		Expect(calls).To(BeZero())
		Expect(routerCalls).To(BeZero())
		Expect(rec.Body.Len()).To(BeZero())
	})

	It("handles a nil input.Context when the HTTP request context is already canceled", func() {
		reqCtx, cancel := context.WithCancel(context.Background())
		cancel()

		rec, err, calls, routerCalls := invoke(reqCtx, nil, []string{"a", "b"}, nil, nil)
		Expect(err).To(MatchError(context.Canceled))
		Expect(calls).To(BeZero())
		Expect(routerCalls).To(BeZero())
		Expect(rec.Body.Len()).To(BeZero())
	})

	It("returns DeadlineExceeded when expired and succeeds for live multi-string requests", func() {
		expiredCtx, cancel := context.WithDeadline(context.Background(), time.Now().Add(-time.Second))
		defer cancel()

		rec, err, calls, routerCalls := invoke(context.Background(), expiredCtx, []string{"a", "b"}, nil, nil)
		Expect(err).To(MatchError(context.DeadlineExceeded))
		Expect(calls).To(BeZero())
		Expect(routerCalls).To(BeZero())
		Expect(rec.Body.Len()).To(BeZero())

		recOK, errOK, callsOK, _ := invoke(context.Background(), context.Background(), []string{"a", "b", "c"}, nil, nil)
		Expect(errOK).NotTo(HaveOccurred())
		Expect(recOK.Code).To(Equal(http.StatusOK))
		Expect(callsOK).To(Equal(3))

		var resp struct {
			Data []struct {
				Embedding []float32 `json:"embedding"`
				Index     int       `json:"index"`
			} `json:"data"`
		}
		Expect(json.Unmarshal(recOK.Body.Bytes(), &resp)).To(Succeed())
		Expect(resp.Data).To(HaveLen(3))
		for i, item := range resp.Data {
			Expect(item.Index).To(Equal(i))
			Expect(item.Embedding).To(Equal([]float32{float32(i + 1), float32(i + 2)}))
		}
	})
})
