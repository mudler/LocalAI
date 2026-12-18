package delegations

import (
	"cmp"
	"encoding/json"
	"slices"
	"strings"
)

// ToolRef is a tool of an agent as a switched-off entry is matched against it.
type ToolRef struct {
	// Name is the name the model calls it by now.
	Name string
	// ID is who serves it and what they call it, which stays when Name changes.
	ID string
	// Aliases are other names an entry with no ID may have stored it under.
	Aliases []string
}

// ExcludedTool is a tool that the person switched off.
type ExcludedTool struct {
	// Name is the name it had. It is empty once the person allowed another
	// tool of that name.
	Name string `json:"name,omitempty"`
	// ID is ToolRef.ID, or empty when it is not known.
	ID string `json:"id,omitempty"`
}

// UnmarshalJSON also reads an entry stored as the name alone.
func (e *ExcludedTool) UnmarshalJSON(b []byte) error {
	var name string
	if json.Unmarshal(b, &name) == nil {
		*e = ExcludedTool{Name: name}
		return nil
	}
	type entry ExcludedTool
	return json.Unmarshal(b, (*entry)(e))
}

// Matches says whether the entry switches the tool off. present holds the IDs
// of the tools of the agent now. The same ID always matches. A tool that only
// has the name, or that another connector serves under the same name of its
// own, matches when the switched-off one cannot be told apart from it: the
// entry has no ID, or no tool of the agent has that ID now.
func (e ExcludedTool) Matches(t ToolRef, present map[string]bool) bool {
	if e.ID == "" {
		return e.Name != "" && (e.Name == t.Name || slices.Contains(t.Aliases, e.Name))
	}
	if e.ID == t.ID {
		return true
	}
	// A connector or a server that was added again has a new ID, and may
	// give its tools other names: what it serves as the same tool stays off.
	return e.Name != "" && !present[e.ID] && (e.Name == t.Name || sameTool(e.ID, t.ID))
}

// sameTool says whether two IDs name the same tool of a connector, or of an
// MCP server, whichever one serves it.
func sameTool(a, b string) bool {
	for _, kind := range []string{"connector:", "mcp:"} {
		x, inA := strings.CutPrefix(a, kind)
		y, inB := strings.CutPrefix(b, kind)
		if inA && inB {
			_, x, _ = strings.Cut(x, "/")
			_, y, _ = strings.Cut(y, "/")
			return x != "" && x == y
		}
	}
	return false
}

// Excludes says whether any entry of list switches the tool off.
func Excludes(list []ExcludedTool, t ToolRef, present map[string]bool) bool {
	return slices.ContainsFunc(list, func(e ExcludedTool) bool { return e.Matches(t, present) })
}

// sortExcluded orders the entries and drops the empty and the double ones.
func sortExcluded(list []ExcludedTool) []ExcludedTool {
	out := slices.Clone(list)
	slices.SortFunc(out, func(a, b ExcludedTool) int { return cmp.Or(cmp.Compare(a.Name, b.Name), cmp.Compare(a.ID, b.ID)) })
	out = slices.DeleteFunc(slices.Compact(out), func(e ExcludedTool) bool { return e == ExcludedTool{} })
	if len(out) == 0 {
		return nil
	}
	return out
}
