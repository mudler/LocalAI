package studio

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/mudler/LocalAI/core/services/notify"
	"github.com/mudler/LocalAI/core/services/studio/projects"
	"github.com/mudler/LocalAI/core/services/studio/workflows"
	"github.com/mudler/LocalAI/core/services/studio/workflows/engine"
	wfstore "github.com/mudler/LocalAI/core/services/studio/workflows/store"
)

// The approvals of the workflows: the requests a run makes to a person before
// a step whose owner turned its approval on, or, in such an agent step,
// before a call that does not only read.
//
// Who may answer: the owner of the workflow, and, when the step asks the
// project, every person with write access to the project of the workflow
// (a workspace grant on its folder, see projects.ResolveSharedNode). A person
// with read access sees the request and cannot answer it. The access is asked
// of the workspace when the list is read and again when someone answers, so a
// revoke holds at once. With several people, the first answer counts.
//
// State mode: shared. Everything is in the workflows store and the Inbox
// store; any frontend lists and answers, and the leader picks the answer up.

var (
	// ErrApprovalNotFound is returned for an approval that does not exist or
	// that the caller may not see.
	ErrApprovalNotFound = errors.New("studio: approval not found")
	// ErrApprovalReadOnly is returned when the caller sees an approval but
	// may not answer it.
	ErrApprovalReadOnly = errors.New("studio: you can see this request but not answer it: the project is shared with you read-only")
	// ErrApprovalAnswered is returned when someone answered first, or the
	// request timed out or its run ended.
	ErrApprovalAnswered = errors.New("studio: this request was already answered, timed out or its run ended")
	// ErrBadApproval is returned for an answer the request cannot take.
	ErrBadApproval = errors.New("studio: invalid answer")
)

// ApprovalView is a pending approval as a person sees it.
type ApprovalView struct {
	workflows.Approval
	WorkflowID   string
	WorkflowName string
	StepTitle    string
	Message      string
	CanEdit      bool
	Who          []string
	// OwnerName is the display name of the owner when the caller is not the
	// owner; never an account id.
	OwnerName string
	// CanAnswer is false for a person with read access to the project.
	CanAnswer bool
	// Inputs are the inputs of the step, or the arguments of the call of an
	// agent; empty when the run keeps no content.
	Inputs json.RawMessage
	// Tool names the call of an agent (kind agent_call).
	Tool string
}

// approvalKey is the key of the Inbox row of an approval.
func approvalKey(id string) string { return "workflow-approval:" + id }

// approvalChanged is the engine's Approval hook: an open approval is a keyed
// row of the owner's Inbox, which no trim removes; a closed one takes the row
// away. People of the project see the request in their Inbox list of
// requests (PendingApprovals) and get no row: the server cannot list every
// person a folder grant reaches (a grant can name a group).
func (w *Workflows) approvalChanged(ctx context.Context, a workflows.Approval) {
	n := w.svc.d.Notify
	if n == nil {
		return
	}
	row := notify.Notification{Principal: a.Owner, Kind: notify.KindNeedsAttention, Status: notify.StatusOK, Source: notify.SourceTrigger,
		Key: approvalKey(a.ID), Link: "/app/automations", ToChat: true}
	if a.Answer == "" {
		row.Ids = []string{a.ID}
		row.Title, row.Body, row.Code, row.Params = w.approvalText(ctx, a)
	}
	if _, _, err := n.Upsert(ctx, notify.Clean(row), notify.ModeSet); err != nil {
		w.log.Warn("studio: could not update the Inbox row of an approval", "approval", a.ID, "error", err)
	}
}

// approvalText is the English title and body of the Inbox row of an
// approval: the names the owner gave, never content of the run. code
// (approval.step, approval.agentCall or approval.message) and params
// (workflow, step and message) let the interface word the row in the
// language of the person; they are empty when the workflow cannot be read.
func (w *Workflows) approvalText(ctx context.Context, a workflows.Approval) (title, body, code string, params map[string]any) {
	title, body = "An automation waits for you", "A step asks for your approval before it runs."
	r, err := w.o.Store.GetRun(ctx, a.RunID)
	if err != nil {
		return title, body, "", nil
	}
	wf, err := w.o.Store.WorkflowVersion(ctx, r.WorkflowID, r.Version)
	if err != nil {
		return title, body, "", nil
	}
	title = wf.Name + " waits for you"
	step := a.StepID
	params = map[string]any{"workflow": wf.Name}
	var ask *workflows.Ask
	if i := slices.IndexFunc(wf.Steps, func(s workflows.Step) bool { return s.ID == a.StepID }); i >= 0 {
		if wf.Steps[i].Title != "" {
			step = wf.Steps[i].Title
		}
		ask = wf.Steps[i].Ask
	}
	params["step"] = step
	if ask != nil && ask.Message != "" {
		params["message"] = ask.Message
		return title, step + ": " + ask.Message, "approval.message", params
	}
	if a.Kind == workflows.ApprovalAgentCall {
		return title, step + ": the agent wants to make a call that sends or deletes.", "approval.agentCall", params
	}
	return title, step + ": approve or reject it before it runs.", "approval.step", params
}

