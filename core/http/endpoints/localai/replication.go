// SPDX-License-Identifier: MIT

package localai

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"

	"github.com/labstack/echo/v4"
	"github.com/mudler/LocalAI/core/application"
	"github.com/mudler/LocalAI/core/http/auth"
	"github.com/mudler/LocalAI/core/services/replication"
)

type ReplicationEndpoints struct{ App *application.Application }
type ReplicationSettings struct {
	Revision uint64               `json:"revision"`
	Settings replication.Settings `json:"settings"`
}

type ReplicationRun struct {
	Action string `json:"action" enums:"sync,verify"`
}

func readReplicationRequest(c echo.Context, dest any) error {
	d := json.NewDecoder(http.MaxBytesReader(c.Response(), c.Request().Body, 1<<20))
	d.DisallowUnknownFields()
	if d.Decode(dest) != nil || d.Decode(new(any)) != io.EOF {
		return echo.NewHTTPError(http.StatusBadRequest, "invalid replication request")
	}
	return nil
}

// Status godoc
// @Summary List replication datasets, policies and progress (administrator)
// @Tags replication
// @Produce json
// @Success 200 {object} replication.Status
// @Router /api/replication [get]
func (h ReplicationEndpoints) Status(c echo.Context) error {
	c.Response().Header().Set("Cache-Control", "no-store")
	return c.JSON(http.StatusOK, h.App.Replication().Status())
}

// Configure godoc
// @Summary Change replication policy from the administrator's browser
// @Tags replication
// @Accept json
// @Produce json
// @Param settings body ReplicationSettings true "Settings and current revision"
// @Success 200 {object} replication.Status
// @Router /api/replication [put]
func (h ReplicationEndpoints) Configure(c echo.Context) error {
	if !auth.IsOwnTab(c, h.App.AuthActive()) {
		return echo.NewHTTPError(http.StatusForbidden, "use the administrator settings page")
	}
	coord := h.App.Replication()
	if coord == nil {
		return echo.NewHTTPError(http.StatusConflict, "configure a replication receiver first")
	}
	var request ReplicationSettings
	if err := readReplicationRequest(c, &request); err != nil {
		return err
	}
	if err := coord.Configure(request.Settings, request.Revision); err != nil {
		if errors.Is(err, replication.ErrConflict) {
			return echo.NewHTTPError(http.StatusConflict, err.Error())
		}
		return echo.NewHTTPError(http.StatusBadRequest, "cannot apply replication settings, check the policies and dependencies")
	}
	return h.Status(c)
}

// Run godoc
// @Summary Queue replication or verification (administrator)
// @Tags replication
// @Accept json
// @Param action body ReplicationRun true "sync or verify"
// @Success 202 "Queued"
// @Router /api/replication/run [post]
func (h ReplicationEndpoints) Run(c echo.Context) error {
	coord := h.App.Replication()
	if coord == nil {
		return echo.NewHTTPError(http.StatusConflict, "configure a replication receiver first")
	}
	var req ReplicationRun
	if err := readReplicationRequest(c, &req); err != nil {
		return err
	}
	if err := coord.Trigger(req.Action); err != nil {
		return echo.NewHTTPError(http.StatusConflict, err.Error())
	}
	return c.NoContent(http.StatusAccepted)
}

// History godoc
// @Summary List recovery points for one dataset (administrator)
// @Tags replication
// @Produce json
// @Param dataset query string true "Dataset ID"
// @Success 200 {array} replication.Receipt
// @Router /api/replication/history [get]
func (h ReplicationEndpoints) History(c echo.Context) error {
	coord := h.App.Replication()
	if coord == nil {
		return echo.NewHTTPError(http.StatusConflict, "configure a replication receiver first")
	}
	items, err := coord.History(c.Request().Context(), c.QueryParam("dataset"))
	if errors.Is(err, replication.ErrInvalid) {
		return echo.NewHTTPError(http.StatusBadRequest, "invalid dataset")
	}
	if err != nil {
		return echo.NewHTTPError(http.StatusBadGateway, "cannot read replica history")
	}
	c.Response().Header().Set("Cache-Control", "no-store")
	return c.JSON(http.StatusOK, items)
}
