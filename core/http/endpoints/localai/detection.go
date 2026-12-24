package localai

import (
	"encoding/base64"
	"fmt"
	"net/http"

	"github.com/labstack/echo/v4"
	"github.com/mudler/LocalAI/core/backend"
	"github.com/mudler/LocalAI/core/config"
	"github.com/mudler/LocalAI/core/http/middleware"
	"github.com/mudler/LocalAI/core/schema"
	"github.com/mudler/LocalAI/pkg/model"
	"github.com/mudler/xlog"
)

// DetectionEndpoint is the LocalAI Detection endpoint https://localai.io/docs/api-reference/detection
// @Summary Detects objects in the input image.
// @Tags detection
// @Param request body schema.DetectionRequest true "query params"
// @Success 200 {object} schema.DetectionResponse "Response"
// @Router /v1/detection [post]
func DetectionEndpoint(cl *config.ModelConfigLoader, ml *model.ModelLoader, appConfig *config.ApplicationConfig) echo.HandlerFunc {
	return func(c echo.Context) error {

		input, ok := c.Get(middleware.CONTEXT_LOCALS_KEY_LOCALAI_REQUEST).(*schema.DetectionRequest)
		if !ok || input.Model == "" {
			return echo.ErrBadRequest
		}

		cfg, ok := c.Get(middleware.CONTEXT_LOCALS_KEY_MODEL_CONFIG).(*config.ModelConfig)
		if !ok || cfg == nil {
			return echo.ErrBadRequest
		}

		xlog.Debug("Detection", "image", input.Image, "modelFile", "modelFile", "backend", cfg.Backend)

		if err := validateDetectionPrompts(input); err != nil {
			return err
		}

		image, err := decodeImageInput(input.Image)
		if err != nil {
			return err
		}

		res, err := backend.Detection(c.Request().Context(), image, input.Prompt, input.Points, input.Boxes, input.Threshold, ml, appConfig, *cfg)
		if err != nil {
			return mapBackendError(err)
		}

		response := schema.DetectionResponse{
			Detections: make([]schema.Detection, len(res.Detections)),
		}
		for i, detection := range res.Detections {
			var mask string
			if len(detection.Mask) > 0 {
				mask = base64.StdEncoding.EncodeToString(detection.Mask)
			}
			response.Detections[i] = schema.Detection{
				X:          detection.X,
				Y:          detection.Y,
				Width:      detection.Width,
				Height:     detection.Height,
				ClassName:  detection.ClassName,
				Confidence: detection.Confidence,
				Mask:       mask,
			}
		}

		return c.JSON(200, response)
	}
}

// validateDetectionPrompts rejects point and box prompts that do not come in
// whole [x, y, label] triples and [x1, y1, x2, y2] quads. The backend reads
// only whole groups, so a partial group would otherwise be dropped silently.
func validateDetectionPrompts(input *schema.DetectionRequest) error {
	if len(input.Points)%3 != 0 {
		return echo.NewHTTPError(http.StatusBadRequest,
			fmt.Sprintf("invalid value for 'points': expected [x, y, label] triples, got %d numbers", len(input.Points)))
	}
	if len(input.Boxes)%4 != 0 {
		return echo.NewHTTPError(http.StatusBadRequest,
			fmt.Sprintf("invalid value for 'boxes': expected [x1, y1, x2, y2] quads, got %d numbers", len(input.Boxes)))
	}
	return nil
}
