// SPDX-License-Identifier: MIT
package contract

import "encoding/json"

// ToolProgressTool is an optional UI-only read. The host asks for the status
// of an operation it dispatched, as the same actor. No tool arguments, resource
// identity, result data or model context travel on the progress channel.
const ToolProgressTool = "tool-progress"

type ToolProgress struct {
	Message string `json:"message"`
	Percent *int   `json:"percent,omitempty"` // nil when progress cannot be measured
}

func (p ToolProgress) Valid() bool {
	return ValidPlainText(p.Message, 200) && (p.Percent == nil || *p.Percent >= 0 && *p.Percent <= 100)
}

// ProgressDefinition is the declaration providers opt into. The invocation
// is the host-generated OperationID of the original request, not the read.
func ProgressDefinition() ToolDefinition {
	return ToolDefinition{Name: ToolProgressTool, Kind: ToolKindRead, UIOnly: true, Progress: true,
		Description: "Read display progress for one tool invocation.",
		InputSchema: json.RawMessage(`{"type":"object","properties":{"invocation":{"type":"string","maxLength":64}},"required":["invocation"],"additionalProperties":false}`)}
}

// IsProgressDefinition requires the explicit opt-in, not just a matching name.
func IsProgressDefinition(d ToolDefinition) bool {
	if !d.Progress || !d.UIOnly || d.Kind != ToolKindRead || d.Name != ToolProgressTool {
		return false
	}
	var schema struct {
		Properties map[string]struct{ Type string }
		Required   []string
	}
	return ValidateDefinitionSchema(d) == nil && json.Unmarshal(d.InputSchema, &schema) == nil && len(schema.Properties) == 1 && schema.Properties["invocation"].Type == "string" && len(schema.Required) == 1 && schema.Required[0] == "invocation"
}
