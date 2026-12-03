package studio

import (
	"context"
	"errors"
	"net/http"
	"strconv"
	"time"

	"github.com/labstack/echo/v4"

	"github.com/mudler/LocalAI/core/http/sse"
	"github.com/mudler/LocalAI/core/schema"
	studiosvc "github.com/mudler/LocalAI/core/services/studio"
	"github.com/mudler/LocalAI/core/services/studio/workflows"
	"github.com/mudler/LocalAI/core/services/studio/workflows/engine"
	"github.com/mudler/LocalAI/core/services/studio/workflows/node"
	wfstore "github.com/mudler/LocalAI/core/services/studio/workflows/store"
)

// The workflows API: automations with steps. The workflows run where the
// triggers run, so they need the triggers feature.

const typeWorkflowsOff = "workflows_off"

var workflowRules = []errRule{
	fixed(http.StatusNotFound, typeNotFound, "workflow not found", studiosvc.ErrWorkflowNotFound, wfstore.ErrNotFound),
	verbatim(http.StatusBadRequest, typeInvalid, studiosvc.ErrBadWorkflow.Error()+": ", studiosvc.ErrBadWorkflow),
	fixed(http.StatusConflict, typeConflict, "the workflow changed since you read it; read it again", wfstore.ErrConflict),
	fixed(http.StatusRequestEntityTooLarge, typeInvalid, "the received data is too large", engine.ErrTooLarge),
	fixed(http.StatusServiceUnavailable, typeServerError, "the server is shutting down", engine.ErrClosed),
	verbatim(http.StatusConflict, typeWorkflowsOff, "", studiosvc.ErrWorkflowsOff),
}

// failWorkflow maps the errors of the workflows host. A workflow with
// problems is 400 with the problems.
func failWorkflow(c echo.Context, err error) error {
	var pe *engine.ProblemsError
	if errors.As(err, &pe) {
		return c.JSON(http.StatusBadRequest, schema.ChatsWorkflowProblems{
			Error:    &schema.APIError{Message: "the workflow has problems", Code: http.StatusBadRequest, Type: typeInvalid},
			Problems: problemsOut(pe.Problems)})
	}
	return mapErr(c, err, workflowRules, failFor)
}

func (h *Handlers) workflowsHost(c echo.Context) (*studiosvc.Workflows, bool) {
	return feature(c, h.svc.Workflows(), func(c echo.Context) error { return failWorkflow(c, studiosvc.ErrWorkflowsOff) })
}

func secs(d time.Duration) int64 { return int64(d / time.Second) }

func dur(s int64) time.Duration { return time.Duration(s) * time.Second }

func problemsOut(ps []engine.Problem) []schema.ChatsWorkflowProblem {
	out := make([]schema.ChatsWorkflowProblem, 0, len(ps))
	for _, p := range ps {
		out = append(out, schema.ChatsWorkflowProblem{Step: p.Step, Link: p.Link, Field: p.Field, Fatal: p.Fatal, Code: p.Code, Message: p.Message})
	}
	return out
}

// workflowView is a workflow with what the API adds to it: its problems and
// the approval of each step.
func workflowView(ctx context.Context, h *studiosvc.Workflows, w workflows.Workflow, ps []engine.Problem) schema.ChatsWorkflow {
	out := workflowOut(w, ps)
	aps := h.StepApprovals(ctx, w)
	for i := range out.Steps {
		a := aps[out.Steps[i].ID]
		out.Steps[i].Approval, out.Steps[i].Risky = a.State, a.Risky
	}
	out.ApprovalsOff = h.ApprovalsOff()
	return out
}

