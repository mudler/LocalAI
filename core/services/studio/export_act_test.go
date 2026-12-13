package studio

import (
	"context"
	"encoding/json"

	"github.com/mudler/LocalAI/core/services/studio/acts"
	"github.com/mudler/LocalAI/core/services/studio/builtins"
	"github.com/mudler/LocalAI/core/services/studio/session"
)

// GateAttendedActForTest wraps run with the check of a chat that a person
// watches, as a tool of the chat gets it.
func (s *Service) GateAttendedActForTest(ctx context.Context, user, conv string, req builtins.ActTool, run func(context.Context, json.RawMessage) (string, error)) func(context.Context, json.RawMessage) (string, error) {
	rec, err := s.getChatRaw(ctx, principal(user), conv)
	if err != nil {
		panic(err)
	}
	return s.gateAttendedAct(rec, req, run)
}

// GateUnattendedActForTest wraps a tool of a run nobody watches, whose chat is
// conv, with a policy that holds nothing.
func (s *Service) GateUnattendedActForTest(ctx context.Context, user, conv string, req builtins.ActTool, run func(context.Context, json.RawMessage) (string, error)) func(context.Context, json.RawMessage) (string, error) {
	rec, err := s.getChatRaw(ctx, principal(user), conv)
	if err != nil {
		panic(err)
	}
	rec.Origin = session.OriginTrigger
	return s.gateActNoHold(rec, builtins.ActPolicy{}, session.Tool{Name: req.Name, Run: run}, req).Run
}

// SettleActCardsForTest runs what the end of a turn does to the chat's action
// requests.
func (s *Service) SettleActCardsForTest(ctx context.Context, user, conv string) {
	s.settleActCards(ctx, principal(user), conv)
}

// SetProposeRunForTest replaces what starts a run again for an action request
// with fn, which gets the idempotency key of the request.
func (s *Service) SetProposeRunForTest(fn func(key string) error) {
	s.proposeRun = func(_ context.Context, _ string, r acts.Request) error { return fn(r.ProposalKey()) }
}

// ClearProposeRunForTest puts back what starts a run again by itself.
func (s *Service) ClearProposeRunForTest() { s.proposeRun = nil }
