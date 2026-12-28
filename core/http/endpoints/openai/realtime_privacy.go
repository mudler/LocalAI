package openai

import (
	"net/http"

	"github.com/labstack/echo/v4"
	"github.com/mudler/LocalAI/core/privacy"
	"github.com/mudler/LocalAI/core/schema"
)

// refuseZeroRetentionRealtime refuses a realtime session that may leave no
// content. The session outlives its request, and its turns do not carry the
// privacy level: their traces and the output of the backends would be kept. It
// returns true when it answered the request.
func refuseZeroRetentionRealtime(c echo.Context) (bool, error) {
	if privacy.Allows(c.Request().Context(), privacy.StoreContent) {
		return false, nil
	}
	return true, c.JSON(http.StatusForbidden, schema.ErrorResponse{Error: &schema.APIError{
		Message: "a realtime session cannot be zero-retention", Code: http.StatusForbidden, Type: "incognito_forbidden",
	}})
}