func workflowOut(w workflows.Workflow, ps []engine.Problem) schema.ChatsWorkflow {
	out := schema.ChatsWorkflow{ID: w.ID, Name: w.Name, Description: w.Description, Enabled: w.Enabled, Version: w.Version,
		TriggerID: w.Start.TriggerID, ProjectID: w.ProjectID, Steps: make([]schema.ChatsWorkflowStep, 0, len(w.Steps)), Links: make([]schema.ChatsWorkflowLink, 0, len(w.Links)),
		Limits: schema.ChatsWorkflowLimits{RunTimeoutSeconds: secs(w.Limits.RunTimeout), MaxStepsPerRun: w.Limits.MaxStepsPerRun, MaxParallel: w.Limits.MaxParallel},
		Acts:   append([]string{}, w.Acts...), KeepDetailsSeconds: secs(w.KeepDetails), Problems: problemsOut(ps), Created: w.Created, Updated: w.Updated}
	for _, s := range w.Steps {
		st := schema.ChatsWorkflowStep{ID: s.ID, Kind: s.Kind, Title: s.Title, X: s.Pos.X, Y: s.Pos.Y, ConfigVersion: s.ConfigVersion,
			Config: s.Config, TimeLimitSeconds: secs(s.TimeLimit)}
		if s.Retry.Attempts > 0 || s.Retry.Backoff > 0 {
			st.Retry = &schema.ChatsWorkflowRetry{Attempts: s.Retry.Attempts, BackoffSeconds: secs(s.Retry.Backoff)}
		}
		if e := s.Each; e != nil {
			st.Each = &schema.ChatsWorkflowEach{Field: e.Field, Cap: e.Cap, Parallel: e.Parallel, OnFail: e.OnFail}
		}
		if a := s.Ask; a != nil {
			st.Ask = &schema.ChatsWorkflowAsk{Who: a.Who, WaitSeconds: secs(a.Wait), IfNoAnswer: a.IfNoAnswer, Message: a.Message,
				CanEdit: a.CanEdit, OnRejectOutput: a.OnRejectOutput}
		}
		out.Steps = append(out.Steps, st)
	}
	for _, l := range w.Links {
		out.Links = append(out.Links, schema.ChatsWorkflowLink(l))
	}
	return out
}

func workflowIn(req schema.ChatsWorkflowWrite) workflows.Workflow {
	w := workflows.Workflow{Name: req.Name, Description: req.Description, Start: workflows.Start{TriggerID: req.TriggerID}, ProjectID: req.ProjectID,
		Limits: workflows.Limits{RunTimeout: dur(req.Limits.RunTimeoutSeconds), MaxStepsPerRun: req.Limits.MaxStepsPerRun, MaxParallel: req.Limits.MaxParallel},
		Acts:   req.Acts, KeepDetails: engine.DefaultKeepDetails}
	if req.KeepDetailsSeconds != nil {
		w.KeepDetails = dur(*req.KeepDetailsSeconds)
	}
	for _, s := range req.Steps {
		st := workflows.Step{ID: s.ID, Kind: s.Kind, Title: s.Title, Pos: workflows.Pos{X: s.X, Y: s.Y}, ConfigVersion: s.ConfigVersion,
			Config: s.Config, TimeLimit: dur(s.TimeLimitSeconds)}
		if r := s.Retry; r != nil {
			st.Retry = workflows.Retry{Attempts: r.Attempts, Backoff: dur(r.BackoffSeconds)}
		}
		if e := s.Each; e != nil {
			st.Each = &workflows.Each{Field: e.Field, Cap: e.Cap, Parallel: e.Parallel, OnFail: e.OnFail}
		}
		if a := s.Ask; a != nil {
			st.Ask = &workflows.Ask{Who: a.Who, Wait: dur(a.WaitSeconds), IfNoAnswer: a.IfNoAnswer, Message: a.Message,
				CanEdit: a.CanEdit, OnRejectOutput: a.OnRejectOutput}
		}
		w.Steps = append(w.Steps, st)
	}
	for _, l := range req.Links {
		w.Links = append(w.Links, workflows.Link(l))
	}
	return w
}

func timePtr(t time.Time) *time.Time {
	if t.IsZero() {
		return nil
	}
	u := t.UTC()
	return &u
}

func workflowRunOut(r workflows.Run) schema.ChatsWorkflowRun {
	return schema.ChatsWorkflowRun{ID: r.ID, WorkflowID: r.WorkflowID, Version: r.Version, Status: string(r.Status), Error: r.Error,
		TriggerRunID: r.TriggerRunID, ByHand: r.StartedBy != "", Input: r.Input, Created: r.Created.UTC(), Started: timePtr(r.Started), Ended: timePtr(r.Ended)}
}

