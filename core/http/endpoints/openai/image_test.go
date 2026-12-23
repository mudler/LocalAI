package openai

import (
	"encoding/base64"
	"fmt"
	"math"
	"net/http"
	"net/http/httptest"
	"os"

	"github.com/labstack/echo/v4"
	"github.com/mudler/LocalAI/core/config"
	"github.com/mudler/LocalAI/core/http/middleware"
	"github.com/mudler/LocalAI/core/schema"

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
