// SPDX-License-Identifier: MIT

package openai

import (
	"encoding/base64"
	"io"
	"math"
	"mime/multipart"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/labstack/echo/v4"
	"github.com/mudler/xlog"

	"github.com/mudler/LocalAI/core/backend"
	"github.com/mudler/LocalAI/core/config"
	"github.com/mudler/LocalAI/core/http/middleware"
	"github.com/mudler/LocalAI/core/privacy"
	"github.com/mudler/LocalAI/core/schema"
	model "github.com/mudler/LocalAI/pkg/model"
)

// parseImageSize reads a WIDTHxHEIGHT form value for the image routes that
// take an upload. Empty and "auto" (what OpenAI clients send to leave the size
// to the server) mean 512x512. Both sides must be positive and fit the int32
// of the backend request, which would otherwise wrap them.
func parseImageSize(raw string) (width, height int, ok bool) {
	raw = strings.TrimSpace(raw)
	if raw == "" || raw == "auto" {
		return 512, 512, true
	}
	parts := strings.Split(raw, "x")
	if len(parts) != 2 {
		return 0, 0, false
	}
	w, werr := strconv.Atoi(parts[0])
	h, herr := strconv.Atoi(parts[1])
	if werr != nil || herr != nil || w <= 0 || h <= 0 || w > math.MaxInt32 || h > math.MaxInt32 {
		return 0, 0, false
	}
	return w, h, true
}

func saveMultipartFileToTempPNG(dir, prefix string, fh *multipart.FileHeader) (string, error) {
	src, err := fh.Open()
	if err != nil {
		return "", err
	}
	defer func() { _ = src.Close() }()

	tmp, err := os.CreateTemp(dir, prefix+"_*.png")
	if err != nil {
		return "", err
	}
	path := tmp.Name()

	if _, err := io.Copy(tmp, src); err != nil {
		_ = tmp.Close()
		_ = os.Remove(path)
		return "", err
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(path)
		return "", err
	}
	return path, nil
}