// ListWorkflows lists the workflows.
// @Summary List your workflows.
// @Description A workflow is an automation with steps: a start, then agents, add-on tools, paths, messages and Inbox rows, joined by links that carry typed fields from one step to the next. It runs where the triggers run, so it needs the triggers feature.
// @Tags chats
// @Success 200 {object} schema.ChatsWorkflowList "Your workflows, sorted by name"
// @Failure 409 {object} schema.ErrorResponse "Workflows are off on this server"
// @Router /api/chats/workflows [get]
func (h *Handlers) ListWorkflows(c echo.Context) error {
	w, ok := h.workflowsHost(c)
	if !ok {
		return nil
	}
	ctx := c.Request().Context()
	list, err := w.ListWorkflows(ctx, userID(c))
	if err != nil {
		return failWorkflow(c, err)
	}
	out := schema.ChatsWorkflowList{Workflows: make([]schema.ChatsWorkflow, 0, len(list)), ApprovalsOff: w.ApprovalsOff()}
	for _, wf := range list {
		out.Workflows = append(out.Workflows, workflowView(ctx, w, wf, w.Engine().Check(ctx, wf)))
	}
	return c.JSON(http.StatusOK, out)
}

// CreateWorkflow creates a workflow.
// @Summary Create a workflow.
// @Description The new workflow is off, except the workflow of a trigger that is on: that one is turned on in the same save, or the save is 400 with its problems and nothing is stored, so the trigger never skips its events. Another workflow with problems is saved with them (turn it on when there are none); one whose graph cannot be stored (a loop, a link to a step that does not exist) is 400 with the problems. A trigger starts at most one workflow, and while it does, its events start the workflow instead of a chat.
// @Tags chats
// @Param request body schema.ChatsWorkflowWrite true "the workflow"
// @Success 201 {object} schema.ChatsWorkflowSaved "The saved workflow, with its problems"
// @Failure 400 {object} schema.ChatsWorkflowProblems "The workflow is not valid, or it has problems and its trigger is on"
// @Failure 409 {object} schema.ErrorResponse "Workflows are off on this server"
// @Router /api/chats/workflows [post]
func (h *Handlers) CreateWorkflow(c echo.Context) error {
	return h.saveWorkflow(c, "", http.StatusCreated)
}

// UpdateWorkflow replaces a workflow.
// @Summary Replace a workflow.
// @Description Saves a new version. version must be the version you read; a workflow that changed meanwhile is 409. A workflow that was on is turned off when the new version has problems. The runs that go on keep their version.
// @Tags chats
// @Param id path string true "workflow id"
// @Param request body schema.ChatsWorkflowWrite true "the workflow"
// @Success 200 {object} schema.ChatsWorkflowSaved "The saved workflow, with its problems"
// @Failure 400 {object} schema.ChatsWorkflowProblems "The workflow is not valid"
// @Failure 404 {object} schema.ErrorResponse "No such workflow of yours"
// @Failure 409 {object} schema.ErrorResponse "The workflow changed since you read it"
// @Router /api/chats/workflows/{id} [put]
func (h *Handlers) UpdateWorkflow(c echo.Context) error {
	return h.saveWorkflow(c, c.Param("id"), http.StatusOK)
}

func (h *Handlers) saveWorkflow(c echo.Context, id string, status int) error {
	w, ok := h.workflowsHost(c)
	if !ok {
		return nil
	}
	var req schema.ChatsWorkflowWrite
	if err := c.Bind(&req); err != nil {
		return fail(c, http.StatusBadRequest, typeInvalid, "the body is not valid JSON")
	}
	in := workflowIn(req)
	in.ID = id
	saved, ps, err := w.SaveWorkflow(c.Request().Context(), userID(c), in, req.Version)
	if err != nil {
		return failWorkflow(c, err)
	}
	return c.JSON(status, schema.ChatsWorkflowSaved{Workflow: workflowView(c.Request().Context(), w, saved, ps)})
}

