package localaitools

import (
	"context"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/mudler/LocalAI/core/services/galleryop"
)

func registerPreviousVersionTools(s *mcp.Server, client LocalAIClient, opts Options) {
	mcp.AddTool(s, &mcp.Tool{
		Name:        ToolListPreviousVersions,
		Description: "List the previous version kept of each backend and model: whether the server can go back to it (available, reason), its size, and on a cluster what each node keeps.",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, _ struct{}) (*mcp.CallToolResult, any, error) {
		list, err := client.ListPreviousVersions(ctx)
		if err != nil {
			return errorResult(err), nil, nil
		}
		return jsonResult(list), nil, nil
	})

	if opts.DisableMutating {
		return
	}

	mcp.AddTool(s, &mcp.Tool{
		Name:        ToolRollBack,
		Description: "Go back to the kept previous version of a backend or model (roll_back), delete the kept version (delete), or let automatic updates move it again after a roll back (release_hold). Requires user confirmation per safety rule 1.",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, args RollBackRequest) (*mcp.CallToolResult, any, error) {
		if args.Name == "" {
			return errorResultf("name is required"), nil, nil
		}
		if args.Kind != galleryop.ChangeBackend && args.Kind != galleryop.ChangeModel {
			return errorResultf("kind must be backend or model"), nil, nil
		}
		out := map[string]any{"kind": args.Kind, "name": args.Name}
		var err error
		switch args.Action {
		case RollBackActionRollBack:
			out["job_id"], err = client.RollBack(ctx, args.Kind, args.Name)
		case RollBackActionDelete:
			err = client.DeletePreviousVersion(ctx, args.Kind, args.Name)
			out["deleted"] = true
		case RollBackActionReleaseHold:
			if args.Kind == galleryop.ChangeModel {
				_, err = client.SetModelHold(ctx, args.Name, false)
			} else {
				err = client.ReleaseBackendHold(ctx, args.Name)
			}
			out["held"] = false
		default:
			return errorResultf("action must be one of roll_back, delete, release_hold"), nil, nil
		}
		if err != nil {
			return errorResult(err), nil, nil
		}
		return jsonResult(out), nil, nil
	})
}