// ApprovalsOff reports the server switch that turns the approvals off.
func (w *Workflows) ApprovalsOff() bool { return w.o.ApprovalsOff != nil && w.o.ApprovalsOff() }

// StepApprovals tells, for each step of a workflow, whether it asks first.
func (w *Workflows) StepApprovals(ctx context.Context, wf workflows.Workflow) map[string]engine.StepApproval {
	return w.eng.Approvals(ctx, wf)
}

// approvalAccess tells what user may do with the approval a of the workflow
// version wf: see it, and answer it.
func (w *Workflows) approvalAccess(ctx context.Context, user string, a workflows.Approval, wf workflows.Workflow, who []string) (see, answer bool, err error) {
	p := principal(user)
	if p == principal(a.Owner) {
		return true, true, nil
	}
	if !slices.Contains(who, engine.WhoProject) {
		return false, false, nil
	}
	sh, ok, err := w.sharedProject(ctx, p, wf)
	if err != nil || !ok {
		return false, false, err
	}
	return true, sharedWriteRefusal(sh) == "", nil
}

// sharedProject resolves the project of a workflow as viewer sees it now:
// ok is false when the workflow has no project or it is not shared with the
// viewer. The project is found by the node of its folder, never by the id
// in a manifest.
func (w *Workflows) sharedProject(ctx context.Context, viewer string, wf workflows.Workflow) (projects.Shared, bool, error) {
	ps := w.svc.d.Projects
	if ps == nil || wf.ProjectID == "" {
		return projects.Shared{}, false, nil
	}
	own, err := ps.Get(ctx, wf.Owner, wf.ProjectID)
	switch {
	case errors.Is(err, projects.ErrNotFound), errors.Is(err, projects.ErrInvalid):
		// A project that is gone or broken asks nobody but the owner.
		return projects.Shared{}, false, nil
	case err != nil:
		return projects.Shared{}, false, err
	case own.Node <= 0:
		return projects.Shared{}, false, nil
	}
	sh, err := ps.ResolveSharedNode(ctx, viewer, own.Node)
	switch {
	case errors.Is(err, projects.ErrNotFound), errors.Is(err, projects.ErrInvalid), errors.Is(err, projects.ErrForbidden):
		return projects.Shared{}, false, nil
	case err != nil:
		return projects.Shared{}, false, err
	case sh.OwnerPrincipal != principal(wf.Owner):
		return projects.Shared{}, false, nil
	}
	return sh, true, nil
}

// approvalContext reads what a view of an approval needs: the run, its
// workflow version and the step.
func (w *Workflows) approvalContext(ctx context.Context, a workflows.Approval) (workflows.Run, workflows.Workflow, *workflows.Step, error) {
	r, err := w.o.Store.GetRun(ctx, a.RunID)
	if err != nil {
		return r, workflows.Workflow{}, nil, err
	}
	wf, err := w.o.Store.WorkflowVersion(ctx, r.WorkflowID, r.Version)
	if err != nil {
		return r, wf, nil, err
	}
	// The project and the name are the current ones: a person given access
	// to the project now may answer a run that started before.
	if cur, err := w.o.Store.GetWorkflow(ctx, r.WorkflowID); err == nil {
		wf.ProjectID, wf.Name = cur.ProjectID, cur.Name
	}
	i := slices.IndexFunc(wf.Steps, func(s workflows.Step) bool { return s.ID == a.StepID })
	if i < 0 {
		return r, wf, nil, fmt.Errorf("studio: the step %q of the approval is gone: %w", a.StepID, wfstore.ErrNotFound)
	}
	return r, wf, &wf.Steps[i], nil
}

// approvalPayload is the Payload of an approval as the engine and the agent
// gate write it.
type approvalPayload struct {
	Who       []string        `json:"who"`
	Inputs    json.RawMessage `json:"inputs,omitempty"`
	Tool      string          `json:"tool,omitempty"`
	Arguments json.RawMessage `json:"arguments,omitempty"`
	// Hash identifies the call of an agent_call (callHash).
	Hash string `json:"hash,omitempty"`
}