// CheckWorkflow checks a workflow without saving it.
// @Summary Check a workflow without saving it.
// @Description Answers the workflow as a save would (its problems, and for each step whether it asks first), and stores nothing. A graph that cannot be stored is 200 with fatal problems. id names the saved workflow that the body changes, if any. An editor calls it while a person edits.
// @Tags chats
// @Param request body schema.ChatsWorkflowCheck true "the workflow"
// @Success 200 {object} schema.ChatsWorkflow "The workflow as checked, not saved"
// @Failure 404 {object} schema.ErrorResponse "No such workflow of yours"
// @Failure 409 {object} schema.ErrorResponse "Workflows are off on this server"
// @Router /api/chats/workflows/check [post]
func (h *Handlers) CheckWorkflow(c echo.Context) error {
	w, ok := h.workflowsHost(c)
	if !ok {
		return nil
	}
	var req schema.ChatsWorkflowCheck
	if err := c.Bind(&req); err != nil {
		return fail(c, http.StatusBadRequest, typeInvalid, "the body is not valid JSON")
	}
	in := workflowIn(req.ChatsWorkflowWrite)
	in.ID = req.ID
	ctx := c.Request().Context()
	checked, ps, err := w.CheckWorkflow(ctx, userID(c), in)
	if err != nil {
		return failWorkflow(c, err)
	}
	return c.JSON(http.StatusOK, workflowView(ctx, w, checked, ps))
}

// GetWorkflow reads a workflow.
// @Summary Read a workflow with its problems.
// @Tags chats
// @Param id path string true "workflow id"
// @Success 200 {object} schema.ChatsWorkflow "The workflow"
// @Failure 404 {object} schema.ErrorResponse "No such workflow of yours"
// @Router /api/chats/workflows/{id} [get]
func (h *Handlers) GetWorkflow(c echo.Context) error {
	w, ok := h.workflowsHost(c)
	if !ok {
		return nil
	}
	wf, ps, err := w.GetWorkflow(c.Request().Context(), userID(c), c.Param("id"))
	if err != nil {
		return failWorkflow(c, err)
	}
	return c.JSON(http.StatusOK, workflowView(c.Request().Context(), w, wf, ps))
}

// DeleteWorkflow deletes a workflow.
// @Summary Delete a workflow with its runs.
// @Description Its runs that go on are stopped first. Its start trigger stays, and starts a chat again.
// @Tags chats
// @Param id path string true "workflow id"
// @Success 204 "Deleted"
// @Failure 404 {object} schema.ErrorResponse "No such workflow of yours"
// @Router /api/chats/workflows/{id} [delete]
func (h *Handlers) DeleteWorkflow(c echo.Context) error {
	w, ok := h.workflowsHost(c)
	if !ok {
		return nil
	}
	if err := w.DeleteWorkflow(c.Request().Context(), userID(c), c.Param("id")); err != nil {
		return failWorkflow(c, err)
	}
	return c.NoContent(http.StatusNoContent)
}

// EnableWorkflow turns a workflow on.
// @Summary Turn a workflow on.
// @Description A workflow with problems cannot be turned on: 400 with the problems.
// @Tags chats
// @Param id path string true "workflow id"
// @Success 204 "On"
// @Failure 400 {object} schema.ChatsWorkflowProblems "The workflow has problems"
// @Failure 404 {object} schema.ErrorResponse "No such workflow of yours"
// @Router /api/chats/workflows/{id}/enable [post]
func (h *Handlers) EnableWorkflow(c echo.Context) error { return h.enableWorkflow(c, true) }

// DisableWorkflow turns a workflow off.
// @Summary Turn a workflow off.
// @Description Its start trigger no longer starts it: the events of the trigger are skipped while the workflow is off. The runs that go on are not stopped.
// @Tags chats
// @Param id path string true "workflow id"
// @Success 204 "Off"
// @Failure 404 {object} schema.ErrorResponse "No such workflow of yours"
// @Router /api/chats/workflows/{id}/disable [post]
func (h *Handlers) DisableWorkflow(c echo.Context) error { return h.enableWorkflow(c, false) }

func (h *Handlers) enableWorkflow(c echo.Context, on bool) error {
	w, ok := h.workflowsHost(c)
	if !ok {
		return nil
	}
	if err := w.EnableWorkflow(c.Request().Context(), userID(c), c.Param("id"), on); err != nil {
		return failWorkflow(c, err)
	}
	return c.NoContent(http.StatusNoContent)
}

