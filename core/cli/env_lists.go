package cli

import (
	"fmt"
	"strings"
)

// trimList drops the spaces around the entries of a comma-separated value and
// the entries that are then empty. A list with nothing but blanks is returned
// unchanged: an API key list that is set must not turn into "no keys", which
// would turn authentication off.
func trimList(values []string) []string {
	var out []string
	for _, v := range values {
		if v = strings.TrimSpace(v); v != "" {
			out = append(out, v)
		}
	}
	if len(out) == 0 {
		return values
	}
	return out
}

// parseExternalGRPCBackends reads "name:uri" entries into a name to URI map.
// The name ends at the first colon, so the URI may hold colons of its own.
func parseExternalGRPCBackends(values []string) (map[string]string, error) {
	backends := map[string]string{}
	for _, v := range values {
		if strings.TrimSpace(v) == "" {
			continue
		}
		name, uri, _ := strings.Cut(v, ":")
		name, uri = strings.TrimSpace(name), strings.TrimSpace(uri)
		if name == "" || uri == "" {
			return nil, fmt.Errorf("invalid external gRPC backend %q: expected name:uri", v)
		}
		backends[name] = uri
	}
	return backends, nil
}
