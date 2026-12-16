package localai

import (
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"os"
	"path/filepath"
	"strings"

	"github.com/labstack/echo/v4"
	"github.com/mudler/LocalAI/core/backend"
	"github.com/mudler/LocalAI/core/config"
	"github.com/mudler/LocalAI/core/http/middleware"
	"github.com/mudler/LocalAI/core/schema"
	"github.com/mudler/LocalAI/pkg/model"
	"github.com/mudler/xlog"
)

// VADEndpoint is Voice-Activation-Detection endpoint.
// JSON carries model and audio (16 kHz mono float32 PCM). multipart/form-data
// carries model and file. The file is written to a temporary directory and
// removed after the response; only that path is sent to the backend. The body
// limit is the server upload limit.
//
// @Summary Detect voice fragments in an audio stream
// @Description JSON body is model and audio (16 kHz mono float32 PCM). multipart/form-data is model and file. The file is removed after the response. The body limit is the server upload limit.
// @Tags audio
// @Accept json,multipart/form-data
// @Param request body schema.VADRequest false "JSON body (model, audio). Omit when sending a file."
// @Param model formData string false "model name when uploading a file"
// @Param file formData file false "audio file"
// @Success 200 {object} proto.VADResponse "Response"
// @Router /vad [post]
func VADEndpoint(cl *config.ModelConfigLoader, ml *model.ModelLoader, appConfig *config.ApplicationConfig) echo.HandlerFunc {
	return func(c echo.Context) error {
		input, ok := c.Get(middleware.CONTEXT_LOCALS_KEY_LOCALAI_REQUEST).(*schema.VADRequest)
		if !ok || input.Model == "" {
			return echo.ErrBadRequest
		}

		cfg, ok := c.Get(middleware.CONTEXT_LOCALS_KEY_MODEL_CONFIG).(*config.ModelConfig)
		if !ok || cfg == nil {
			return echo.ErrBadRequest
		}

		xlog.Debug("LocalAI VAD Request received", "model", input.Model)

		if !strings.HasPrefix(c.Request().Header.Get(echo.HeaderContentType), echo.MIMEApplicationJSON) {
			file, err := uploadedAudio(c, "file")
			if err != nil {
				return err
			}
			if file.Size == 0 {
				return echo.NewHTTPError(http.StatusBadRequest, "empty file upload")
			}
			f, err := file.Open()
			if err != nil {
				return err
			}
			defer func() { _ = f.Close() }()

			dir, err := os.MkdirTemp("", "vad")
			if err != nil {
				return err
			}
			defer func() { _ = os.RemoveAll(dir) }()

			dst := filepath.Join(dir, vadUploadName(file.Filename))
			dstFile, err := os.Create(dst)
			if err != nil {
				return err
			}
			if _, err := io.Copy(dstFile, f); err != nil {
				xlog.Debug("Audio file copying error", "filename", file.Filename, "dst", dst, "error", err)
				_ = dstFile.Close()
				return err
			}
			_ = dstFile.Close()
			// The file is the input. Drop samples so the backend receives the path alone.
			input.Audio = nil
			input.Dst = dst
		} else if len(input.Audio) == 0 {
			return echo.NewHTTPError(http.StatusBadRequest, "missing audio")
		}

		resp, err := backend.VAD(input, c.Request().Context(), ml, appConfig, *cfg)
		if err != nil {
			return err
		}

		return c.JSON(200, resp)
	}
}

// uploadedAudio reads a required multipart file field. A missing or broken
// upload is the caller's fault, so it is a 400 rather than a parser 500.
func uploadedAudio(c echo.Context, field string) (*multipart.FileHeader, error) {
	file, err := c.FormFile(field)
	if err != nil {
		return nil, echo.NewHTTPError(http.StatusBadRequest,
			fmt.Sprintf("missing or invalid %q file upload: %v", field, err))
	}
	return file, nil
}

// vadUploadName keeps the uploaded base name so the extension reaches the
// backend's decoder, and refuses a name that would leave the temp directory.
func vadUploadName(name string) string {
	base := filepath.Base(name)
	if base == "." || base == ".." || base == string(filepath.Separator) {
		return "audio.wav"
	}
	return base
}
