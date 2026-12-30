// SPDX-License-Identifier: MIT

package localaitools

import (
	"context"
	"encoding/json"
	"slices"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// Match the read-only flavour for administration and multi-action tools.
// Inference is admitted as work even if it does not generate a file.
func needsAdmission(name, action string) bool {
	switch name {
	case ToolRunReplication, ToolListModels:
		return false
	case ToolProjects:
		return !slices.Contains(projectsReads, action)
	case ToolVoiceProfile:
		return action != ActionList
	case ToolPlugins:
		return pluginsMutatingActions[action]
	default:
		return ToolGroupOf(name) == GroupClient || slices.Contains(mutatingToolNames, name)
	}
}

func mutationAdmission(admit func() error) mcp.Middleware {
	return func(next mcp.MethodHandler) mcp.MethodHandler {
		return func(ctx context.Context, method string, req mcp.Request) (mcp.Result, error) {
			if method == "tools/call" {
				// Avoid a second JSON decode on the normal (healthy) path.
				if err := admit(); err != nil {
					var name string
					var data []byte
					switch p := req.GetParams().(type) {
					case *mcp.CallToolParamsRaw:
						name, data = p.Name, p.Arguments
					case *mcp.CallToolParams:
						name = p.Name
						data, _ = json.Marshal(p.Arguments)
					default:
						return errorResult(err), nil
					}
					var in struct {
						Action string `json:"action"`
					}
					if len(data) > 0 && json.Unmarshal(data, &in) != nil || needsAdmission(name, in.Action) {
						return errorResult(err), nil
					}
				}
			}
			return next(ctx, method, req)
		}
	}
}
