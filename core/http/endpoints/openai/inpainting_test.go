package openai

import (
	"bytes"
	"context"
	"errors"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"

	"github.com/labstack/echo/v4"
	"github.com/mudler/LocalAI/core/backend"
	"github.com/mudler/LocalAI/core/config"
	"github.com/mudler/LocalAI/core/http/middleware"
	model "github.com/mudler/LocalAI/pkg/model"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

func makeMultipartRequest(fields map[string]string, files map[string][]byte) (*http.Request, string) {
	b := &bytes.Buffer{}
	w := multipart.NewWriter(b)
	for k, v := range fields {
		_ = w.WriteField(k, v)
	}
	for fname, content := range files {
		fw, err := w.CreateFormFile(fname, fname+".png")
		Expect(err).ToNot(HaveOccurred())
		_, err = fw.Write(content)
		Expect(err).ToNot(HaveOccurred())
	}
	Expect(w.Close()).To(Succeed())
	req := httptest.NewRequest(http.MethodPost, "/v1/images/inpainting", b)
	req.Header.Set("Content-Type", w.FormDataContentType())
	return req, w.FormDataContentType()
}

var _ = Describe("Inpainting", func() {
	It("returns error for missing files", func() {
		e := echo.New()
		h := InpaintingEndpoint(nil, nil, config.NewApplicationConfig())

		req := httptest.NewRequest(http.MethodPost, "/v1/images/inpainting", nil)
		rec := httptest.NewRecorder()
		c := e.NewContext(req, rec)

		err := h(c)
		Expect(err).To(HaveOccurred())
	})

	It("handles the happy path", func() {
		tmpDir, err := os.MkdirTemp("", "gencontent")
		Expect(err).ToNot(HaveOccurred())
		DeferCleanup(func() { os.RemoveAll(tmpDir) })

		appConf := config.NewApplicationConfig(config.WithGeneratedContentDir(tmpDir))

		var gotWidth, gotHeight int
		orig := backend.ImageGenerationFunc
		backend.ImageGenerationFunc = func(ctx context.Context, height, width, step, seed int, positive_prompt, negative_prompt, src, dst string, loader *model.ModelLoader, modelConfig config.ModelConfig, appConfig *config.ApplicationConfig, refImages []string) (func() error, error) {
			gotWidth, gotHeight = width, height
			fn := func() error {
				return os.WriteFile(dst, []byte("PNGDATA"), 0644)
			}
			return fn, nil
		}
		DeferCleanup(func() { backend.ImageGenerationFunc = orig })

		fields := map[string]string{"model": "dreamshaper-8-inpainting", "prompt": "A test"}
		files := map[string][]byte{"image": []byte("IMAGEDATA"), "mask": []byte("MASKDATA")}
		reqBuf, _ := makeMultipartRequest(fields, files)

		rec := httptest.NewRecorder()
		e := echo.New()
		c := e.NewContext(reqBuf, rec)

		c.Set(middleware.CONTEXT_LOCALS_KEY_MODEL_CONFIG, &config.ModelConfig{Backend: "diffusers"})

		h := InpaintingEndpoint(nil, nil, appConf)

		err = h(c)
		Expect(err).ToNot(HaveOccurred())
		Expect(rec.Code).To(Equal(http.StatusOK))
		Expect(gotWidth).To(Equal(512))
		Expect(gotHeight).To(Equal(512))

		body := rec.Body.String()
		Expect(body).To(ContainSubstring("generated-images"))

		idx := bytes.Index(rec.Body.Bytes(), []byte("generated-images/"))
		Expect(idx).To(BeNumerically(">=", 0))
		rest := rec.Body.Bytes()[idx:]
		end := bytes.IndexAny(rest, "\",}\n")
		if end == -1 {
			end = len(rest)
		}
		fname := string(rest[len("generated-images/"):end])
		// /generated-images serves the images subdirectory of the content
		// directory, so the result must be there for the URL to resolve.
		_, err = os.Stat(filepath.Join(tmpDir, "images", fname))
		Expect(err).ToNot(HaveOccurred())
		_, err = os.Stat(filepath.Join(tmpDir, fname))
		Expect(os.IsNotExist(err)).To(BeTrue(), "the result is not left outside the served directory")
	})

	It("fails instead of writing outside a configured content directory", func() {
		var called bool
		orig := backend.ImageGenerationFunc
		backend.ImageGenerationFunc = func(ctx context.Context, height, width, step, seed int, positive_prompt, negative_prompt, src, dst string, loader *model.ModelLoader, modelConfig config.ModelConfig, appConfig *config.ApplicationConfig, refImages []string) (func() error, error) {
			called = true
			return func() error { return nil }, nil
		}
		DeferCleanup(func() { backend.ImageGenerationFunc = orig })

		reqBuf, _ := makeMultipartRequest(map[string]string{"model": "m", "prompt": "A test"},
			map[string][]byte{"image": []byte("IMAGEDATA"), "mask": []byte("MASKDATA")})
		rec := httptest.NewRecorder()
		c := echo.New().NewContext(reqBuf, rec)
		c.Set(middleware.CONTEXT_LOCALS_KEY_MODEL_CONFIG, &config.ModelConfig{Backend: "diffusers"})

		err := InpaintingEndpoint(nil, nil, config.NewApplicationConfig())(c)

		var httpErr *echo.HTTPError
		Expect(errors.As(err, &httpErr)).To(BeTrue())
		Expect(httpErr.Code).To(Equal(http.StatusInternalServerError))
		Expect(httpErr.Message).To(Equal("failed to prepare storage"))
		Expect(called).To(BeFalse(), "the backend is not called without a storage directory")
	})

	It("gives the backend the plain image as src and the mask through enable_parameters", func() {
		tmpDir, err := os.MkdirTemp("", "gencontent")
		Expect(err).ToNot(HaveOccurred())
		DeferCleanup(func() { os.RemoveAll(tmpDir) })
		appConf := config.NewApplicationConfig(config.WithGeneratedContentDir(tmpDir))

		var (
			gotSrc, gotParams string
			srcData, maskData []byte
			refs              []string
		)
		orig := backend.ImageGenerationFunc
		backend.ImageGenerationFunc = func(ctx context.Context, height, width, step, seed int, positive_prompt, negative_prompt, src, dst string, loader *model.ModelLoader, modelConfig config.ModelConfig, appConfig *config.ApplicationConfig, refImages []string) (func() error, error) {
			gotSrc, gotParams, refs = src, modelConfig.Diffusers.EnableParameters, refImages
			return func() error {
				// The files exist while the backend runs.
				srcData, _ = os.ReadFile(src)
				if _, after, ok := strings.Cut(modelConfig.Diffusers.EnableParameters, "mask:"); ok {
					maskData, _ = os.ReadFile(after)
				}
				return os.WriteFile(dst, []byte("PNGDATA"), 0644)
			}, nil
		}
		DeferCleanup(func() { backend.ImageGenerationFunc = orig })

		reqBuf, _ := makeMultipartRequest(map[string]string{"model": "m", "prompt": "A test"},
			map[string][]byte{"image": []byte("IMAGEDATA"), "mask": []byte("MASKDATA")})
		rec := httptest.NewRecorder()
		c := echo.New().NewContext(reqBuf, rec)
		cfg := &config.ModelConfig{Backend: "stablediffusion-ggml"}
		cfg.Diffusers.EnableParameters = "negative_prompt,mask:/operator/mask.png"
		c.Set(middleware.CONTEXT_LOCALS_KEY_MODEL_CONFIG, cfg)

		Expect(InpaintingEndpoint(nil, nil, appConf)(c)).To(Succeed())
		Expect(rec.Code).To(Equal(http.StatusOK))
		Expect(string(srcData)).To(Equal("IMAGEDATA"), "src is the image itself, not a JSON file")
		Expect(string(maskData)).To(Equal("MASKDATA"))
		Expect(gotParams).To(HavePrefix("negative_prompt,mask:"))
		Expect(gotParams).ToNot(ContainSubstring("/operator/mask.png"), "the request's mask replaces the configured one")
		Expect(refs).To(HaveLen(2))
		Expect(refs[0]).To(Equal(gotSrc))
		Expect(cfg.Diffusers.EnableParameters).To(Equal("negative_prompt,mask:/operator/mask.png"), "the shared model configuration is not changed")

		// The input files are gone after the call; only the result stays.
		left, _ := filepath.Glob(filepath.Join(tmpDir, "ref*"))
		Expect(left).To(BeEmpty())
	})

	It("passes an explicit size to the backend as width and height", func() {
		tmpDir, err := os.MkdirTemp("", "gencontent")
		Expect(err).ToNot(HaveOccurred())
		DeferCleanup(func() { os.RemoveAll(tmpDir) })
		appConf := config.NewApplicationConfig(config.WithGeneratedContentDir(tmpDir))

		var gotWidth, gotHeight int
		orig := backend.ImageGenerationFunc
		backend.ImageGenerationFunc = func(ctx context.Context, height, width, step, seed int, positive_prompt, negative_prompt, src, dst string, loader *model.ModelLoader, modelConfig config.ModelConfig, appConfig *config.ApplicationConfig, refImages []string) (func() error, error) {
			gotWidth, gotHeight = width, height
			return func() error { return os.WriteFile(dst, []byte("PNGDATA"), 0644) }, nil
		}
		DeferCleanup(func() { backend.ImageGenerationFunc = orig })

		reqBuf, _ := makeMultipartRequest(map[string]string{"model": "m", "prompt": "A test", "size": "768x512"},
			map[string][]byte{"image": []byte("IMAGEDATA"), "mask": []byte("MASKDATA")})
		rec := httptest.NewRecorder()
		c := echo.New().NewContext(reqBuf, rec)
		c.Set(middleware.CONTEXT_LOCALS_KEY_MODEL_CONFIG, &config.ModelConfig{Backend: "diffusers"})

		Expect(InpaintingEndpoint(nil, nil, appConf)(c)).To(Succeed())
		Expect(gotWidth).To(Equal(768))
		Expect(gotHeight).To(Equal(512))
	})

	It("reads size like the edits route: auto is the default and spaces around it are ignored", func() {
		tmpDir, err := os.MkdirTemp("", "gencontent")
		Expect(err).ToNot(HaveOccurred())
		DeferCleanup(func() { os.RemoveAll(tmpDir) })
		appConf := config.NewApplicationConfig(config.WithGeneratedContentDir(tmpDir))

		var gotWidth, gotHeight int
		orig := backend.ImageGenerationFunc
		backend.ImageGenerationFunc = func(ctx context.Context, height, width, step, seed int, positive_prompt, negative_prompt, src, dst string, loader *model.ModelLoader, modelConfig config.ModelConfig, appConfig *config.ApplicationConfig, refImages []string) (func() error, error) {
			gotWidth, gotHeight = width, height
			return func() error { return os.WriteFile(dst, []byte("PNGDATA"), 0644) }, nil
		}
		DeferCleanup(func() { backend.ImageGenerationFunc = orig })

		for size, want := range map[string][2]int{"auto": {512, 512}, " 1024x768 ": {1024, 768}} {
			reqBuf, _ := makeMultipartRequest(map[string]string{"model": "m", "prompt": "A test", "size": size},
				map[string][]byte{"image": []byte("IMAGEDATA"), "mask": []byte("MASKDATA")})
			c := echo.New().NewContext(reqBuf, httptest.NewRecorder())
			c.Set(middleware.CONTEXT_LOCALS_KEY_MODEL_CONFIG, &config.ModelConfig{Backend: "diffusers"})

			Expect(InpaintingEndpoint(nil, nil, appConf)(c)).To(Succeed(), size)
			Expect([2]int{gotWidth, gotHeight}).To(Equal(want), size)
		}
	})

	It("rejects a malformed size without calling the backend", func() {
		tmpDir, err := os.MkdirTemp("", "gencontent")
		Expect(err).ToNot(HaveOccurred())
		DeferCleanup(func() { os.RemoveAll(tmpDir) })
		appConf := config.NewApplicationConfig(config.WithGeneratedContentDir(tmpDir))

		called := false
		orig := backend.ImageGenerationFunc
		backend.ImageGenerationFunc = func(ctx context.Context, height, width, step, seed int, positive_prompt, negative_prompt, src, dst string, loader *model.ModelLoader, modelConfig config.ModelConfig, appConfig *config.ApplicationConfig, refImages []string) (func() error, error) {
			called = true
			return func() error { return nil }, nil
		}
		DeferCleanup(func() { backend.ImageGenerationFunc = orig })

		for _, size := range []string{"abc", "10x", "512x512x3", "0x100", "100x0", "2147483648x512", "512x4294967808"} {
			reqBuf, _ := makeMultipartRequest(map[string]string{"model": "m", "prompt": "A test", "size": size},
				map[string][]byte{"image": []byte("IMAGEDATA"), "mask": []byte("MASKDATA")})
			rec := httptest.NewRecorder()
			c := echo.New().NewContext(reqBuf, rec)
			c.Set(middleware.CONTEXT_LOCALS_KEY_MODEL_CONFIG, &config.ModelConfig{Backend: "diffusers"})

			err := InpaintingEndpoint(nil, nil, appConf)(c)
			Expect(err).To(HaveOccurred(), size)
			httpErr, ok := err.(*echo.HTTPError)
			Expect(ok).To(BeTrue(), size)
			Expect(httpErr.Code).To(Equal(http.StatusBadRequest), size)
		}
		Expect(called).To(BeFalse())
	})

	It("rejects a malformed, non-positive or oversized steps without calling the backend", func() {
		tmpDir, err := os.MkdirTemp("", "gencontent")
		Expect(err).ToNot(HaveOccurred())
		DeferCleanup(func() { os.RemoveAll(tmpDir) })
		appConf := config.NewApplicationConfig(config.WithGeneratedContentDir(tmpDir))

		called := false
		orig := backend.ImageGenerationFunc
		backend.ImageGenerationFunc = func(ctx context.Context, height, width, step, seed int, positive_prompt, negative_prompt, src, dst string, loader *model.ModelLoader, modelConfig config.ModelConfig, appConfig *config.ApplicationConfig, refImages []string) (func() error, error) {
			called = true
			return func() error { return os.WriteFile(dst, []byte("PNGDATA"), 0644) }, nil
		}
		DeferCleanup(func() { backend.ImageGenerationFunc = orig })

		for _, steps := range []string{"abc", "2.5", "0", "-5", "2147483648"} {
			reqBuf, _ := makeMultipartRequest(map[string]string{"model": "m", "prompt": "A test", "steps": steps},
				map[string][]byte{"image": []byte("IMAGEDATA"), "mask": []byte("MASKDATA")})
			c := echo.New().NewContext(reqBuf, httptest.NewRecorder())
			c.Set(middleware.CONTEXT_LOCALS_KEY_MODEL_CONFIG, &config.ModelConfig{Backend: "diffusers"})

			err := InpaintingEndpoint(nil, nil, appConf)(c)
			Expect(err).To(HaveOccurred(), steps)
			httpErr, ok := err.(*echo.HTTPError)
			Expect(ok).To(BeTrue(), steps)
			Expect(httpErr.Code).To(Equal(http.StatusBadRequest), steps)
		}
		Expect(called).To(BeFalse())
	})

	It("passes the default or an explicit steps to the backend", func() {
		tmpDir, err := os.MkdirTemp("", "gencontent")
		Expect(err).ToNot(HaveOccurred())
		DeferCleanup(func() { os.RemoveAll(tmpDir) })
		appConf := config.NewApplicationConfig(config.WithGeneratedContentDir(tmpDir))

		var gotStep int
		orig := backend.ImageGenerationFunc
		backend.ImageGenerationFunc = func(ctx context.Context, height, width, step, seed int, positive_prompt, negative_prompt, src, dst string, loader *model.ModelLoader, modelConfig config.ModelConfig, appConfig *config.ApplicationConfig, refImages []string) (func() error, error) {
			gotStep = step
			return func() error { return os.WriteFile(dst, []byte("PNGDATA"), 0644) }, nil
		}
		DeferCleanup(func() { backend.ImageGenerationFunc = orig })

		for steps, want := range map[string]int{"": 25, "30": 30, " 12 ": 12} {
			reqBuf, _ := makeMultipartRequest(map[string]string{"model": "m", "prompt": "A test", "steps": steps},
				map[string][]byte{"image": []byte("IMAGEDATA"), "mask": []byte("MASKDATA")})
			c := echo.New().NewContext(reqBuf, httptest.NewRecorder())
			c.Set(middleware.CONTEXT_LOCALS_KEY_MODEL_CONFIG, &config.ModelConfig{Backend: "diffusers"})

			Expect(InpaintingEndpoint(nil, nil, appConf)(c)).To(Succeed(), steps)
			Expect(gotStep).To(Equal(want), steps)
		}
	})
})

var _ = Describe("parseImageSize", func() {
	DescribeTable("accepts the documented sizes",
		func(raw string, wantWidth, wantHeight int) {
			width, height, ok := parseImageSize(raw)
			Expect(ok).To(BeTrue(), raw)
			Expect([2]int{width, height}).To(Equal([2]int{wantWidth, wantHeight}), raw)
		},
		Entry("empty is the default", "", 512, 512),
		Entry("auto is the default", "auto", 512, 512),
		Entry("surrounding spaces are ignored", " 768x512 ", 768, 512),
		Entry("an explicit size is accepted", "2048x1536", 2048, 1536),
	)

	DescribeTable("rejects malformed, non-positive and oversized sizes",
		func(raw string) {
			_, _, ok := parseImageSize(raw)
			Expect(ok).To(BeFalse(), raw)
		},
		Entry("not a size", "abc"),
		Entry("missing height", "10x"),
		Entry("too many parts", "512x512x3"),
		Entry("zero width", "0x100"),
		Entry("zero height", "100x0"),
		Entry("above the int32 range", "2147483648x512"),
	)
})

var _ = Describe("ImageEditsEndpoint size handling", func() {
	newEditContext := func(size string) (echo.Context, *httptest.ResponseRecorder) {
		fields := map[string]string{"prompt": "A test"}
		if size != "" {
			fields["size"] = size
		}
		req, _ := makeMultipartRequest(fields, map[string][]byte{"image": []byte("IMAGEDATA")})
		rec := httptest.NewRecorder()
		c := echo.New().NewContext(req, rec)
		// b64_json keeps the result in the response, with no generated-images dir.
		c.Set(middleware.CONTEXT_LOCALS_KEY_MODEL_CONFIG, &config.ModelConfig{ResponseFormat: "b64_json"})
		return c, rec
	}

	It("rejects a malformed, non-positive or oversized size without calling the backend", func() {
		called := false
		orig := backend.ImageGenerationFunc
		backend.ImageGenerationFunc = func(ctx context.Context, height, width, step, seed int, positive_prompt, negative_prompt, src, dst string, loader *model.ModelLoader, modelConfig config.ModelConfig, appConfig *config.ApplicationConfig, refImages []string) (func() error, error) {
			called = true
			return func() error { return nil }, nil
		}
		DeferCleanup(func() { backend.ImageGenerationFunc = orig })

		for _, size := range []string{"abc", "10x", "512x512x3", "0x100", "100x0"} {
			c, _ := newEditContext(size)
			err := ImageEditsEndpoint(nil, nil, config.NewApplicationConfig())(c)
			Expect(err).To(HaveOccurred(), size)
			httpErr, ok := err.(*echo.HTTPError)
			Expect(ok).To(BeTrue(), size)
			Expect(httpErr.Code).To(Equal(http.StatusBadRequest), size)
		}
		Expect(called).To(BeFalse())
	})

	It("accepts an empty, auto or valid explicit size", func() {
		var gotWidth, gotHeight int
		orig := backend.ImageGenerationFunc
		backend.ImageGenerationFunc = func(ctx context.Context, height, width, step, seed int, positive_prompt, negative_prompt, src, dst string, loader *model.ModelLoader, modelConfig config.ModelConfig, appConfig *config.ApplicationConfig, refImages []string) (func() error, error) {
			gotWidth, gotHeight = width, height
			return func() error { return os.WriteFile(dst, []byte("PNGDATA"), 0644) }, nil
		}
		DeferCleanup(func() { backend.ImageGenerationFunc = orig })

		for size, want := range map[string][2]int{"": {512, 512}, "auto": {512, 512}, " 1024x768 ": {1024, 768}} {
			c, rec := newEditContext(size)
			Expect(ImageEditsEndpoint(nil, nil, config.NewApplicationConfig())(c)).To(Succeed(), size)
			Expect(rec.Code).To(Equal(http.StatusOK), size)
			Expect([2]int{gotWidth, gotHeight}).To(Equal(want), size)
		}
	})
})
