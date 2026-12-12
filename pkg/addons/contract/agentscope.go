// SPDX-License-Identifier: MIT
package contract

import (
	"context"
	"errors"
	"slices"
)

// AgentScopeFeatureLevel is the feature level of the resource limit of an
// agent: capabilities.resources.agentDefault, Request.AgentLimit,
// DelegationAgentRef.Limit, the resources.register and resources.release
// operations, and NotifyRequest.ResourceID. Only agentDefault is a manifest
// field. An add-on declares the level to receive the others, because the
// strict reader of an older SDK refuses a request with an unknown field.
const AgentScopeFeatureLevel uint64 = 33

// AgentDefaultAll is the value of capabilities.resources.agentDefault that
// gives a saved agent with no resource list every resource of the add-on.
const AgentDefaultAll = "all"

// MaxAgentLimitEntries bounds the entries of an AgentLimit. The limit rides in
// every call and in the signed request a frontend forwards to the owner, so
// it is bounded; 100 entries is about 8 KB, far below the envelope limit. It is
// the same number as the bound of a saved list (resourcesets.MaxEntriesPerAddon),
// so a list that can be saved can be sent.
const MaxAgentLimitEntries = 100

// ErrAgentLimitInvalid means a resource limit of an agent cannot be sent as it
// is (see ValidAgentLimit). A caller refuses the call with it. It never sends
// the call without the limit, because no limit means every resource.
var ErrAgentLimitInvalid = errors.New("the list of resources of the agent is not valid; edit the agent and save it again")

// The modes of an AgentLimitEntry.
const (
	AgentLimitRead  = "read"
	AgentLimitWrite = "write"
)

// AgentLimit is the resources of one add-on that the agent of a call may
// use. The host sets it alone. A nil limit means the call has no limit.
type AgentLimit struct {
	Resources []AgentLimitEntry `json:"resources"`
}

// AgentLimitEntry is one resource of an AgentLimit.
type AgentLimitEntry struct {
	ResourceID string `json:"resourceId"`
	// Mode is "read" or "write".
	Mode string `json:"mode"`
}

// Allows reports whether the limit lets the agent use the resource. A write
// needs the mode "write". A nil limit allows everything.
func (l *AgentLimit) Allows(resourceID string, write bool) bool {
	if l == nil {
		return true
	}
	for _, e := range l.Resources {
		if e.ResourceID == resourceID {
			return !write || e.Mode == AgentLimitWrite
		}
	}
	return false
}

// ValidAgentLimit reports whether l can be sent. A nil limit is valid.
func ValidAgentLimit(l *AgentLimit) bool {
	if l == nil {
		return true
	}
	if len(l.Resources) > MaxAgentLimitEntries {
		return false
	}
	seen := make(map[string]bool, len(l.Resources))
	for _, e := range l.Resources {
		if !namespace.MatchString(e.ResourceID) || seen[e.ResourceID] {
			return false
		}
		if e.Mode != AgentLimitRead && e.Mode != AgentLimitWrite {
			return false
		}
		seen[e.ResourceID] = true
	}
	return true
}

// Clone returns a copy that shares nothing with l.
func (l *AgentLimit) Clone() *AgentLimit {
	if l == nil {
		return nil
	}
	return &AgentLimit{Resources: slices.Clone(l.Resources)}
}

type agentLimitKey struct{}

// WithAgentLimit returns a context that carries the limit of the agent of a
// call to the host's client of the add-on, which puts it in the request. A nil
// limit means no limit.
func WithAgentLimit(ctx context.Context, l *AgentLimit) context.Context {
	return context.WithValue(ctx, agentLimitKey{}, l)
}

// AgentLimitFrom returns the limit in ctx. The second result is false when
// the context carries none.
func AgentLimitFrom(ctx context.Context) (*AgentLimit, bool) {
	l, ok := ctx.Value(agentLimitKey{}).(*AgentLimit)
	return l, ok
}
