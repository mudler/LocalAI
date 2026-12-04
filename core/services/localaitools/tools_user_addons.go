package localaitools

import (
	"context"
	"strings"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// Per-user add-on access: which add-ons each user may use.
func registerUserAddonTools(s *mcp.Server, client LocalAIClient, opts Options) {
	mcp.AddTool(s, &mcp.Tool{
		Name:        ToolListUserAddons,
		Description: "List the users with the add-ons each may use (allowed_addons: enabled false means all add-ons, enabled true means only addons, none when empty), and the installed add-ons. Administrators always have every add-on.",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, _ struct{}) (*mcp.CallToolResult, any, error) {
		out, err := client.ListUserAddons(ctx)
		if err != nil {
			return errorResult(err), nil, nil
		}
		return jsonResult(out), nil, nil
	})

	if opts.DisableMutating {
		return
	}

	mcp.AddTool(s, &mcp.Tool{
		Name:        ToolSetUserAddons,
		Description: "Replace which add-ons one user may use. enabled false: all add-ons, new ones too. enabled true: only the ids in addons, none when empty. Requires user confirmation per safety rule 1.",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, args SetUserAddonsRequest) (*mcp.CallToolResult, any, error) {
		if strings.TrimSpace(args.UserID) == "" {
			return errorResultf("user_id is required"), nil, nil
		}
		if args.Enabled == nil {
			return errorResultf("enabled is required"), nil, nil
		}
		out, err := client.SetUserAddons(ctx, args)
		if err != nil {
			return errorResult(err), nil, nil
		}
		return jsonResult(out), nil, nil
	})
}
