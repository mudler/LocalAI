package openai

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"math"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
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

var _ = Describe("processImageFile", func() {
	var tmpDir string

	BeforeEach(func() {
		var err error
		tmpDir, err = os.MkdirTemp("", "processimage")
		Expect(err).ToNot(HaveOccurred())
	})

	AfterEach(func() {
		os.RemoveAll(tmpDir)
	})

	It("should decode base64 and write all bytes to disk", func() {
		// 4x4 red pixel PNG (68 bytes raw) — small enough to fit in bufio's
		// default 4096-byte buffer, which is exactly the scenario where a
		// missing Flush() produces a 0-byte file.
		pngBytes := []byte{
			0x89, 0x50, 0x4e, 0x47, 0x0d, 0x0a, 0x1a, 0x0a, // PNG signature
			0x00, 0x00, 0x00, 0x0d, 0x49, 0x48, 0x44, 0x52, // IHDR chunk
			0x00, 0x00, 0x00, 0x04, 0x00, 0x00, 0x00, 0x04,
			0x08, 0x02, 0x00, 0x00, 0x00, 0x26, 0x93, 0x09,
			0x29, 0x00, 0x00, 0x00, 0x1c, 0x49, 0x44, 0x41, // IDAT chunk
			0x54, 0x78, 0x9c, 0x62, 0xf8, 0xcf, 0xc0, 0xc0,
			0xc0, 0xc0, 0xc0, 0xc0, 0xc0, 0xc0, 0xc0, 0xc0,
			0xc0, 0xc0, 0xc0, 0xc0, 0xc0, 0xc0, 0x00, 0x00,
			0x00, 0x31, 0x00, 0x01, 0x2e, 0xa8, 0xd1, 0xe5,
			0x00, 0x00, 0x00, 0x00, 0x49, 0x45, 0x4e, 0x44, // IEND chunk
			0xae, 0x42, 0x60, 0x82,
		}
		b64 := base64.StdEncoding.EncodeToString(pngBytes)

		outPath := processImageFile(b64, tmpDir)
		Expect(outPath).ToNot(BeEmpty(), "processImageFile should return a file path")

		written, err := os.ReadFile(outPath)
		Expect(err).ToNot(HaveOccurred())
		Expect(written).To(Equal(pngBytes), "file on disk must match the original bytes")
	})

	It("should return empty string for invalid base64", func() {
		outPath := processImageFile("not-valid-base64!!!", tmpDir)
		Expect(outPath).To(BeEmpty(), "should return empty string for invalid base64")
	})
})

var _ = Describe("ImageEndpoint size handling", func() {
	// An empty PromptStrings leaves the generation loop empty, so these cases
	// exercise the shared size parser without loading a backend.
	newContext := func(size string) (echo.Context, *httptest.ResponseRecorder) {
		e := echo.New()
		req := httptest.NewRequest(http.MethodPost, "/v1/images/generations", nil)
		rec := httptest.NewRecorder()
		c := e.NewContext(req, rec)
		input := &schema.OpenAIRequest{Size: size}
		input.Model = "m"
		c.Set(middleware.CONTEXT_LOCALS_KEY_LOCALAI_REQUEST, input)
		c.Set(middleware.CONTEXT_LOCALS_KEY_MODEL_CONFIG, &config.ModelConfig{})
		return c, rec
	}

	It("accepts an empty, auto or valid explicit size", func() {
		for _, size := range []string{"", "auto", " 768x512 "} {
			c, rec := newContext(size)
			Expect(ImageEndpoint(nil, nil, config.NewApplicationConfig())(c)).To(Succeed(), size)
			Expect(rec.Code).To(Equal(http.StatusOK), size)
		}
	})

	It("rejects a malformed, non-positive or oversized size with 400", func() {
		for _, size := range []string{"abc", "10x", "512x512x3", "0x100", "100x0", "2147483648x512"} {
			c, _ := newContext(size)
			err := ImageEndpoint(nil, nil, config.NewApplicationConfig())(c)
			Expect(err).To(HaveOccurred(), size)
			httpErr, ok := err.(*echo.HTTPError)
			Expect(ok).To(BeTrue(), size)
			Expect(httpErr.Code).To(Equal(http.StatusBadRequest), size)
		}
	})
})

