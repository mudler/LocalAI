package studio

import (
	"encoding/json"
	"net/http"

	"github.com/labstack/echo/v4"

	"github.com/mudler/LocalAI/core/schema"
	studiosvc "github.com/mudler/LocalAI/core/services/studio"
)

// The approvals of the workflows: the requests of runs that wait for a
// person. They need the chats feature only, not the triggers feature, as a
// person with write access to a project may answer for its owner.

const typeApprovalAnswered = "approval_answered"

var approvalRules = []errRule{
	fixed(http.StatusNotFound, typeNotFound, "approval not found", studiosvc.ErrApprovalNotFound),
	fixed(http.StatusForbidden, typeAuthz, "you can see this request but not answer it: the project is shared with you read-only", studiosvc.ErrApprovalReadOnly),
	fixed(http.StatusConflict, typeApprovalAnswered, "this request was already answered, timed out or its run ended", studiosvc.ErrApprovalAnswered),
	sentinelText(http.StatusBadRequest, typeInvalid, studiosvc.ErrBadApproval),
}

func failApproval(c echo.Context, err error) error {
	return mapErr(c, err, approvalRules, failWorkflow)
}

func workflowApprovalOut(v studiosvc.ApprovalView) schema.ChatsApproval {
	return schema.ChatsApproval{ID: v.ID, Kind: v.Kind, WorkflowID: v.WorkflowID, WorkflowName: v.WorkflowName, RunID: v.RunID,
		StepID: v.StepID, StepTitle: v.StepTitle, Item: v.Item, Message: v.Message, Who: v.Who, CanEdit: v.CanEdit,
		CanAnswer: v.CanAnswer, OwnerName: v.OwnerName, Tool: v.Tool, Inputs: v.Inputs, Expires: timePtr(v.Expires),
		Created: v.Created.UTC(), Answer: v.Answer}
}

// ListApprovals lists the requests that wait for the caller.
// @Summary List the requests of automations that wait for you.
// @Description A run asks a person before a step that sends or deletes, and an agent step asks before each such call. The list holds your own requests and those of the projects shared with you whose step asks the project; with read access to the project you see a request and cannot answer it (can_answer false). Oldest first.
// @Tags chats
// @Success 200 {object} schema.ChatsApprovalList "The requests that wait"
// @Failure 409 {object} schema.ErrorResponse "Workflows are off on this server"
// @Router /api/chats/approvals [get]
func (h *Handlers) ListApprovals(c echo.Context) error {
	w, ok := h.workflowsHost(c)
	if !ok {
		return nil
	}
	ctx := c.Request().Context()
	list, err := w.PendingApprovals(ctx, userID(c))
	if err != nil {
		return failApproval(c, err)
	}
	out := schema.ChatsApprovalList{Approvals: make([]schema.ChatsApproval, 0, len(list)), ApprovalsOff: w.ApprovalsOff()}
	for _, v := range list {
		out.Approvals = append(out.Approvals, workflowApprovalOut(v))
	}
	c.Response().Header().Set("Cache-Control", "no-store")
	return c.JSON(http.StatusOK, out)
}

// ApproveApproval approves a request.
// @Summary Approve a request of an automation.
// @Description The first answer counts: a request someone answered first, that timed out, or whose run ended is 409. edited replaces the inputs of the step, or the arguments of the agent's call, when the step lets the approver edit (can_edit). An agent step then goes on: the agent makes the call it asked for.
// @Tags chats
// @Param id path string true "approval id"
// @Param request body schema.ChatsApprovalAnswer false "edited inputs"
// @Success 200 {object} schema.ChatsApproval "The answered request"
// @Failure 400 {object} schema.ErrorResponse "The edited inputs are not valid"
// @Failure 403 {object} schema.ErrorResponse "The project is shared with you read-only"
// @Failure 404 {object} schema.ErrorResponse "No such request for you"
// @Failure 409 {object} schema.ErrorResponse "Already answered, timed out or ended"
// @Router /api/chats/approvals/{id}/approve [post]
func (h *Handlers) ApproveApproval(c echo.Context) error { return h.answerApproval(c, true) }

// RejectApproval rejects a request.
// @Summary Reject a request of an automation.
// @Description The step does not run: it is skipped, or it gives its "If rejected" output when it has one. A rejected call of an agent ends its step the same way; the agent does not go on. The first answer counts.
// @Tags chats
// @Param id path string true "approval id"
// @Success 200 {object} schema.ChatsApproval "The answered request"
// @Failure 403 {object} schema.ErrorResponse "The project is shared with you read-only"
// @Failure 404 {object} schema.ErrorResponse "No such request for you"
// @Failure 409 {object} schema.ErrorResponse "Already answered, timed out or ended"
// @Router /api/chats/approvals/{id}/reject [post]
func (h *Handlers) RejectApproval(c echo.Context) error { return h.answerApproval(c, false) }

func (h *Handlers) answerApproval(c echo.Context, approve bool) error {
	w, ok := h.workflowsHost(c)
	if !ok {
		return nil
	}
	var edited json.RawMessage
	if approve && c.Request().ContentLength != 0 {
		var req schema.ChatsApprovalAnswer
		if err := c.Bind(&req); err != nil {
			return fail(c, http.StatusBadRequest, typeInvalid, "the body is not valid JSON")
		}
		if req.Edited != nil {
			raw, err := json.Marshal(req.Edited)
			if err != nil {
				return fail(c, http.StatusBadRequest, typeInvalid, "the edited inputs are not valid")
			}
			edited = raw
		}
	}
	ctx := c.Request().Context()
	v, err := w.AnswerApproval(ctx, userID(c), c.Param("id"), approve, edited)
	if err != nil {
		return failApproval(c, err)
	}
	return c.JSON(http.StatusOK, workflowApprovalOut(v))
}
