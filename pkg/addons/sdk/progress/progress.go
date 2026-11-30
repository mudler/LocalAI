// SPDX-License-Identifier: MIT
// Package progress serves optional, display-only progress snapshots for tools.
package progress

import (
	"sync"

	"github.com/mudler/LocalAI/pkg/addons/contract"
	"github.com/mudler/LocalAI/pkg/addons/sdk/protocol"
)

type key struct {
	actor      contract.Actor
	invocation string
}

// Store holds only active readings. Its zero value is ready to use. Declare
// contract.ProgressDefinition() and route that read tool to Read.
type Store struct {
	mu     sync.Mutex
	active map[key]contract.ToolProgress
}

// Begin binds updates to the authenticated invocation. Defer finish() at the
// invocation boundary. report(nil) clears mid-call; reports after finish are
// ignored. The caller retains ownership of its progress values.
func (s *Store) Begin(env contract.Envelope) (report func(*contract.ToolProgress), finish func()) {
	k := key{env.Authority.Actor, env.Request.OperationID}
	closed := false
	report = func(p *contract.ToolProgress) {
		s.mu.Lock()
		defer s.mu.Unlock()
		if closed {
			return
		}
		if p == nil || !p.Valid() {
			delete(s.active, k)
			return
		}
		v := *p
		if v.Percent != nil {
			n := *v.Percent
			v.Percent = &n
		}
		if s.active == nil {
			s.active = make(map[key]contract.ToolProgress)
		}
		s.active[k] = v
	}
	return report, func() {
		s.mu.Lock()
		defer s.mu.Unlock()
		if !closed {
			closed = true
			delete(s.active, k)
		}
	}
}

// Read returns {"progress":null} for a cleared, absent or foreign invocation.
func (s *Store) Read(env contract.Envelope) (contract.Result, error) {
	var args struct {
		Invocation string `json:"invocation"`
		Tool       string `json:"tool"`
	}
	if protocol.DecodeArgs(env.Request.Arguments, &args) != nil || args.Tool != contract.ToolProgressTool || !contract.ValidName(args.Invocation) {
		return contract.Result{}, protocol.ErrBadRequest
	}
	var current *contract.ToolProgress
	s.mu.Lock()
	if p, ok := s.active[key{env.Authority.Actor, args.Invocation}]; ok {
		current = &p
	}
	s.mu.Unlock()
	return contract.Result{Payload: protocol.Payload(map[string]any{"progress": current})}, nil
}