// RunWorkflow starts a run by hand.
// @Summary Run a workflow now.
// @Description Starts a run of the current version with input as the received data, also while the workflow is off. The run is queued; follow it with the events of the run.
// @Tags chats
// @Param id path string true "workflow id"
// @Param request body schema.ChatsWorkflowRunRequest false "the received data"
// @Success 202 {object} schema.ChatsWorkflowRun "The queued run"
// @Failure 400 {object} schema.ChatsWorkflowProblems "The workflow has problems"
// @Failure 404 {object} schema.ErrorResponse "No such workflow of yours"
// @Failure 413 {object} schema.ErrorResponse "The received data is too large"
// @Router /api/chats/workflows/{id}/run [post]
func (h *Handlers) RunWorkflow(c echo.Context) error {
	w, ok := h.workflowsHost(c)
	if !ok {
		return nil
	}
	var req schema.ChatsWorkflowRunRequest
	if c.Request().ContentLength != 0 {
		if err := c.Bind(&req); err != nil {
			return fail(c, http.StatusBadRequest, typeInvalid, "the body is not valid JSON")
		}
	}
	r, err := w.RunWorkflow(c.Request().Context(), userID(c), c.Param("id"), req.Input)
	if err != nil {
		return failWorkflow(c, err)
	}
	return c.JSON(http.StatusAccepted, workflowRunOut(r))
}

// TestWorkflowStep tests one step.
// @Summary Test one step of a workflow.
// @Description Runs the step once on inputs, or on the inputs of its last run, or on the examples of its fields. Nothing is kept and nothing is changed: a step that would write, send or delete says what it would do; an agent runs without the permission to send.
// @Tags chats
// @Param id path string true "workflow id"
// @Param step path string true "step id"
// @Param request body schema.ChatsWorkflowStepTestRequest false "the inputs"
// @Success 200 {object} schema.ChatsWorkflowStepTest "What the step gave"
// @Failure 400 {object} schema.ChatsWorkflowProblems "The step has problems"
// @Failure 404 {object} schema.ErrorResponse "No such workflow of yours"
// @Router /api/chats/workflows/{id}/steps/{step}/test [post]
func (h *Handlers) TestWorkflowStep(c echo.Context) error {
	w, ok := h.workflowsHost(c)
	if !ok {
		return nil
	}
	var req schema.ChatsWorkflowStepTestRequest
	if c.Request().ContentLength != 0 {
		if err := c.Bind(&req); err != nil {
			return fail(c, http.StatusBadRequest, typeInvalid, "the body is not valid JSON")
		}
	}
	var in node.Values
	if req.Inputs != nil {
		in = node.Values(req.Inputs)
	}
	res, err := w.TestWorkflowStep(c.Request().Context(), userID(c), c.Param("id"), c.Param("step"), in)
	if err != nil {
		return failWorkflow(c, err)
	}
	out := schema.ChatsWorkflowStepTest{Outputs: map[string]any{}, Skip: res.Skip}
	for k, v := range res.Out {
		out.Outputs[k] = v
	}
	return c.JSON(http.StatusOK, out)
}

// WorkflowRuns lists the runs of a workflow.
// @Summary List the runs of a workflow.
// @Tags chats
// @Param id path string true "workflow id"
// @Param limit query int false "at most this many runs (default 50, at most 200)"
// @Success 200 {object} schema.ChatsWorkflowRunList "The runs, newest first"
// @Failure 404 {object} schema.ErrorResponse "No such workflow of yours"
// @Router /api/chats/workflows/{id}/runs [get]
func (h *Handlers) WorkflowRuns(c echo.Context) error {
	w, ok := h.workflowsHost(c)
	if !ok {
		return nil
	}
	limit := 50
	if v, err := strconv.Atoi(c.QueryParam("limit")); err == nil && v > 0 {
		limit = min(v, 200)
	}
	runs, err := w.WorkflowRuns(c.Request().Context(), userID(c), c.Param("id"), limit)
	if err != nil {
		return failWorkflow(c, err)
	}
	out := schema.ChatsWorkflowRunList{Runs: make([]schema.ChatsWorkflowRun, 0, len(runs))}
	for _, r := range runs {
		out.Runs = append(out.Runs, workflowRunOut(r))
	}
	return c.JSON(http.StatusOK, out)
}

