package localai

import (
	"net/http"

	"github.com/labstack/echo/v4"
	"github.com/mudler/LocalAI/core/config"
	"github.com/mudler/LocalAI/core/gallery"
)

// SimulateGalleryRequest is the body of POST /models/simulate.
type SimulateGalleryRequest struct {
	// Entry is the gallery entry, or a list of entries, as YAML or JSON text.
	Entry string `json:"entry"`
	// BaseConfig is the content of the shared config the entry's url: points
	// at. It replaces fetching that url.
	BaseConfig string `json:"base_config,omitempty"`
	// Probe asks the server to check that each http(s) file answers.
	Probe bool `json:"probe,omitempty"`
}

// SimulateGalleryEndpoint checks a gallery entry the way an install would,
// without installing it. It is for contributors who write an entry and want to
// test it before publishing: the entry and its shared config are sent in the
// request, so no gallery has to be hosted and no local address is fetched. The
// route is administrator only, like the install it simulates, and the file
// probes go through the same external URL policy as a download.
// @Summary Simulate the install of a gallery entry without installing it.
// @Tags models
// @Param request body SimulateGalleryRequest true "The entry to check"
// @Success 200 {object} gallery.SimulateReport "Response"
// @Router /models/simulate [post]
func SimulateGalleryEndpoint(appConfig *config.ApplicationConfig) echo.HandlerFunc {
	return func(c echo.Context) error {
		// The body holds two texts of up to MaxSimulateInput bytes each.
		c.Request().Body = http.MaxBytesReader(c.Response(), c.Request().Body, 3*gallery.MaxSimulateInput)
		var req SimulateGalleryRequest
		if err := c.Bind(&req); err != nil {
			return c.JSON(http.StatusBadRequest, map[string]any{"error": "invalid request: " + err.Error()})
		}
		report := gallery.SimulateGalleryEntries(c.Request().Context(), appConfig.SystemState, req.Entry, gallery.SimulateOptions{
			BaseConfig: req.BaseConfig,
			Probe:      req.Probe,
		})
		return c.JSON(http.StatusOK, report)
	}
}
