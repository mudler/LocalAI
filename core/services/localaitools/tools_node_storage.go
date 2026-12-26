// SPDX-License-Identifier: MIT
package localaitools

import (
	"context"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

func registerNodeStorageTools(s *mcp.Server, client LocalAIClient, opts Options) {
	mcp.AddTool(s, &mcp.Tool{
		Name: ToolNodeStorageStatus,
		Description: "Distributed mode: the storage reclaim of one worker node. action=status (default) reads the disk prompt cache of the node (state, free space, low mark, last reclaim), the settings in force and their source (default, flag, override), whether reclaim is available and why not, disk usage, staged models with size, last use and why they are kept, and recent deletions. " +
			"action=plan with a category (models or staging) is a dry run and deletes nothing. A worker of an older version answers supported=false. Read-only.",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, args struct {
		NodeID   string `json:"node_id" jsonschema:"The node ID."`
		Action   string `json:"action,omitempty" jsonschema:"status (default) or plan."`
		Category string `json:"category,omitempty" jsonschema:"models or staging. Required for plan."`
	}) (*mcp.CallToolResult, any, error) {
		if args.NodeID == "" {
			return errorResultf("node_id is required"), nil, nil
		}
		switch args.Action {
		case "", "status":
			st, err := client.NodeStorageStatus(ctx, args.NodeID)
			if err != nil {
				return errorResult(err), nil, nil
			}
			return jsonResult(st), nil, nil
		case "plan":
			if args.Category == "" {
				return errorResultf("category is required for plan"), nil, nil
			}
			plan, err := client.ReclaimNodeStorage(ctx, args.NodeID, args.Category, true)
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
		Name: ToolSetNodeStorageLimits,
		Description: "Distributed mode: override, for one worker node, whether storage reclaim is enabled and its limits for staged models and staged output files, and the low free space mark of its disk prompt cache, without restarting the worker. An override beats the flags of the worker. " +
			"The fields given are merged into the override: send only what changes. An omitted category or field keeps its value; a field set to null is removed, so the flag applies again; a category with no field and an unknown field are refused. " +
			"With reset=true the override is cleared (of one category, or of all) and the flags apply again. Requires user confirmation per safety rule 1.",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, args SetNodeStorageLimitsRequest) (*mcp.CallToolResult, any, error) {
		if args.NodeID == "" {
			return errorResultf("node_id is required"), nil, nil
		}
		if !args.Reset && args.Models == nil && args.Staging == nil && args.PromptCache == nil {
			return errorResultf("give models, staging or prompt_cache settings, or reset=true"), nil, nil
		}
		if args.Reset && (args.Models != nil || args.Staging != nil || args.PromptCache != nil) {
			return errorResultf("give either settings or reset=true, not both"), nil, nil
		}
		res, err := client.SetNodeStorageLimits(ctx, args)
		if err != nil {
			return errorResult(err), nil, nil
		}
		return jsonResult(res), nil, nil
	})

	mcp.AddTool(s, &mcp.Tool{
		Name:        ToolReclaimNodeStorage,
		Description: "Distributed mode: delete the least recently used staged models or staged output files of one worker node until its limits are met. Items in use are never deleted; if the limits cannot be met, nothing is deleted and the call returns an error. Call node_storage_status with action plan first and show the user what would go. Requires user confirmation per safety rule 1.",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, args ReclaimNodeStorageRequest) (*mcp.CallToolResult, any, error) {
		if args.NodeID == "" || args.Category == "" {
			return errorResultf("node_id and category are required"), nil, nil
		}
		res, err := client.ReclaimNodeStorage(ctx, args.NodeID, args.Category, false)
		if err != nil {
			return errorResult(err), nil, nil
		}
		return jsonResult(res), nil, nil
	})
}