// GetWorkflowRun reads a run.
// @Summary Read a run of a workflow with its steps.
// @Tags chats
// @Param rid path string true "run id"
// @Success 200 {object} schema.ChatsWorkflowRunDetail "The run"
// @Failure 404 {object} schema.ErrorResponse "No such run of yours"
// @Router /api/chats/workflows/runs/{rid} [get]
func (h *Handlers) GetWorkflowRun(c echo.Context) error {
	w, ok := h.workflowsHost(c)
	if !ok {
		return nil
	}
	r, steps, err := w.WorkflowRun(c.Request().Context(), userID(c), c.Param("rid"))
	if err != nil {
		return failWorkflow(c, err)
	}
	out := schema.ChatsWorkflowRunDetail{Run: workflowRunOut(r), Steps: make([]schema.ChatsWorkflowStepRun, 0, len(steps))}
	for _, s := range steps {
		out.Steps = append(out.Steps, schema.ChatsWorkflowStepRun{StepID: s.StepID, Item: s.Item, Attempt: s.Attempt, Status: string(s.Status),
			Error: s.Error, Input: s.Input, Output: s.Output, Skip: s.Skip, Items: s.Items, ChatID: s.ChatID, Started: timePtr(s.Started), Ended: timePtr(s.Ended)})
	}
	return c.JSON(http.StatusOK, out)
}

// StopWorkflowRun stops a run.
// @Summary Stop a run of a workflow.
// @Description The steps that run are stopped, the chats of its agent steps too. A run that has ended stays as it is.
// @Tags chats
// @Param rid path string true "run id"
// @Success 204 "Stopped"
// @Failure 404 {object} schema.ErrorResponse "No such run of yours"
// @Router /api/chats/workflows/runs/{rid}/stop [post]
func (h *Handlers) StopWorkflowRun(c echo.Context) error {
	w, ok := h.workflowsHost(c)
	if !ok {
		return nil
	}
	if err := w.StopWorkflowRun(c.Request().Context(), userID(c), c.Param("rid")); err != nil {
		return failWorkflow(c, err)
	}
	return c.NoContent(http.StatusNoContent)
}

// WorkflowRunEvents streams the events of a run.
// @Summary Stream the events of a run of a workflow.
// @Description Server-sent events, one "event" per entry of the live record of the run (run and step started, waiting, done, failed, retried, skipped, stopped), with its seq as the event id. They hold no content of the run: read the run for its inputs and outputs. The stream starts after the seq in after (or Last-Event-ID), from the first event without it, and ends after the last event of the run. A comment line is sent every 25 seconds.
// @Tags chats
// @Produce text/event-stream
// @Param rid path string true "run id"
// @Param after query int false "resume after this seq"
// @Param Last-Event-ID header int false "resume after this seq (sent by a browser when it reconnects)"
// @Success 200 {object} schema.ChatsWorkflowRunEvent "An event stream"
// @Failure 400 {object} schema.ErrorResponse "The resume point is not a number"
// @Failure 404 {object} schema.ErrorResponse "No such run of yours"
// @Router /api/chats/workflows/runs/{rid}/events [get]
func (h *Handlers) WorkflowRunEvents(c echo.Context) error {
	w, ok := h.workflowsHost(c)
	if !ok {
		return nil
	}
	after, _, err := resumePoint(c)
	if err != nil {
		return fail(c, http.StatusBadRequest, typeInvalid, "the resume point must be a number")
	}
	ctx := c.Request().Context()
	f, err := w.FollowWorkflowRun(ctx, userID(c), c.Param("rid"), after)
	if err != nil {
		return failWorkflow(c, err)
	}
	defer f.Close()
	ch := make(chan workflows.RunEvent)
	go followEvents(ctx, f, ch)
	return sse.Stream(c, ch, feedHeartbeat, func(ev workflows.RunEvent) (string, string, any) {
		return strconv.FormatInt(ev.Seq, 10), "event", schema.ChatsWorkflowRunEvent{Seq: ev.Seq, TS: ev.TS.UTC(), Type: ev.Type, StepID: ev.StepID, Data: ev.Data}
	})
}

// followEvents hands the events of a follower to ch until the run ends or
// ctx does, then closes ch.
func followEvents(ctx context.Context, f *engine.Follower, ch chan<- workflows.RunEvent) {
	defer close(ch)
	for {
		evs, err := f.Next(ctx)
		for _, ev := range evs {
			select {
			case ch <- ev:
			case <-ctx.Done():
				return
			}
		}
		if err != nil { // io.EOF after the last event, or ctx ended
			return
		}
	}
}
