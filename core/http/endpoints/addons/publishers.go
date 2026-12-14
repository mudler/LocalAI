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

// ListPublishers returns the publishers an administrator trusts.
// @Summary List the trusted add-on publishers (administrators)
// @Description Returns the revision of the publisher policy and the enrolled publishers. A named administrator's session or API key is needed. No MCP tool maps to this route.
// @Tags Addons
// @Produce json
// @Success 200 {object} object{revision=int,publishers=[]publishers.Publisher}
// @Failure 403 {object} AddonErrorResponse
// @Failure 503 {object} AddonErrorResponse
// @Router /api/addons/trusted-publishers [get]
func ListPublishers(g *gateway.Gateway, db *gorm.DB) echo.HandlerFunc {
	return managePublishers(g, db, "list")
}

// PreviewPublisher checks publisher details without storing them.
// @Summary Preview a trusted add-on publisher before enrolling it (administrator browser session)
// @Description Checks the trusted root and the identity and answers with the fingerprint to compare with the publisher and a review token for the save. Stores nothing. X-LocalAI-Confirm must be "trusted-publishers"; API keys, MCP sessions and tool calls are refused.
// @Tags Addons
// @Accept json
// @Produce json
// @Param X-LocalAI-Confirm header string true "trusted-publishers"
// @Param request body publishers.Draft true "Publisher details"
// @Success 200 {object} object{id=string,label=string,fingerprint=string,issuer=string,identity=string,repositories=[]string,revision=int,reviewToken=string}
// @Failure 400 {object} AddonErrorResponse
// @Failure 403 {object} AddonErrorResponse
// @Failure 503 {object} AddonErrorResponse
// @Router /api/addons/trusted-publishers/preview [post]
func PreviewPublisher(g *gateway.Gateway, db *gorm.DB) echo.HandlerFunc {
	return managePublishers(g, db, "preview")
}

// SavePublisher enrolls a previewed publisher.
// @Summary Enroll a trusted add-on publisher (administrator browser session)
// @Description Stores the publisher that was previewed: the request carries the review token and the fingerprint the administrator checked. Installs nothing and grants nothing. X-LocalAI-Confirm must be "trusted-publishers".
// @Tags Addons
// @Accept json
// @Produce json
// @Param X-LocalAI-Confirm header string true "trusted-publishers"
// @Param request body publishers.Enrollment true "Previewed publisher"
// @Success 200 {object} publishers.Publisher
// @Failure 400 {object} AddonErrorResponse
// @Failure 403 {object} AddonErrorResponse
// @Failure 409 {object} AddonErrorResponse
// @Failure 503 {object} AddonErrorResponse
// @Router /api/addons/trusted-publishers [post]
func SavePublisher(g *gateway.Gateway, db *gorm.DB) echo.HandlerFunc {
	return managePublishers(g, db, "save")
}

// RemovePublisher removes an enrolled publisher.
// @Summary Remove a trusted add-on publisher (administrator browser session)
// @Description Removes the publisher at the listed revision. X-LocalAI-Confirm must equal the publisher ID.
// @Tags Addons
// @Accept json
// @Produce json
// @Param id path string true "Publisher ID"
// @Param X-LocalAI-Confirm header string true "Publisher ID"
// @Param request body object{revision=int} true "Revision of the publisher policy"
// @Success 200 {object} object{revision=int}
// @Failure 400 {object} AddonErrorResponse
// @Failure 403 {object} AddonErrorResponse
// @Failure 409 {object} AddonErrorResponse
// @Failure 503 {object} AddonErrorResponse
// @Router /api/addons/trusted-publishers/{id} [delete]
func RemovePublisher(g *gateway.Gateway, db *gorm.DB) echo.HandlerFunc {
	return managePublishers(g, db, "remove")
}

// managePublishers always uses the authenticated named account, never the
// synthetic principal used by unrelated local-owner lifecycle operations.
func managePublishers(g *gateway.Gateway, db *gorm.DB, op string) echo.HandlerFunc {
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