// viewOf builds the view of an approval for user; ok is false when user may
// not see it.
func (w *Workflows) viewOf(ctx context.Context, user string, a workflows.Approval) (ApprovalView, bool, error) {
	r, wf, step, err := w.approvalContext(ctx, a)
	if errors.Is(err, wfstore.ErrNotFound) {
		return ApprovalView{}, false, nil // a request whose run is gone is not shown
	}
	if err != nil {
		return ApprovalView{}, false, err
	}
	var pl approvalPayload
	_ = json.Unmarshal(a.Payload, &pl)
	ask := step.Ask
	if ask == nil {
		ask = &workflows.Ask{}
	}
	who := pl.Who
	if len(who) == 0 {
		who = engine.AskWho(ask)
	}
	see, answer, err := w.approvalAccess(ctx, user, a, wf, who)
	if err != nil || !see {
		return ApprovalView{}, false, err
	}
	v := ApprovalView{Approval: a, WorkflowID: wf.ID, WorkflowName: wf.Name, StepTitle: step.Title, Message: ask.Message, CanEdit: ask.CanEdit && engine.Keeps(r),
		Who: who, CanAnswer: answer, Inputs: pl.Inputs, Tool: pl.Tool}
	if a.Kind == workflows.ApprovalAgentCall {
		v.Inputs = pl.Arguments
	}
	if principal(user) != principal(a.Owner) && w.svc.d.Projects != nil {
		v.OwnerName = w.svc.d.Projects.DisplayName(ctx, a.Owner)
	}
	return v, true, nil
}

// PendingApprovals lists the requests that wait for user: their own, and
// those of the projects shared with them, oldest first.
func (w *Workflows) PendingApprovals(ctx context.Context, user string) ([]ApprovalView, error) {
	p := principal(user)
	owners := []string{p}
	if ps := w.svc.d.Projects; ps != nil {
		shared, err := ps.SharedWith(ctx, p)
		if err != nil && !errors.Is(err, projects.ErrForbidden) {
			return nil, err
		}
		for _, sh := range shared {
			if sh.OwnerPrincipal != "" && !slices.Contains(owners, sh.OwnerPrincipal) {
				owners = append(owners, sh.OwnerPrincipal)
			}
		}
	}
	out := []ApprovalView{}
	for _, owner := range owners {
		list, err := w.o.Store.PendingApprovals(ctx, owner)
		if err != nil {
			return nil, err
		}
		for _, a := range list {
			v, ok, err := w.viewOf(ctx, p, a)
			if err != nil {
				return nil, err
			}
			if ok {
				out = append(out, v)
			}
		}
	}
	slices.SortStableFunc(out, func(a, b ApprovalView) int { return a.Created.Compare(b.Created) })
	return out, nil
}

// AnswerApproval answers a request for user: approve or reject. edited
// replaces the inputs of the step (or the arguments of the call) when the
// step lets the approver edit.
func (w *Workflows) AnswerApproval(ctx context.Context, user, id string, approve bool, edited json.RawMessage) (ApprovalView, error) {
	p := principal(user)
	a, err := w.o.Store.GetApproval(ctx, id)
	if errors.Is(err, wfstore.ErrNotFound) {
		return ApprovalView{}, ErrApprovalNotFound
	}
	if err != nil {
		return ApprovalView{}, err
	}
	v, ok, err := w.viewOf(ctx, p, a)
	switch {
	case err != nil:
		return ApprovalView{}, err
	case !ok:
		return ApprovalView{}, ErrApprovalNotFound
	case !v.CanAnswer:
		return ApprovalView{}, ErrApprovalReadOnly
	case a.Answer != "":
		return ApprovalView{}, ErrApprovalAnswered
	}
	answer := workflows.AnswerRejected
	if approve {
		answer = workflows.AnswerApproved
	}
	if len(edited) > 0 {
		if !approve {
			return ApprovalView{}, fmt.Errorf("%w: only an approval takes edited inputs", ErrBadApproval)
		}
		if !v.CanEdit {
			return ApprovalView{}, fmt.Errorf("%w: this request cannot be edited: the step does not allow it, or the run keeps no content", ErrBadApproval)
		}
		var obj map[string]any
		if json.Unmarshal(edited, &obj) != nil || obj == nil {
			return ApprovalView{}, fmt.Errorf("%w: the edited inputs are not a JSON object", ErrBadApproval)
		}
	}
	done, err := w.eng.Answer(ctx, id, answer, p, edited)
	if err != nil {
		return ApprovalView{}, err
	}
	if !done {
		return ApprovalView{}, ErrApprovalAnswered
	}
	v.Answer, v.AnsweredBy, v.AnsweredAt = answer, p, time.Now().UTC()
	return v, nil
}
