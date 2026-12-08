package middleware_test

import (
	"encoding/base64"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/labstack/echo/v4"
	"github.com/mudler/LocalAI/core/config"
	. "github.com/mudler/LocalAI/core/http/middleware"
	"github.com/mudler/LocalAI/core/schema"
	"github.com/mudler/LocalAI/pkg/model"
	"github.com/mudler/LocalAI/pkg/system"
	"github.com/mudler/LocalAI/pkg/utils"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

var _ = Describe("compressed chat audio", func() {
	// post sends one input_audio part per clip, each `seconds` of silence.
	post := func(seconds, clips int) *httptest.ResponseRecorder {
		ffmpeg, err := utils.FFmpegPath()
		if err != nil {
			Skip("ffmpeg not available")
		}
		dir := GinkgoT().TempDir()
		clip := filepath.Join(dir, "silence.aac")
		out, err := exec.Command(ffmpeg, "-f", "lavfi", "-i", "anullsrc=r=8000:cl=mono",
			"-t", fmt.Sprint(seconds), "-c:a", "aac", "-b:a", "8k", "-f", "adts", clip).CombinedOutput()
		Expect(err).ToNot(HaveOccurred(), string(out))
		data, err := os.ReadFile(clip)
		Expect(err).ToNot(HaveOccurred())

		Expect(os.WriteFile(filepath.Join(dir, "test-model.yaml"),
			[]byte("name: test-model\nbackend: llama\n"), 0644)).To(Succeed())
		ss := &system.SystemState{Model: system.Model{ModelsPath: dir}}
		appConfig := config.NewApplicationConfig()
		appConfig.SystemState = ss
		re := NewRequestExtractor(config.NewModelConfigLoader(dir), model.NewModelLoader(ss), appConfig)
		app := echo.New()
		app.POST("/v1/chat/completions",
			func(c echo.Context) error { return c.String(http.StatusOK, "ok") },
			re.SetModelAndConfig(func() schema.LocalAIRequest { return new(schema.OpenAIRequest) }),
			func(next echo.HandlerFunc) echo.HandlerFunc {
				return func(c echo.Context) error {
					if err := re.SetOpenAIRequest(c); err != nil {
						return err
					}
					return next(c)
				}
			},
		)

		part := `{"type":"input_audio","input_audio":{"data":"` + base64.StdEncoding.EncodeToString(data) + `","format":"wav"}}`
		body := `{"model":"test-model","messages":[{"role":"user","content":[` +
			strings.TrimSuffix(strings.Repeat(part+",", clips), ",") + `]}]}`
		req := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		app.ServeHTTP(rec, req)
		return rec
	}

	It("is accepted under the limit", func() {
		Expect(post(1, 2).Code).To(Equal(http.StatusOK))
	})

	It("is rejected when the clips of a request add up to more than the limit", func() {
		rec := post(301, 2)
		Expect(rec.Code).To(Equal(http.StatusBadRequest), rec.Body.String())
		Expect(rec.Body.String()).To(ContainSubstring("audio is too long"))
	})
})
