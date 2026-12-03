package localai

import (
	"net/http"

	"github.com/labstack/echo/v4"
	"github.com/mudler/LocalAI/core/config"
	"github.com/mudler/LocalAI/core/http/auth"
	"github.com/mudler/LocalAI/core/schema"
	"github.com/mudler/LocalAI/core/services/failover"
	"github.com/mudler/LocalAI/core/services/nodes"
	"gorm.io/gorm"
)

// ModelLoadStatusEndpoint reports the progress of a cold load that is
// currently running for a model, so a client that got a 503 while the model
// stages onto a worker can poll rather than blind-retry.
//
// Read-only and observability-shaped: it is not admin-gated (a caller allowed
// to ask for inference on a model may see why it is not answering yet) and it
// is not feature-gated, since a per-capability gate would make the explanation
// for a 503 depend on which modality the model happens to be. It does honour
// the user's model allowlist: a user who may not use a model gets the same
// answer as for a model with no load, so the route does not tell which models
// exist or load. authDB may be nil, or return nil, when auth is disabled.
//
// An alias reports the load of its target, because jobs are listed under the
// model that serves the request. The allowlist is checked against the
// requested name, before the alias is resolved, as on the inference path. A
// ":latest" suffix is ignored for the lookup but not for the allowlist, also as
// on the inference path. cl may be nil, and then no name is treated as an alias
// or a chain.
//
// A failover chain reports the load of its targets, or of its pinned target.
// fm may be nil, and then no chain is pinned.
//
// @Summary Report the progress of an in-flight model load.
// @Description Returns the live state of a distributed cold load (when the model loads on several nodes, the load that is furthest along): job id, phase, node, byte progress, ETA, lease freshness, and for a failed attempt the cause, whether the stop is pending and when the model is released. For a model alias, the response is the load of the target model and `model` names the target; the allowlist applies to the requested name. For a failover chain, the response is the load of the chain target that is furthest along (of the pinned target when the chain is pinned) and `model` names it. A `:latest` suffix is ignored for the lookup, as for inference. 404 means no load exists for the model, or the user's model allowlist does not include it. A database error is 503, never an empty answer. This is the same `loading` object the 503 response carries while a model is still staging.
// @Tags models
// @Produce json
// @Param id path string true "Model ID"
// @Success 200 {object} schema.ModelLoadingStatus "Live load progress"
// @Failure 404 {object} schema.ErrorResponse "No load is running for this model"
// @Failure 503 {object} schema.ErrorResponse "The job table could not be read"
// @Router /api/models/{id}/load-status [get]
func ModelLoadStatusEndpoint(cl *config.ModelConfigLoader, fm *failover.Manager, loadJobs func() nodes.LoadJobStore, authDB func() *gorm.DB) echo.HandlerFunc {
	return func(c echo.Context) error {
		modelID := c.Param("id")
		if modelID == "" {
			return c.JSON(http.StatusBadRequest, schema.ErrorResponse{
				Error: &schema.APIError{Message: "model id is required", Code: http.StatusBadRequest, Type: "invalid_request_error"},
			})
		}

		notLoading := schema.ErrorResponse{
			Error: &schema.APIError{
				Message: "no load is running for model " + modelID,
				Code:    http.StatusNotFound,
				Type:    "not_found_error",
			},
		}

		if user := auth.GetUser(c); user != nil && authDB != nil {
			if db := authDB(); db != nil && !auth.IsModelAllowed(db, user, modelID) {
				return c.JSON(http.StatusNotFound, notLoading)
			}
		}

		// Cold-load jobs are a distributed-mode concept: a single-host load is
		// synchronous and has no job to report on.
		var store nodes.LoadJobStore
		if loadJobs != nil {
			store = loadJobs()
		}
		if store == nil {
			return c.JSON(http.StatusNotFound, notLoading)
		}

		// A model may load on several nodes at once, and a failover chain on
		// several targets; report the load that is furthest along.
		var jobs []nodes.ModelLoadJob
		var err error
		for _, name := range loadStatusNames(cl, fm, modelID) {
			var found []nodes.ModelLoadJob
			if found, err = store.ListLoadJobs(c.Request().Context(), name); err != nil {
				break
			}
			jobs = append(jobs, found...)
		}
		job := nodes.MostAdvancedLoadJob(jobs)
		if err != nil {
			// Fail closed: a database error must not read as "no load is
			// running", or a caller would start a second one.
			return c.JSON(http.StatusServiceUnavailable, schema.ErrorResponse{
				Error: &schema.APIError{Message: err.Error(), Code: http.StatusServiceUnavailable, Type: "server_error"},
			})
		}
		if job == nil {
			return c.JSON(http.StatusNotFound, notLoading)
		}
		return c.JSON(http.StatusOK, nodes.LoadingStatus(job))
	}
}

// loadStatusNames returns the models whose loads answer for modelID. A pinned
// failover chain serves from its pinned target only. Otherwise any target of a
// chain can take the request, so all of them count.
func loadStatusNames(cl *config.ModelConfigLoader, fm *failover.Manager, modelID string) []string {
	served := cl.ServedModelName(modelID)
	if cl != nil && fm != nil {
		// Ask the manager about chains only: for an unknown chain name it
		// reads every config again, and this route is polled.
		if cfg, ok := cl.GetModelConfig(served); ok && cfg.IsFailover() {
			if st, ok := fm.ChainStatus(served); ok && st.Pinned != nil {
				return cl.ServingModelNames(*st.Pinned)
			}
		}
	}
	return cl.ServingModelNames(served)
}
