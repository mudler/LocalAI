package localai

import (
	"errors"
	"net/http"

	"github.com/labstack/echo/v4"
	"github.com/mudler/xlog"

	"github.com/mudler/LocalAI/core/schema"
	"github.com/mudler/LocalAI/core/services/distributed"
	"github.com/mudler/LocalAI/core/services/galleryop"
)

// ResumeOperationResponse is the answer to a resumed install.
type ResumeOperationResponse struct {
	// JobID is the new job of the install.
	JobID   string `json:"jobID"`
	Message string `json:"message"`
}

// ResumeOperationEndpoint starts a paused model install again.
// @Summary Resume a paused model install.
// @Description Starts a paused install again under a new job, with the request it was started with. The download goes on from the part that is still on the disk of the frontend that runs it, or starts again when there is none. Paused installs are in the "paused" list of GET /api/operations. Administrators only.
// @Tags operations
// @Param jobID path string true "jobID of the paused install"
// @Success 200 {object} ResumeOperationResponse
// @Failure 409 {object} schema.ErrorResponse "the install is not paused (any more)"
// @Failure 500 {object} schema.ErrorResponse
// @Router /api/operations/{jobID}/resume [post]
func ResumeOperationEndpoint(gs *galleryop.GalleryService, opcache *galleryop.OpCache) echo.HandlerFunc {
	return func(c echo.Context) error {
		jobID, element, err := gs.ResumeOperation(c.Param("jobID"))
		if err != nil {
			code := http.StatusInternalServerError
			if errors.Is(err, distributed.ErrChangeNotPaused) {
				code = http.StatusConflict
			}
			xlog.Error("Failed to resume operation", "error", err, "jobID", c.Param("jobID"))
			return c.JSON(code, schema.ErrorResponse{Error: &schema.APIError{Code: code, Message: err.Error(), Type: "resume_failed"}})
		}
		if opcache != nil {
			opcache.Set(element, jobID)
		}
		return c.JSON(http.StatusOK, ResumeOperationResponse{JobID: jobID, Message: "Installation resumed"})
	}
}
