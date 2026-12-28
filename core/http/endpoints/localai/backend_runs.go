package localai

import (
	"context"
	"errors"
	"net/http"
	"slices"
	"time"

	"github.com/labstack/echo/v4"

	"github.com/mudler/LocalAI/core/schema"
	"github.com/mudler/LocalAI/core/services/nodes"
	"github.com/mudler/LocalAI/pkg/model"
)

// BackendRunRegistry holds what the workers report. *nodes.NodeRegistry is one.
type BackendRunRegistry interface {
	List(ctx context.Context) ([]nodes.BackendNode, error)
	BackendRuns(ctx context.Context) (map[string]nodes.ReportedRuns, error)
	DismissBackendRun(ctx context.Context, nodeID, runID string) error
	LastLogs() *nodes.LastLogs
}

// BackendRunEntry is one process of a backend, on this server or on a worker.
type BackendRunEntry struct {
	model.BackendRun
	// NodeID is empty for a process that this server itself started.
	NodeID   string `json:"node_id,omitempty"`
	NodeName string `json:"node_name,omitempty"`
	// ModelRemoved says that no model with this name exists any more.
	ModelRemoved bool `json:"model_removed,omitempty"`
}

// BackendRunWorker says how much is known of the processes of a worker.
type BackendRunWorker struct {
	NodeID   string `json:"node_id"`
	NodeName string `json:"node_name"`
	// ReportedAt is when the worker last reported its processes. Absent for a
	// worker that never did, such as one of an older version.
	ReportedAt *time.Time `json:"reported_at,omitempty"`
	// Current is true when the report is the state of now: the worker answers
	// and its last report is recent.
	Current bool `json:"current"`
	// LastLogs names the models whose log this frontend relayed, and when it
	// last read each one.
	LastLogs map[string]time.Time `json:"last_logs,omitempty"`
}

// BackendRunsResponse lists the recorded processes of the backends.
type BackendRunsResponse struct {
	// Runs holds the processes, the newest first.
	Runs    []BackendRunEntry  `json:"runs"`
	Workers []BackendRunWorker `json:"workers"`
	// Storage says whether the logs of this server survive a restart.
	Storage model.LogStorage `json:"storage"`
}

// DismissBackendRunRequest names a crash to put aside.
type DismissBackendRunRequest struct {
	ID string `json:"id"`
	// NodeID is empty for a process that this server itself started.
	NodeID string `json:"node_id,omitempty"`
}

// ListBackendRunsEndpoint returns the processes of the backends
// @Summary List the processes of the backends
// @Description Returns one entry for each recorded process of a backend: when it started, whether it runs, and how it ended. "crashed" is an error code or a signal that LocalAI did not send. "stopped" is a stop by LocalAI, with the reason. "unknown" means that nobody saw the end. Backends that LocalAI does not start as a process, such as an external gRPC address, have no entry. The records of a worker are its last report, also when it is offline.
// @Tags monitoring
// @Produce json
// @Success 200 {object} BackendRunsResponse "Processes, the newest first"
// @Router /api/backend-runs [get]
func ListBackendRunsEndpoint(logs *model.BackendLogStore, modelExists func(name string) bool, registry BackendRunRegistry) echo.HandlerFunc {
	return func(c echo.Context) error {
		resp := BackendRunsResponse{Runs: []BackendRunEntry{}, Workers: []BackendRunWorker{}, Storage: logs.Storage()}
		exists := map[string]bool{}
		add := func(run model.BackendRun, node nodes.BackendNode) {
			if _, asked := exists[run.Model]; !asked {
				exists[run.Model] = modelExists(run.Model)
			}
			resp.Runs = append(resp.Runs, BackendRunEntry{BackendRun: run, NodeID: node.ID, NodeName: node.Name, ModelRemoved: !exists[run.Model]})
		}
		for _, run := range logs.Runs() {
			add(run, nodes.BackendNode{})
		}
		if registry != nil {
			ctx := c.Request().Context()
			workers, err := registry.List(ctx)
			if err != nil {
				return err
			}
			reports, err := registry.BackendRuns(ctx)
			if err != nil {
				return err
			}
			for _, node := range workers {
				if node.NodeType != "" && node.NodeType != nodes.NodeTypeBackend {
					continue
				}
				worker := BackendRunWorker{NodeID: node.ID, NodeName: node.Name, LastLogs: registry.LastLogs().Models(node.ID)}
				if report, ok := reports[node.ID]; ok {
					worker.ReportedAt = &report.ReportedAt
					answers := node.Status == nodes.StatusHealthy || node.Status == nodes.StatusDraining
					worker.Current = answers && time.Since(report.ReportedAt) < 3*nodes.BackendRunsResend
					for _, run := range report.Runs {
						if run.Status == model.RunRunning && !worker.Current {
							// It ran at the last report. Nobody knows about now.
							run.Status = model.RunUnknown
						}
						add(run, node)
					}
				}
				resp.Workers = append(resp.Workers, worker)
			}
		}
		slices.SortStableFunc(resp.Runs, func(a, b BackendRunEntry) int { return b.StartedAt.Compare(a.StartedAt) })
		return c.JSON(http.StatusOK, resp)
	}
}

// DismissBackendRunEndpoint puts a crash aside
// @Summary Dismiss the crash of a backend
// @Description Marks a crashed process as dismissed for every administrator. The next crash of the model is a new process, and shows again.
// @Tags monitoring
// @Accept json
// @Param request body DismissBackendRunRequest true "The crashed process"
// @Success 204 "Dismissed"
// @Failure 400 {object} schema.ErrorResponse "Bad request"
// @Failure 404 {object} schema.ErrorResponse "No crashed process with this ID"
// @Router /api/backend-runs/dismiss [post]
func DismissBackendRunEndpoint(logs *model.BackendLogStore, registry BackendRunRegistry) echo.HandlerFunc {
	return func(c echo.Context) error {
		var req DismissBackendRunRequest
		if err := c.Bind(&req); err != nil || req.ID == "" {
			return backendRunError(c, http.StatusBadRequest, "id is required")
		}
		var err error
		switch {
		case req.NodeID == "":
			err = logs.DismissRun(req.ID)
		case registry == nil:
			err = model.ErrRunNotFound
		default:
			err = registry.DismissBackendRun(c.Request().Context(), req.NodeID, req.ID)
		}
		switch {
		case errors.Is(err, model.ErrRunNotFound):
			return backendRunError(c, http.StatusNotFound, err.Error())
		case err != nil:
			return err
		}
		return c.NoContent(http.StatusNoContent)
	}
}

func backendRunError(c echo.Context, code int, message string) error {
	return c.JSON(code, schema.ErrorResponse{Error: &schema.APIError{Code: code, Message: message, Type: "backend_run_error"}})
}
