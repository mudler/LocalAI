package config

import "sync"

// APIKeySource is where a set of API keys comes from.
type APIKeySource int

const (
	// APIKeysFromFile are the keys of api_keys.json in the configuration
	// directory, a file of this frontend.
	APIKeysFromFile APIKeySource = iota + 1
	// APIKeysFromRuntime are the keys of Settings → API Keys: in
	// runtime_settings.json, or in the cluster settings in distributed mode.
	APIKeysFromRuntime
)

type apiKeySourcesState struct {
	mu            sync.Mutex
	env           []string
	file, runtime []string
}

// SetAPIKeys replaces the keys of one source and recomputes ApiKeys from
// the environment's keys and the current keys of every source. Each source
// is kept on its own, so a change of one never restores a key that another
// source removed, nor drops the keys of the others. The environment's keys
// are the ones ApiKeys held at the first call, before any source.
func (o *ApplicationConfig) SetAPIKeys(src APIKeySource, keys []string) {
	chatSelectionInit.Lock()
	if o.apiKeys == nil {
		o.apiKeys = &apiKeySourcesState{env: append([]string(nil), o.ApiKeys...)}
	}
	s := o.apiKeys
	chatSelectionInit.Unlock()

	s.mu.Lock()
	defer s.mu.Unlock()
	keys = append([]string(nil), keys...)
	switch src {
	case APIKeysFromFile:
		s.file = keys
	case APIKeysFromRuntime:
		s.runtime = keys
	}
	o.ApiKeys = MergeAPIKeys(MergeAPIKeys(s.env, s.file), s.runtime)
}

// FixedAPIKeys returns the keys that Settings cannot change: those of the
// environment and of api_keys.json. A save of the API keys strips them, so
// that the list GET /api/settings shows (every key) does not copy them into
// the runtime settings, and from there into the cluster settings.
func (o *ApplicationConfig) FixedAPIKeys(env []string) []string {
	chatSelectionInit.Lock()
	s := o.apiKeys
	chatSelectionInit.Unlock()
	if s == nil {
		return append([]string(nil), env...)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return MergeAPIKeys(env, s.file)
}
