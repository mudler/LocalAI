package localaitools

import (
	"context"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

func registerStorageTools(s *mcp.Server, client LocalAIClient, opts Options) {
	mcp.AddTool(s, &mcp.Tool{
		Name: ToolStorageStatus,
		Description: "Storage reclaim: for models, outputs and staging, whether reclaim is enabled, the bytes used, the limits, the free and total disk and the last deletions. " +
			"action=status (default) reads the state. action=plan with a category is a dry run: the items that reclaim would delete, least recently used first, the protected items it skips and whether that is enough; it deletes nothing. Read-only.",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, args struct {
		Action   string `json:"action,omitempty" jsonschema:"status (default) or plan."`
		Category string `json:"category,omitempty" jsonschema:"models, outputs or staging. Required for plan."`
		Incoming int64  `json:"incoming_bytes,omitempty" jsonschema:"plan: also make room for a download of this size."`
	}) (*mcp.CallToolResult, any, error) {
		switch args.Action {
		case "", "status":
			st, err := client.StorageStatus(ctx)
			if err != nil {
				return errorResult(err), nil, nil
			}
			return jsonResult(st), nil, nil
		case "plan":
			if args.Category == "" {
				return errorResultf("category is required for plan"), nil, nil
			}
			plan, err := client.StorageReclaim(ctx, args.Category, true, args.Incoming)
			if err != nil {
				return errorResult(err), nil, nil
			}
			return jsonResult(plan), nil, nil
		default:
			return errorResultf("action must be status or plan"), nil, nil
		}
	})

	if opts.DisableMutating {
		return
	}

	mcp.AddTool(s, &mcp.Tool{
		Name:        ToolReclaimStorage,
		Description: "Delete the least recently used items of one storage category (models, outputs or staging) until its limits are met. Only an enabled category is touched, and items in use are never deleted. If the limits cannot be met, nothing is deleted and the call returns an error. Call storage_status with action plan first and show the user what would go. Requires user confirmation per safety rule 1.",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, args StorageReclaimRequest) (*mcp.CallToolResult, any, error) {
		if args.Category == "" {
			return errorResultf("category is required"), nil, nil
		}
		res, err := client.StorageReclaim(ctx, args.Category, false, 0)
		if err != nil {
			return errorResult(err), nil, nil
		}
		return jsonResult(res), nil, nil
	})
}