// ImageEditsEndpoint handles POST /v1/images/edits
//
// @Summary      Image edits
// @Description  Creates an edited or extended image given one or more original images and a prompt.
// @Tags         images
// @Accept       multipart/form-data
// @Produce      application/json
// @Param        model            formData  string  false  "Model identifier"
// @Param        prompt           formData  string  true   "Text prompt describing the desired edit"
// @Param        image            formData  file    false  "Image file to edit"
// @Param        image[]          formData  file    false  "Repeated image files to edit"
// @Param        mask             formData  file    false  "Optional mask image file: white areas are repainted, black areas are kept"
// @Param        size             formData  string  false  "Output image size (e.g. 512x512, 1024x1024); empty or auto means 512x512"
// @Param        n                formData  int     false  "Number of images to generate (clamped to 1)"
// @Param        steps            formData  int     false  "Number of inference steps (defaults to the model configuration)"
// @Param        response_format  formData  string  false  "Response format: url or b64_json"
// @Success      200 {object} schema.OpenAIResponse
// @Failure      400 {object} map[string]string
// @Failure      500 {object} map[string]string
// @Router       /v1/images/edits [post]
func ImageEditsEndpoint(cl *config.ModelConfigLoader, ml *model.ModelLoader, appConfig *config.ApplicationConfig) echo.HandlerFunc {
	return func(c echo.Context) error {
		form, err := c.MultipartForm()
		if err != nil {
			xlog.Error("Image Edits Endpoint - failed to parse multipart form", "error", err)
			return echo.NewHTTPError(http.StatusBadRequest, "invalid multipart form")
		}
		defer func() { _ = form.RemoveAll() }()

		prompt := ""
		if values := form.Value["prompt"]; len(values) > 0 {
			prompt = strings.TrimSpace(values[0])
		}
		if prompt == "" {
			xlog.Error("Image Edits Endpoint - missing prompt")
			return echo.NewHTTPError(http.StatusBadRequest, "prompt is required")
		}

		cfg, ok := c.Get(middleware.CONTEXT_LOCALS_KEY_MODEL_CONFIG).(*config.ModelConfig)
		if !ok || cfg == nil {
			xlog.Error("Image Edits Endpoint - model config not found in context")
			return echo.ErrBadRequest
		}

		width, height, ok := parseImageSize(c.FormValue("size"))
		if !ok {
			return echo.NewHTTPError(http.StatusBadRequest, "invalid value for 'size'")
		}

		if nStr := strings.TrimSpace(c.FormValue("n")); nStr != "" {
			n, err := strconv.Atoi(nStr)
			if err != nil || n < 1 {
				return echo.NewHTTPError(http.StatusBadRequest, "invalid value for 'n'")
			}
			// Clamped to 1 for v1.
		}

		stepOverride := 0
		if stepsStr := strings.TrimSpace(c.FormValue("steps")); stepsStr != "" {
			steps, err := strconv.Atoi(stepsStr)
			if err != nil || steps < 1 || steps > math.MaxInt32 {
				return echo.NewHTTPError(http.StatusBadRequest, "invalid value for 'steps'")
			}
			stepOverride = steps
		}

		respFormat := strings.TrimSpace(c.FormValue("response_format"))
		if respFormat != "" && respFormat != "url" && respFormat != "b64_json" {
			return echo.NewHTTPError(http.StatusBadRequest, "invalid value for 'response_format'")
		}
		if respFormat == "" {
			if cfg.ResponseFormat == "b64_json" {
				respFormat = "b64_json"
			} else {
				respFormat = "url"
			}
		}
		b64JSON := respFormat == "b64_json" || !privacy.Allows(c.Request().Context(), privacy.StoreContent)
		if !b64JSON && appConfig.GeneratedContentDir == "" {
			// Nothing under generated-images/ to point a client at; inline the result.
			b64JSON = true
		}

		var imageHeaders []*multipart.FileHeader
		imageHeaders = append(imageHeaders, form.File["image[]"]...)
		imageHeaders = append(imageHeaders, form.File["image"]...)
		if len(imageHeaders) == 0 {
			xlog.Error("Image Edits Endpoint - missing image file")
			return echo.NewHTTPError(http.StatusBadRequest, "missing image file")
		}

		tmpDir := appConfig.GeneratedContentDir
		if tmpDir != "" {
			if err := os.MkdirAll(tmpDir, 0750); err != nil {
				xlog.Error("Image Edits Endpoint - failed to create generated content dir", "error", err, "dir", tmpDir)
				return echo.NewHTTPError(http.StatusInternalServerError, "failed to prepare storage")
			}
		}

		var (
			refImages []string
			maskRef   string
			dst       string
			success   bool
		)
		defer func() {
			for _, p := range refImages {
				if p != "" {
					if rerr := os.Remove(p); rerr != nil && !os.IsNotExist(rerr) {
						xlog.Warn("Image Edits Endpoint - failed to remove ref image", "error", rerr, "file", p)
					}
				}
			}
			if maskRef != "" {
				if rerr := os.Remove(maskRef); rerr != nil && !os.IsNotExist(rerr) {
					xlog.Warn("Image Edits Endpoint - failed to remove mask file", "error", rerr, "file", maskRef)
				}
			}
			if (!success || b64JSON) && dst != "" {
				if rerr := os.Remove(dst); rerr != nil && !os.IsNotExist(rerr) {
					xlog.Warn("Image Edits Endpoint - failed to remove output file", "error", rerr, "file", dst)
				}
			}
		}()

		for _, fh := range imageHeaders {
			if fh.Size == 0 {
				return echo.NewHTTPError(http.StatusBadRequest, "empty image file")
			}
			p, err := saveMultipartFileToTempPNG(tmpDir, "refimg", fh)
			if err != nil {
				return err
			}
			refImages = append(refImages, p)
		}

		if maskHeaders := form.File["mask"]; len(maskHeaders) > 0 {
			if maskHeaders[0].Size == 0 {
				return echo.NewHTTPError(http.StatusBadRequest, "empty mask file")
			}
			maskRef, err = saveMultipartFileToTempPNG(tmpDir, "refmask", maskHeaders[0])
			if err != nil {
				return err
			}
		}

		outDir := tmpDir
		if !b64JSON && tmpDir != "" {
			outDir = filepath.Join(tmpDir, "images")
			if err := os.MkdirAll(outDir, 0750); err != nil {
				xlog.Error("Image Edits Endpoint - failed to create images dir", "error", err, "dir", outDir)
				return echo.NewHTTPError(http.StatusInternalServerError, "failed to prepare storage")
			}
		}
		outTmp, err := os.CreateTemp(outDir, "out_*.png")
		if err != nil {
			return err
		}
		dst = outTmp.Name()
		if cerr := outTmp.Close(); cerr != nil {
			xlog.Warn("Image Edits Endpoint - failed to close out temp file", "error", cerr)
		}

		editCfg := *cfg
		if editCfg.Backend == "" || editCfg.Backend == "stablediffusion" {
			editCfg.Backend = model.StableDiffusionGGMLBackend
		}
		// stablediffusion-ggml applies a mask to the init image (src), not to
		// the reference images. Without a mask src stays empty, so the edit is
		// not turned into img2img.
		src := ""
		if maskRef != "" {
			editCfg.Diffusers.EnableParameters = enableParametersWithMask(cfg.Diffusers.EnableParameters, maskRef)
			src = refImages[0]
		}

		step := editCfg.Step
		if stepOverride > 0 {
			step = stepOverride
		}
		if step <= 0 {
			step = 25
		}
		seed := 0
		if editCfg.Seed != nil {
			seed = *editCfg.Seed
		}

		fn, err := backend.ImageGenerationFunc(
			c.Request().Context(),
			height,
			width,
			step,
			seed,
			prompt,
			"",
			src,
			dst,
			ml,
			editCfg,
			appConfig,
			refImages,
		)
		if err != nil {
			return err
		}

		if err := fn(); err != nil {
			return err
		}

		var item schema.Item
		if b64JSON {
			data, err := os.ReadFile(dst)
			if err != nil {
				return err
			}
			item.B64JSON = base64.StdEncoding.EncodeToString(data)
		} else {
			baseURL := middleware.BaseURL(c)
			imgURL, err := url.JoinPath(baseURL, "generated-images", filepath.Base(dst))
			if err != nil {
				return err
			}
			item.URL = imgURL
		}

		resp := &schema.OpenAIResponse{
			ID:      uuid.New().String(),
			Created: int(time.Now().Unix()),
			Data:    []schema.Item{item},
			Usage: &schema.OpenAIUsage{
				PromptTokens:     0,
				CompletionTokens: 0,
				TotalTokens:      0,
				InputTokens:      0,
				OutputTokens:     0,
				InputTokensDetails: &schema.InputTokensDetails{
					TextTokens:  0,
					ImageTokens: 0,
				},
			},
		}

		if err := c.JSON(http.StatusOK, resp); err != nil {
			return err
		}
		success = true
		return nil
	}
}
