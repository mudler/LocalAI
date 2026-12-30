package distributedhdr

import "context"

type promptCacheHintKey struct{}

// PromptCacheHint says whose disk prompt cache entries a request can use. The
// distributed router asks the node it picked to fetch them from the cluster
// copy. A request that may not use the cluster copy carries no hint.
type PromptCacheHint struct {
	// NSID is the namespace id that names the entries of the request.
	NSID string
	// PromptTokens is an estimate of the prompt length; 0 is unknown.
	PromptTokens int64
}

// WithPromptCacheHint attaches h to ctx. Set at inference entry, where the
// namespace and the rendered prompt are known.
func WithPromptCacheHint(ctx context.Context, h PromptCacheHint) context.Context {
	return context.WithValue(ctx, promptCacheHintKey{}, h)
}

// PromptCacheHintFrom returns the hint of ctx, and false when it has none.
func PromptCacheHintFrom(ctx context.Context) (PromptCacheHint, bool) {
	h, ok := ctx.Value(promptCacheHintKey{}).(PromptCacheHint)
	return h, ok
}
