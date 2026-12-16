package application

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"

	"gorm.io/gorm"

	"github.com/mudler/LocalAI/core/services/addons"
	"github.com/mudler/LocalAI/core/services/addons/gateway"
	addontools "github.com/mudler/LocalAI/core/services/addons/tools"
	"github.com/mudler/LocalAI/core/services/studio"
	"github.com/mudler/LocalAI/core/services/studio/workflows/node"
	"github.com/mudler/LocalAI/pkg/addons/contract"
)

// callAddonForWorkflow runs a tool of an add-on as the owner of a workflow,
// outside any chat, and gives the result of the tool. A result that is not
// JSON comes back as a JSON text.
func (a *Application) callAddonForWorkflow(ctx context.Context, owner, addonID, tool string, args json.RawMessage, key string) (json.RawMessage, error) {
	b, ok := a.StudioAddonTools().(*studioAddons)
	if !ok {
		return nil, fmt.Errorf("%w: add-ons are not available", node.ErrUnavailable)
	}
	return callWorkflowAddon(ctx, b, a.AuthDB(), owner, addonID, tool, args, key)
}

// callWorkflowAddon is the call of a workflow step. A refused call and a held
// change fail the step: nothing was done. An error wraps node.ErrUnavailable
// when nothing was sent and a retry is safe, and node.ErrUnclear when the
// add-on may have acted.
func callWorkflowAddon(ctx context.Context, b *studioAddons, db *gorm.DB, owner, addonID, tool string, args json.RawMessage, key string) (json.RawMessage, error) {
	actor, err := b.actor(owner)
	if err != nil {
		return nil, err
	}
	if !b.mayUse(ctx, db, owner, addonID) {
		return nil, fmt.Errorf("you may not use the add-on %q: %w", addonID, gateway.ErrForbidden)
	}
	if key != "" {
		// The key of the step is the same on every attempt: an add-on whose
		// tool is idempotent acts once for it.
		ctx = contract.WithIdempotencyKey(ctx, key)
	}
	name := studio.ProviderToolName(addonID, tool)
	action, err := b.adapter.IsAction(ctx, actor, name)
	if err != nil {
		// Nothing was sent yet.
		if errors.Is(err, gateway.ErrForbidden) {
			return nil, err
		}
		return nil, fmt.Errorf("%w: %w", node.ErrUnavailable, err)
	}
	var res addontools.ToolResult
	if action {
		// An action works for one conversation. A step has none, so its key
		// stands in: stable over the attempts of one step of one run.
		sum := sha256.Sum256([]byte(owner + "\x00" + key))
		res, err = b.adapter.ExecuteChat(ctx, actor, addontools.NewChatCall(owner, "wf-"+hex.EncodeToString(sum[:16])), name, args)
	} else {
		res, err = b.adapter.Execute(ctx, actor, name, args)
	}
	if err != nil {
		return nil, workflowCallError(err)
	}
	switch res.Kind {
	case addontools.ResultError:
		why := res.Message
		if why == "" {
			why = res.Code
		}
		err := fmt.Errorf("the add-on %q refused the call: %s", addonID, why)
		if res.Code == addontools.CodeNotRunning || res.Code == addontools.CodeRateLimited {
			err = fmt.Errorf("%w: %v", node.ErrUnavailable, err)
		}
		return nil, err
	case addontools.ResultProposal:
		return nil, fmt.Errorf("the change of the add-on %q waits for a person to confirm it on the Add-ons page. Nothing has been changed", addonID)
	}
	out := res.Result
	switch {
	case res.Kind == addontools.ResultApplied:
		out = res.Payload
	case res.Kind == addontools.ResultArtifact && len(out) == 0:
		return json.Marshal(map[string]any{"artifacts": res.Artifacts})
	}
	if len(out) == 0 {
		return json.RawMessage(`{}`), nil
	}
	if json.Valid(out) {
		return out, nil
	}
	return json.Marshal(string(out))
}

// workflowCallError classes the error of a call for the retries of a step.
func workflowCallError(err error) error {
	var unknown *gateway.OutcomeUnknown
	switch {
	case errors.As(err, &unknown):
	case errors.Is(err, gateway.ErrNotSent), errors.Is(err, addontools.ErrUnknownTool):
		// The tool was in the catalog, so its add-on is not running now.
		return fmt.Errorf("%w: %w", node.ErrUnavailable, err)
	case errors.Is(err, gateway.ErrUnavailable), errors.Is(err, addons.ErrNotOwner):
		// The owner can fail so after it did the work.
	case errors.Is(err, gateway.ErrForbidden), errors.Is(err, contract.ErrRefused), errors.Is(err, gateway.ErrStale),
		errors.Is(err, addontools.ErrInvalidArguments), errors.Is(err, addontools.ErrForbiddenArgument), errors.Is(err, addontools.ErrResultTooLarge):
		return err
	}
	return fmt.Errorf("%w: %w", node.ErrUnclear, err)
}
