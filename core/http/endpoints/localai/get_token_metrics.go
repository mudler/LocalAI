package localai

import (
	"context"

	"github.com/labstack/echo/v4"
	"github.com/mudler/LocalAI/core/backend"
	"github.com/mudler/LocalAI/core/config"
	"github.com/mudler/LocalAI/core/http/middleware"
	"github.com/mudler/LocalAI/core/schema"
	"github.com/mudler/LocalAI/core/services/failover"
	"github.com/mudler/LocalAI/pkg/grpc/proto"
	"github.com/mudler/LocalAI/pkg/model"
	"github.com/mudler/xlog"
)

// TODO: This is not yet in use. Needs middleware rework, since it is not referenced.

// TokenMetricsEndpoint is an endpoint to get TokensProcessed Per Second for Active SlotID
//
//	@Summary	Get TokenMetrics for Active Slot.
//	@Tags tokenize
//	@Accept json
//	@Produce audio/x-wav
//	@Success	200		{string}	binary				"generated audio/wav file"
//	@Router		/v1/tokenMetrics [get]
//	@Router		/tokenMetrics [get]
func TokenMetricsEndpoint(cl *config.ModelConfigLoader, ml *model.ModelLoader, appConfig *config.ApplicationConfig, chains *failover.Manager) echo.HandlerFunc {
	return func(c echo.Context) error {

		input := new(schema.TokenMetricsRequest)

		// Get input data from the request body
		if err := c.Bind(input); err != nil {
			return err
		}

		modelFile, ok := c.Get(middleware.CONTEXT_LOCALS_KEY_MODEL_NAME).(string)
		if !ok || modelFile != "" {
			modelFile = input.Model
			xlog.Warn("Model not found in context", "model", input.Model)
		}

		cfg, err := cl.LoadModelConfigFileByNameDefaultOptions(modelFile, appConfig)

		if err != nil {
			xlog.Error("Error loading model config", "error", err)
			return err
		}
		var response *proto.MetricsResponse
		err = failover.Run(c.Request().Context(), chains, cl, appConfig, cfg, func(ctx context.Context, served *config.ModelConfig, _ func()) error {
			xlog.Debug("Token Metrics for model", "model", served.Model)
			response, err = backend.TokenMetrics(ctx, served.Model, ml, appConfig, *served)
			return err
		})
		if err != nil {
			return err
		}
		return c.JSON(200, response)
	}
}
