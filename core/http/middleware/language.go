package middleware

import (
	"github.com/labstack/echo/v4"

	"github.com/mudler/LocalAI/pkg/addons/contract"
)

// RequestLanguage puts the language of the person who made the request in its
// context (contract.WithLanguage), so that an add-on tool call made for the
// request can tell the add-on and write its own notes in that language.
//
// The tag comes from the X-LocalAI-Language header, which the web UI sends
// with the language of its interface, else from the first language of
// Accept-Language. A request that names none, or a malformed one, is left as
// it is: the language is a hint for the words of a reply and never grants or
// refuses anything.
func RequestLanguage() echo.MiddlewareFunc {
	return func(next echo.HandlerFunc) echo.HandlerFunc {
		return func(c echo.Context) error {
			h := c.Request().Header
			if l := contract.RequestLanguage(h.Get(contract.LanguageHeader), h.Get("Accept-Language")); l != "" {
				c.SetRequest(c.Request().WithContext(contract.WithLanguage(c.Request().Context(), l)))
			}
			return next(c)
		}
	}
}
