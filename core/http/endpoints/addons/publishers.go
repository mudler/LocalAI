// SPDX-License-Identifier: MIT
package addons

import (
	"errors"
	"io"
	"net/http"

	"github.com/labstack/echo/v4"
	"github.com/mudler/LocalAI/core/services/addons/gateway"
	"gorm.io/gorm"
)

// ManagePublishers always uses the authenticated named account, never the
// synthetic principal used by unrelated local-owner lifecycle operations.
func ManagePublishers(g *gateway.Gateway, db *gorm.DB, op string) echo.HandlerFunc {
	return func(c echo.Context) error {
		s := resolve(nil)
		a, err, ok := hostGrantsAdmin(c, db, s)
		if !ok {
			return err
		}
		ctx := c.Request().Context()
		call := gateway.PublisherCall{Op: op}
		if op != "list" {
			confirm := "trusted-publishers"
			if op == "remove" {
				call.ID = c.Param("id")
				confirm = call.ID
			}
			if !humanSurface(c, s, a, confirm) {
				return failure(c, 403, "This action requires your own browser session")
			}
			ctx = gateway.WithHumanSurface(ctx)
			call.Body, err = io.ReadAll(http.MaxBytesReader(c.Response(), c.Request().Body, gateway.PublisherBodyLimit))
			if err != nil {
				return failure(c, 400, "Invalid publisher request")
			}
		}
		if g == nil {
			return publisherUnavailable(c)
		}
		raw, err := g.Publishers(ctx, a, call)
		var unknown *gateway.OutcomeUnknown
		if errors.As(err, &unknown) {
			return c.JSON(503, AddonErrorResponse{Error: AddonError{Code: 503, Type: "outcome_unknown", Message: "Refresh the publisher list before retrying", OperationID: unknown.OperationID}})
		}
		if errors.Is(err, gateway.ErrUnavailable) {
			return publisherUnavailable(c)
		}
		if err != nil {
			return hostGrantsFailure(c, err)
		}
		return c.Blob(200, echo.MIMEApplicationJSON, raw)
	}
}

func publisherUnavailable(c echo.Context) error {
	return c.JSON(503, AddonErrorResponse{Error: AddonError{Code: 503, Type: "publisher_unavailable", Message: "Publisher policy unavailable"}})
}
