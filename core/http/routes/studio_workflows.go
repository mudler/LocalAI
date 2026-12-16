package routes

import (
	"github.com/labstack/echo/v4"

	studioendpoint "github.com/mudler/LocalAI/core/http/endpoints/studio"
)

// registerWorkflowRoutes adds the workflows API: automations with steps.
// The static "runs" segment wins over "/:id".
func registerWorkflowRoutes(e *echo.Echo, h *studioendpoint.Handlers, base string) {
	e.GET(base+"/workflows", h.ListWorkflows)
	e.POST(base+"/workflows", h.CreateWorkflow)
	e.POST(base+"/workflows/check", h.CheckWorkflow)
	e.GET(base+"/workflows/runs/:rid", h.GetWorkflowRun)
	e.POST(base+"/workflows/runs/:rid/stop", h.StopWorkflowRun)
	e.GET(base+"/workflows/runs/:rid/events", h.WorkflowRunEvents)
	e.GET(base+"/workflows/:id", h.GetWorkflow)
	e.PUT(base+"/workflows/:id", h.UpdateWorkflow)
	e.DELETE(base+"/workflows/:id", h.DeleteWorkflow)
	e.POST(base+"/workflows/:id/enable", h.EnableWorkflow)
	e.POST(base+"/workflows/:id/disable", h.DisableWorkflow)
	e.POST(base+"/workflows/:id/run", h.RunWorkflow)
	e.GET(base+"/workflows/:id/runs", h.WorkflowRuns)
	e.POST(base+"/workflows/:id/steps/:step/test", h.TestWorkflowStep)
	e.GET(base+"/workflows/:id/export", h.ExportWorkflow)
	e.GET(base+"/approvals", h.ListApprovals)
	e.POST(base+"/approvals/:id/approve", h.ApproveApproval)
	e.POST(base+"/approvals/:id/reject", h.RejectApproval)
}
