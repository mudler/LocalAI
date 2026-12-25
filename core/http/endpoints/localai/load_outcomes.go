package localai

import (
	"context"
	"errors"
	"net/http"
	"slices"
	"time"

	"github.com/labstack/echo/v4"

	"github.com/mudler/LocalAI/core/schema"
	"github.com/mudler/LocalAI/core/services/loadoutcome"
	"github.com/mudler/xlog"
)

// LoadOutcomeScope tells which outcomes still name something that exists. The
// record itself never hears that a model was deleted or a worker removed.
type LoadOutcomeScope struct {
	ModelExists func(name string) bool
	// WorkerIDs is nil on an instance with no workers.
	WorkerIDs func(ctx context.Context) ([]string, error)
}

// LoadOutcomesResponse lists how the last load of each model ended.
type LoadOutcomesResponse struct {
	// Outcomes holds one entry for each model and worker, the newest first.
	Outcomes []loadoutcome.Outcome `json:"outcomes"`
}

// DismissLoadOutcomeRequest names the failed load to put aside.
type DismissLoadOutcomeRequest struct {
	Model string `json:"model"`
	// NodeID is empty for a model that this server itself loaded.
	NodeID string `json:"node_id,omitempty"`
	// EndedAt is the ended_at of the failure that the caller saw.
	EndedAt time.Time `json:"ended_at"`
}

// ListLoadOutcomesEndpoint returns how the last load of each model ended
// @Summary List the outcome of the last load of each model
// @Description Returns one entry for each model and worker: loaded or failed, when, and the error. The record is in memory: it starts empty when the server starts.
// @Tags monitoring
// @Produce json
// @Success 200 {object} LoadOutcomesResponse "Outcomes, the newest first"
// @Router /api/load-outcomes [get]
func ListLoadOutcomesEndpoint(outcomes *loadoutcome.Service, scope LoadOutcomeScope) echo.HandlerFunc {
	return func(c echo.Context) error {
		var workers []string
		workersKnown := scope.WorkerIDs == nil
		if scope.WorkerIDs != nil {
			ids, err := scope.WorkerIDs(c.Request().Context())
			if err != nil {
				// An unread registry must not hide a failure.
				xlog.Warn("Failed to list the workers for the load outcomes", "error", err)
			} else {
				workers, workersKnown = ids, true
			}
		}
		resp := LoadOutcomesResponse{Outcomes: []loadoutcome.Outcome{}}
		for _, o := range outcomes.List() {
			if !scope.ModelExists(o.Model) {
				continue
			}
			if o.NodeID != "" && workersKnown && !slices.Contains(workers, o.NodeID) {
				continue
			}
			resp.Outcomes = append(resp.Outcomes, o)
		}
		return c.JSON(http.StatusOK, resp)
	}
}

// DismissLoadOutcomeEndpoint puts a failed load aside
// @Summary Dismiss a failed model load
// @Description Marks a failed load as dismissed for every administrator. The next load of the model on that worker clears the mark. ended_at must be the value from the list, so a newer failure is never dismissed unseen.
// @Tags monitoring
// @Accept json
// @Param request body DismissLoadOutcomeRequest true "The failed load"
// @Success 204 "Dismissed"
// @Failure 400 {object} schema.ErrorResponse "Bad request"
// @Failure 404 {object} schema.ErrorResponse "No failed load of this model"
// @Failure 409 {object} schema.ErrorResponse "A newer load of this model has ended"
// @Router /api/load-outcomes/dismiss [post]
func DismissLoadOutcomeEndpoint(outcomes *loadoutcome.Service) echo.HandlerFunc {
	return func(c echo.Context) error {
		var req DismissLoadOutcomeRequest
		if err := c.Bind(&req); err != nil || req.Model == "" || req.EndedAt.IsZero() {
			return loadOutcomeError(c, http.StatusBadRequest, "model and ended_at are required")
		}
		switch err := outcomes.Dismiss(req.Model, req.NodeID, req.EndedAt); {
		case errors.Is(err, loadoutcome.ErrNotFound):
			return loadOutcomeError(c, http.StatusNotFound, err.Error())
		case errors.Is(err, loadoutcome.ErrReplaced):
			return loadOutcomeError(c, http.StatusConflict, err.Error())
		case err != nil:
			return err
		}
		return c.NoContent(http.StatusNoContent)
	}
}

func loadOutcomeError(c echo.Context, code int, message string) error {
	return c.JSON(code, schema.ErrorResponse{Error: &schema.APIError{Code: code, Message: message, Type: "load_outcome_error"}})
}
