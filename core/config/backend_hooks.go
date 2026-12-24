package config

// BackendDefaultsHook is called during Prepare() and can modify cfg.
// Only fills in values that are not already set by the user.
type BackendDefaultsHook func(cfg *ModelConfig, modelPath string)

var backendHooks = map[string][]BackendDefaultsHook{}

// RegisterBackendHook registers a hook for a backend name.
// Special keys:
//   - "*"  = global catch-all, runs for EVERY backend (before specific hooks)
//   - ""   = runs only when cfg.Backend is empty (auto-detect case)
//   - "vllm", "llama-cpp" etc. = runs only for that specific backend
//
// Multiple hooks per key are supported; they run in registration order.
func RegisterBackendHook(backend string, hook BackendDefaultsHook) {
	backendHooks[backend] = append(backendHooks[backend], hook)
}

// hooksForBackend returns the defaults hooks registered for a backend name.
// Exact match wins, then the dotted spelling is normalized, then a pinned
// gallery variant (hardware prefix and/or release-channel suffix) falls back
// to the meta name the hook was registered under. An operator may pin
// "cuda12-llama-cpp" or "cuda12-vllm" in a model config; those builds run the
// same engine as "llama-cpp" and "vllm", so they need the same defaults.
func hooksForBackend(backend string) []BackendDefaultsHook {
	if hooks, ok := backendHooks[backend]; ok {
		return hooks
	}
	name := NormalizeBackendName(backend)
	if name != backend {
		if hooks, ok := backendHooks[name]; ok {
			return hooks
		}
	}
	if base := stripBackendVariant(name); base != name {
		return backendHooks[base]
	}
	return nil
}

// runBackendHooks executes hooks in order:
//  1. "*" (global) hooks for every backend
//  2. Backend-specific hooks for cfg.Backend (includes "" when backend is empty)
func runBackendHooks(cfg *ModelConfig, modelPath string) {
	for _, h := range backendHooks["*"] {
		h(cfg, modelPath)
	}
	for _, h := range hooksForBackend(cfg.Backend) {
		h(cfg, modelPath)
	}
}