var _ = Describe("ImageEndpoint n and step handling", func() {
	newContext := func(n, step int) echo.Context {
		e := echo.New()
		req := httptest.NewRequest(http.MethodPost, "/v1/images/generations", nil)
		c := e.NewContext(req, httptest.NewRecorder())
		input := &schema.OpenAIRequest{}
		input.Model = "m"
		input.N = n
		input.Step = step
		c.Set(middleware.CONTEXT_LOCALS_KEY_LOCALAI_REQUEST, input)
		c.Set(middleware.CONTEXT_LOCALS_KEY_MODEL_CONFIG, &config.ModelConfig{})
		return c
	}

	expectBadRequest := func(err error, desc string) {
		Expect(err).To(HaveOccurred(), desc)
		httpErr, ok := err.(*echo.HTTPError)
		Expect(ok).To(BeTrue(), desc)
		Expect(httpErr.Code).To(Equal(http.StatusBadRequest), desc)
	}

	It("accepts omitted or positive n and step", func() {
		for _, v := range [][2]int{{0, 0}, {1, 1}, {4, 30}} {
			Expect(ImageEndpoint(nil, nil, config.NewApplicationConfig())(newContext(v[0], v[1]))).To(Succeed())
		}
	})

	It("rejects a negative n with 400", func() {
		expectBadRequest(ImageEndpoint(nil, nil, config.NewApplicationConfig())(newContext(-1, 0)), "n=-1")
	})

	It("rejects a negative or oversized step with 400", func() {
		for _, step := range []int{-1, math.MaxInt32 + 1} {
			expectBadRequest(ImageEndpoint(nil, nil, config.NewApplicationConfig())(newContext(0, step)), fmt.Sprint(step))
		}
	})
})

type imageEndpointTestBackend struct {
	grpcPkg.Backend
	generate func(ctx context.Context, req *pb.GenerateImageRequest) (*pb.Result, error)
}

func (b *imageEndpointTestBackend) HealthCheck(context.Context) (bool, error) { return true, nil }
func (b *imageEndpointTestBackend) IsBusy() bool                              { return false }
func (b *imageEndpointTestBackend) GenerateImage(ctx context.Context, in *pb.GenerateImageRequest, _ ...ggrpc.CallOption) (*pb.Result, error) {
	return b.generate(ctx, in)
}

