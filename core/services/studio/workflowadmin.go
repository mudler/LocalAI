package studio

import (
	"context"
	"errors"

	"github.com/mudler/LocalAI/core/services/studio/triggers"
	"github.com/mudler/LocalAI/core/services/studio/workflows"
	"github.com/mudler/LocalAI/core/services/studio/workflows/store"
)

// The administrator's oversight of the workflows of every user: list, read
// the metadata of the runs, switch off and delete. State mode: stateless;
// everything goes through the shared store.

// WorkflowOfTrigger finds the workflow of user that the trigger starts.
func (w *Workflows) WorkflowOfTrigger(ctx context.Context, user, triggerID string) (workflows.Workflow, bool, error) {
	return w.workflowOf(ctx, triggers.Trigger{ID: triggerID, Owner: principal(user)})
}

// AdminWorkflows lists the workflows of every user.
func (w *Workflows) AdminWorkflows(ctx context.Context) ([]workflows.Workflow, error) {
	return w.o.Store.AllWorkflows(ctx)
}

func (w *Workflows) adminWorkflow(ctx context.Context, id string) (workflows.Workflow, error) {
	wf, err := w.o.Store.GetWorkflow(ctx, id)
	if errors.Is(err, store.ErrNotFound) {
		return wf, ErrWorkflowNotFound
	}
	return wf, err
}

// AdminWorkflowRuns lists the latest runs of a workflow of any user.
func (w *Workflows) AdminWorkflowRuns(ctx context.Context, id string, limit int) ([]workflows.Run, error) {
	if _, err := w.adminWorkflow(ctx, id); err != nil {
		return nil, err
	}
	return w.o.Store.ListRuns(ctx, id, limit)
}

// AdminDisableWorkflow switches a workflow of any user off.
func (w *Workflows) AdminDisableWorkflow(ctx context.Context, id string) (workflows.Workflow, error) {
	wf, err := w.adminWorkflow(ctx, id)
	if err != nil {
		return wf, err
	}
	if err := w.EnableWorkflow(ctx, wf.Owner, id, false); err != nil {
		return wf, err
	}
	wf.Enabled = false
	return wf, nil
}

// AdminDeleteWorkflow deletes a workflow of any user with its runs and with
// the trigger that starts it: left alone, that trigger would go on running as
// a chat of its own.
func (w *Workflows) AdminDeleteWorkflow(ctx context.Context, id string) error {
	wf, err := w.adminWorkflow(ctx, id)
	if err != nil {
		return err
	}
	if t := w.svc.triggers; t != nil && wf.Start.TriggerID != "" {
		if err := t.deleteTrigger(ctx, wf.Owner, wf.Start.TriggerID); err != nil && !errors.Is(err, triggers.ErrNotFound) {
			return err
		}
	}
	return w.DeleteWorkflow(ctx, wf.Owner, id)
}
