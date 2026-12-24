package openai

import (
	"github.com/labstack/echo/v4"
	"github.com/mudler/LocalAI/core/http/middleware"
	"github.com/mudler/LocalAI/core/schema"
)

// servedModelName is the model the request middleware resolved and authorised.
// A handler must not read it again from the form: for a multipart request
// FormValue prefers the query to the body, the binder does not.
func servedModelName(c echo.Context) string {
	if input, ok := c.Get(middleware.CONTEXT_LOCALS_KEY_LOCALAI_REQUEST).(*schema.OpenAIRequest); ok {
		return input.Model
	}
	return c.FormValue("model")
}
