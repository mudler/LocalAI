package auth

import "context"

type noServerToolsKey struct{}

// WithoutServerTools returns a context that makes the chat route answer as a
// plain model call: it runs no tool on the server (no MCP server, also with
// mcp.auto, no MCP prompt or resource, no assistant tool, no add-on tool).
// It is for code in this process that calls the route for someone who must
// not reach those tools, such as an add-on running a person's model. It can
// only take tools away, so a request cannot gain anything from it.
func WithoutServerTools(ctx context.Context) context.Context {
	return context.WithValue(ctx, noServerToolsKey{}, true)
}

// ServerToolsOff reports whether ctx came from WithoutServerTools.
func ServerToolsOff(ctx context.Context) bool {
	off, _ := ctx.Value(noServerToolsKey{}).(bool)
	return off
}