var _ = Describe("ImageEndpoint output files", func() {
	var (
		appConfig *config.ApplicationConfig
		tmpDir    string
	)

	BeforeEach(func() {
		var err error
		tmpDir, err = os.MkdirTemp("", "image-endpoint")
		Expect(err).ToNot(HaveOccurred())
		Expect(os.MkdirAll(filepath.Join(tmpDir, "images"), 0o755)).To(Succeed())
		appConfig = config.NewApplicationConfig(config.WithGeneratedContentDir(tmpDir), config.WithSystemState(&system.SystemState{}))
	})

	AfterEach(func() {
		Expect(os.RemoveAll(tmpDir)).To(Succeed())
	})

	newLoader := func(fake grpcPkg.Backend) *model.ModelLoader {
		loader := model.NewModelLoader(&system.SystemState{})
		loader.SetModelRouter(func(_ context.Context, id string, _, _, _, _ string, _ *pb.ModelOptions, _ bool) (*model.Model, error) {
			return model.NewModelWithClient(id, "test://image", fake), nil
		})
		return loader
	}

	newContext := func(ctx context.Context, n int, rec *httptest.ResponseRecorder) echo.Context {
		req := httptest.NewRequest(http.MethodPost, "/v1/images/generations", nil).WithContext(ctx)
		c := echo.New().NewContext(req, rec)
		input := &schema.OpenAIRequest{Size: "512x512"}
		input.Model = "image-test"
		input.N = n
		cfg := &config.ModelConfig{Name: "image-test", Backend: "test"}
		cfg.SetDefaults()
		cfg.Name = "image-test"
		cfg.Model = "image.gguf"
		cfg.PromptStrings = []string{"a lighthouse"}
		c.Set(middleware.CONTEXT_LOCALS_KEY_LOCALAI_REQUEST, input)
		c.Set(middleware.CONTEXT_LOCALS_KEY_MODEL_CONFIG, cfg)
		return c
	}

	It("removes the outputs of the whole request when a later render is cancelled", func() {
		sentinel := filepath.Join(tmpDir, "unrelated.png")
		Expect(os.WriteFile(sentinel, []byte("keep"), 0o600)).To(Succeed())

		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		var calls atomic.Int32
		secondStarted := make(chan struct{})
		fake := &imageEndpointTestBackend{}
		fake.generate = func(gotCtx context.Context, in *pb.GenerateImageRequest) (*pb.Result, error) {
			if calls.Add(1) == 1 {
				if err := os.WriteFile(in.Dst, []byte("first image"), 0o600); err != nil {
					return nil, err
				}
				return &pb.Result{Success: true}, nil
			}
			close(secondStarted)
			<-gotCtx.Done()
			return nil, gotCtx.Err()
		}

		rec := httptest.NewRecorder()
		c := newContext(ctx, 2, rec)
		errCh := make(chan error, 1)
		go func() {
			errCh <- ImageEndpoint(nil, newLoader(fake), appConfig)(c)
		}()

		Eventually(secondStarted, 5*time.Second).Should(BeClosed())
		cancel()

		var err error
		Eventually(errCh, 5*time.Second).Should(Receive(&err))
		Expect(err).To(MatchError(context.Canceled))
		Expect(calls.Load()).To(Equal(int32(2)))

		entries, err := os.ReadDir(filepath.Join(tmpDir, "images"))
		Expect(err).ToNot(HaveOccurred())
		Expect(entries).To(BeEmpty())
		contents, err := os.ReadFile(sentinel)
		Expect(err).ToNot(HaveOccurred())
		Expect(string(contents)).To(Equal("keep"))
	})

	It("keeps both output files and returns their URLs on success", func() {
		fake := &imageEndpointTestBackend{}
		fake.generate = func(_ context.Context, in *pb.GenerateImageRequest) (*pb.Result, error) {
			if err := os.WriteFile(in.Dst, []byte("PNGDATA"), 0o600); err != nil {
				return nil, err
			}
			return &pb.Result{Success: true}, nil
		}

		rec := httptest.NewRecorder()
		c := newContext(context.Background(), 2, rec)
		Expect(ImageEndpoint(nil, newLoader(fake), appConfig)(c)).To(Succeed())
		Expect(rec.Code).To(Equal(http.StatusOK))

		var response schema.OpenAIResponse
		Expect(json.Unmarshal(rec.Body.Bytes(), &response)).To(Succeed())
		Expect(response.Data).To(HaveLen(2))
		entries, err := os.ReadDir(filepath.Join(tmpDir, "images"))
		Expect(err).ToNot(HaveOccurred())
		Expect(entries).To(HaveLen(2))
		for _, item := range response.Data {
			Expect(item.URL).To(ContainSubstring("/generated-images/"))
			contents, err := os.ReadFile(filepath.Join(tmpDir, "images", filepath.Base(item.URL)))
			Expect(err).ToNot(HaveOccurred())
			Expect(string(contents)).To(Equal("PNGDATA"))
		}
	})

	It("gives the backend a context that the request context cancels", func() {
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		seen := make(chan context.Context, 1)
		fake := &imageEndpointTestBackend{}
		fake.generate = func(gotCtx context.Context, _ *pb.GenerateImageRequest) (*pb.Result, error) {
			seen <- gotCtx
			<-gotCtx.Done()
			return nil, gotCtx.Err()
		}

		rec := httptest.NewRecorder()
		c := newContext(ctx, 1, rec)
		errCh := make(chan error, 1)
		go func() {
			errCh <- ImageEndpoint(nil, newLoader(fake), appConfig)(c)
		}()

		var backendCtx context.Context
		Eventually(seen, 5*time.Second).Should(Receive(&backendCtx))
		cancel()
		Eventually(backendCtx.Done(), 5*time.Second).Should(BeClosed())
		Expect(backendCtx.Err()).To(MatchError(context.Canceled))
		Eventually(errCh, 5*time.Second).Should(Receive())
	})
})
