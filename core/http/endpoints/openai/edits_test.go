// SPDX-License-Identifier: MIT

package openai

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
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
	"github.com/mudler/LocalAI/core/schema"
	model "github.com/mudler/LocalAI/pkg/model"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

type editFilePart struct {
	field   string
	name    string
	content []byte
}

func makeEditsMultipartRequest(fields map[string]string, files []editFilePart) *http.Request {
	b := &bytes.Buffer{}
	w := multipart.NewWriter(b)
	for k, v := range fields {
		Expect(w.WriteField(k, v)).To(Succeed())
	}
	for _, f := range files {
		fw, err := w.CreateFormFile(f.field, f.name)
		Expect(err).ToNot(HaveOccurred())
		_, err = fw.Write(f.content)
		Expect(err).ToNot(HaveOccurred())
	}
	Expect(w.Close()).To(Succeed())
	req := httptest.NewRequest(http.MethodPost, "/v1/images/edits", b)
	req.Header.Set("Content-Type", w.FormDataContentType())
	return req
}

var _ = Describe("ImageEdits", func() {
	It("returns 400 when prompt is missing", func() {
		req := makeEditsMultipartRequest(
			map[string]string{"model": "qwen-image"},
			[]editFilePart{{field: "image", name: "src.png", content: []byte("IMG")}},
		)
		rec := httptest.NewRecorder()
		c := echo.New().NewContext(req, rec)
		c.Set(middleware.CONTEXT_LOCALS_KEY_MODEL_CONFIG, &config.ModelConfig{Backend: "stablediffusion-ggml"})

		err := ImageEditsEndpoint(nil, nil, config.NewApplicationConfig())(c)
		Expect(err).To(HaveOccurred())
		httpErr, ok := err.(*echo.HTTPError)
		Expect(ok).To(BeTrue())
		Expect(httpErr.Code).To(Equal(http.StatusBadRequest))
	})

	It("returns 400 when no image is uploaded", func() {
		req := makeEditsMultipartRequest(
			map[string]string{"model": "qwen-image", "prompt": "edit this"},
			nil,
		)
		rec := httptest.NewRecorder()
		c := echo.New().NewContext(req, rec)
		c.Set(middleware.CONTEXT_LOCALS_KEY_MODEL_CONFIG, &config.ModelConfig{Backend: "stablediffusion-ggml"})

		err := ImageEditsEndpoint(nil, nil, config.NewApplicationConfig())(c)
		Expect(err).To(HaveOccurred())
		httpErr, ok := err.(*echo.HTTPError)
		Expect(ok).To(BeTrue())
		Expect(httpErr.Code).To(Equal(http.StatusBadRequest))
	})

	It("passes repeated image[] files as refImages with empty src and returns url", func() {
		tmpDir, err := os.MkdirTemp("", "edits-url")
		Expect(err).ToNot(HaveOccurred())
		DeferCleanup(func() { _ = os.RemoveAll(tmpDir) })
		appConf := config.NewApplicationConfig(config.WithGeneratedContentDir(tmpDir))

		var (
			gotSrc     string
			gotRefs    []string
			gotWidth   int
			gotHeight  int
			refPayload [][]byte
			callCount  int
		)
		orig := backend.ImageGenerationFunc
		backend.ImageGenerationFunc = func(ctx context.Context, height, width, step, seed int, positive_prompt, negative_prompt, src, dst string, loader *model.ModelLoader, modelConfig config.ModelConfig, appConfig *config.ApplicationConfig, refImages []string) (func() error, error) {
			callCount++
			gotSrc = src
			gotRefs = append([]string(nil), refImages...)
			gotWidth = width
			gotHeight = height
			return func() error {
				for _, r := range refImages {
					data, rerr := os.ReadFile(r)
					Expect(rerr).ToNot(HaveOccurred())
					refPayload = append(refPayload, data)
				}
				return os.WriteFile(dst, []byte("EDITED_PNG"), 0644)
			}, nil
		}
		DeferCleanup(func() { backend.ImageGenerationFunc = orig })

		req := makeEditsMultipartRequest(
			map[string]string{
				"model":           "qwen-image",
				"prompt":          "change cup text to NOVA",
				"size":            "1024x768",
				"n":               "3",
				"response_format": "url",
			},
			[]editFilePart{
				{field: "image[]", name: "a.png", content: []byte("IMG_A")},
				{field: "image[]", name: "b.png", content: []byte("IMG_B")},
			},
		)
		rec := httptest.NewRecorder()
		c := echo.New().NewContext(req, rec)
		c.Set(middleware.CONTEXT_LOCALS_KEY_MODEL_CONFIG, &config.ModelConfig{Backend: "stablediffusion-ggml", Step: 8})

		Expect(ImageEditsEndpoint(nil, nil, appConf)(c)).To(Succeed())
		Expect(rec.Code).To(Equal(http.StatusOK))
		Expect(callCount).To(Equal(1))
		Expect(gotSrc).To(BeEmpty())
		Expect(gotWidth).To(Equal(1024))
		Expect(gotHeight).To(Equal(768))
		Expect(gotRefs).To(HaveLen(2))
		Expect(strings.HasSuffix(gotRefs[0], ".png")).To(BeTrue())
		Expect(strings.HasSuffix(gotRefs[1], ".png")).To(BeTrue())
		Expect(refPayload).To(Equal([][]byte{[]byte("IMG_A"), []byte("IMG_B")}))

		var resp schema.OpenAIResponse
		Expect(json.Unmarshal(rec.Body.Bytes(), &resp)).To(Succeed())
		Expect(resp.Data).To(HaveLen(1))
		Expect(resp.Data[0].URL).To(ContainSubstring("generated-images/"))
		Expect(resp.Data[0].B64JSON).To(BeEmpty())

		fname := filepath.Base(resp.Data[0].URL)
		outBytes, err := os.ReadFile(filepath.Join(tmpDir, "images", fname))
		Expect(err).ToNot(HaveOccurred())
		Expect(outBytes).To(Equal([]byte("EDITED_PNG")))

		left, _ := filepath.Glob(filepath.Join(tmpDir, "refimg_*"))
		Expect(left).To(BeEmpty())
	})

	It("passes mask via enable_parameters and returns b64_json", func() {
		tmpDir, err := os.MkdirTemp("", "edits-b64")
		Expect(err).ToNot(HaveOccurred())
		DeferCleanup(func() { _ = os.RemoveAll(tmpDir) })
		appConf := config.NewApplicationConfig(config.WithGeneratedContentDir(tmpDir))

		var (
			gotSrc    string
			gotParams string
			gotRefs   []string
			maskBytes []byte
		)
		orig := backend.ImageGenerationFunc
		backend.ImageGenerationFunc = func(ctx context.Context, height, width, step, seed int, positive_prompt, negative_prompt, src, dst string, loader *model.ModelLoader, modelConfig config.ModelConfig, appConfig *config.ApplicationConfig, refImages []string) (func() error, error) {
			gotSrc = src
			gotParams = modelConfig.Diffusers.EnableParameters
			gotRefs = append([]string(nil), refImages...)
			return func() error {
				if _, after, ok := strings.Cut(modelConfig.Diffusers.EnableParameters, "mask:"); ok {
					maskBytes, _ = os.ReadFile(after)
				}
				return os.WriteFile(dst, []byte("B64_PNG_OUT"), 0644)
			}, nil
		}
		DeferCleanup(func() { backend.ImageGenerationFunc = orig })

		req := makeEditsMultipartRequest(
			map[string]string{
				"model":           "qwen-image",
				"prompt":          "replace masked area",
				"response_format": "b64_json",
			},
			[]editFilePart{
				{field: "image", name: "src.png", content: []byte("SRC_IMG")},
				{field: "mask", name: "mask.png", content: []byte("MASK_IMG")},
			},
		)
		rec := httptest.NewRecorder()
		c := echo.New().NewContext(req, rec)
		cfg := &config.ModelConfig{Backend: "stablediffusion-ggml"}
		cfg.Diffusers.EnableParameters = "negative_prompt,mask:/old/mask.png"
		c.Set(middleware.CONTEXT_LOCALS_KEY_MODEL_CONFIG, cfg)

		Expect(ImageEditsEndpoint(nil, nil, appConf)(c)).To(Succeed())
		Expect(rec.Code).To(Equal(http.StatusOK))
		Expect(gotRefs).To(HaveLen(1))
		Expect(gotSrc).To(Equal(gotRefs[0]))
		Expect(gotParams).To(HavePrefix("negative_prompt,mask:"))
		Expect(gotParams).ToNot(ContainSubstring("/old/mask.png"))
		Expect(maskBytes).To(Equal([]byte("MASK_IMG")))

		var resp schema.OpenAIResponse
		Expect(json.Unmarshal(rec.Body.Bytes(), &resp)).To(Succeed())
		Expect(resp.Data).To(HaveLen(1))
		Expect(resp.Data[0].URL).To(BeEmpty())
		Expect(resp.Data[0].B64JSON).To(Equal(base64.StdEncoding.EncodeToString([]byte("B64_PNG_OUT"))))

		// Original config was not mutated and all temp files are cleaned up.
		Expect(cfg.Diffusers.EnableParameters).To(Equal("negative_prompt,mask:/old/mask.png"))
		left, _ := filepath.Glob(filepath.Join(tmpDir, "*"))
		Expect(left).To(BeEmpty(), fmt.Sprintf("expected no leftover files, got %v", left))
	})

	It("honours the steps form field over the configured step", func() {
		tmpDir, err := os.MkdirTemp("", "edits-steps")
		Expect(err).ToNot(HaveOccurred())
		DeferCleanup(func() { _ = os.RemoveAll(tmpDir) })
		appConf := config.NewApplicationConfig(config.WithGeneratedContentDir(tmpDir))

		var gotStep int
		orig := backend.ImageGenerationFunc
		backend.ImageGenerationFunc = func(ctx context.Context, height, width, step, seed int, positive_prompt, negative_prompt, src, dst string, loader *model.ModelLoader, modelConfig config.ModelConfig, appConfig *config.ApplicationConfig, refImages []string) (func() error, error) {
			gotStep = step
			return func() error { return os.WriteFile(dst, []byte("PNG"), 0644) }, nil
		}
		DeferCleanup(func() { backend.ImageGenerationFunc = orig })

		req := makeEditsMultipartRequest(
			map[string]string{"model": "qwen-image", "prompt": "edit", "steps": "4"},
			[]editFilePart{{field: "image", name: "a.png", content: []byte("IMG")}},
		)
		rec := httptest.NewRecorder()
		c := echo.New().NewContext(req, rec)
		c.Set(middleware.CONTEXT_LOCALS_KEY_MODEL_CONFIG, &config.ModelConfig{Backend: "stablediffusion-ggml", Step: 8})

		Expect(ImageEditsEndpoint(nil, nil, appConf)(c)).To(Succeed())
		Expect(rec.Code).To(Equal(http.StatusOK))
		Expect(gotStep).To(Equal(4))
	})

	It("treats size=auto as the default size", func() {
		var gotWidth, gotHeight int
		orig := backend.ImageGenerationFunc
		backend.ImageGenerationFunc = func(ctx context.Context, height, width, step, seed int, positive_prompt, negative_prompt, src, dst string, loader *model.ModelLoader, modelConfig config.ModelConfig, appConfig *config.ApplicationConfig, refImages []string) (func() error, error) {
			gotWidth, gotHeight = width, height
			return func() error { return os.WriteFile(dst, []byte("PNG"), 0644) }, nil
		}
		DeferCleanup(func() { backend.ImageGenerationFunc = orig })

		req := makeEditsMultipartRequest(
			map[string]string{"model": "qwen-image", "prompt": "edit", "size": "auto"},
			[]editFilePart{{field: "image", name: "a.png", content: []byte("IMG")}},
		)
		rec := httptest.NewRecorder()
		c := echo.New().NewContext(req, rec)
		c.Set(middleware.CONTEXT_LOCALS_KEY_MODEL_CONFIG, &config.ModelConfig{Backend: "stablediffusion-ggml"})

		appConf := config.NewApplicationConfig(config.WithGeneratedContentDir(GinkgoT().TempDir()))
		Expect(ImageEditsEndpoint(nil, nil, appConf)(c)).To(Succeed())
		Expect(gotWidth).To(Equal(512))
		Expect(gotHeight).To(Equal(512))
	})

	It("rejects an empty mask file", func() {
		req := makeEditsMultipartRequest(
			map[string]string{"model": "qwen-image", "prompt": "edit"},
			[]editFilePart{
				{field: "image", name: "a.png", content: []byte("IMG")},
				{field: "mask", name: "mask.png"},
			},
		)
		rec := httptest.NewRecorder()
		c := echo.New().NewContext(req, rec)
		c.Set(middleware.CONTEXT_LOCALS_KEY_MODEL_CONFIG, &config.ModelConfig{Backend: "stablediffusion-ggml"})

		appConf := config.NewApplicationConfig(config.WithGeneratedContentDir(GinkgoT().TempDir()))
		err := ImageEditsEndpoint(nil, nil, appConf)(c)
		var httpErr *echo.HTTPError
		Expect(errors.As(err, &httpErr)).To(BeTrue())
		Expect(httpErr.Code).To(Equal(http.StatusBadRequest))
		Expect(httpErr.Message).To(Equal("empty mask file"))
	})

	It("rejects an invalid steps value", func() {
		req := makeEditsMultipartRequest(
			map[string]string{"model": "qwen-image", "prompt": "edit", "steps": "0"},
			[]editFilePart{{field: "image", name: "a.png", content: []byte("IMG")}},
		)
		rec := httptest.NewRecorder()
		c := echo.New().NewContext(req, rec)
		c.Set(middleware.CONTEXT_LOCALS_KEY_MODEL_CONFIG, &config.ModelConfig{Backend: "stablediffusion-ggml"})

		err := ImageEditsEndpoint(nil, nil, config.NewApplicationConfig())(c)
		Expect(err).To(HaveOccurred())
		httpErr, ok := err.(*echo.HTTPError)
		Expect(ok).To(BeTrue())
		Expect(httpErr.Code).To(Equal(http.StatusBadRequest))
	})

	It("cleans up temp files when the backend fails", func() {
		tmpDir, err := os.MkdirTemp("", "edits-fail")
		Expect(err).ToNot(HaveOccurred())
		DeferCleanup(func() { _ = os.RemoveAll(tmpDir) })
		appConf := config.NewApplicationConfig(config.WithGeneratedContentDir(tmpDir))

		var gotRefs []string
		orig := backend.ImageGenerationFunc
		backend.ImageGenerationFunc = func(ctx context.Context, height, width, step, seed int, positive_prompt, negative_prompt, src, dst string, loader *model.ModelLoader, modelConfig config.ModelConfig, appConfig *config.ApplicationConfig, refImages []string) (func() error, error) {
			gotRefs = append([]string(nil), refImages...)
			return func() error { return fmt.Errorf("backend exploded") }, nil
		}
		DeferCleanup(func() { backend.ImageGenerationFunc = orig })

		req := makeEditsMultipartRequest(
			map[string]string{"model": "qwen-image", "prompt": "edit"},
			[]editFilePart{{field: "image", name: "a.png", content: []byte("IMG")}},
		)
		rec := httptest.NewRecorder()
		c := echo.New().NewContext(req, rec)
		c.Set(middleware.CONTEXT_LOCALS_KEY_MODEL_CONFIG, &config.ModelConfig{Backend: "stablediffusion-ggml"})

		Expect(ImageEditsEndpoint(nil, nil, appConf)(c)).ToNot(Succeed())
		Expect(gotRefs).To(HaveLen(1))
		_, statErr := os.Stat(gotRefs[0])
		Expect(os.IsNotExist(statErr)).To(BeTrue())
	})
})
