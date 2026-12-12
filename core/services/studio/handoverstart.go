package studio

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"

	"github.com/mudler/LocalAI/core/services/studio/agents"
	"github.com/mudler/LocalAI/core/services/studio/handover"
	"github.com/mudler/LocalAI/core/services/studio/session"
)

// ErrHandoverNotYours means a messaging chat asked for a saved agent in a turn
// that is not the owner's own.
var ErrHandoverNotYours = errors.New("saved agents can be started " + handoverWhere)

// handoverWhere is where a saved agent can be started from a messaging app. It
// is said to the model and to the person in the same words.
const handoverWhere = "only from a direct chat with an account the owner marked \"This is me\" in the connection settings"

var errHandoverNoPlace = errors.New("this chat has no conversation that a result could be written in, so the work was not handed over")

const (
	handoverCodeLen = 4
	// handoverCodeTries bounds the search for a free code.
	handoverCodeTries = 32
	// handoverSenderPage is how far back the parent chat is read for the name
	// of the sender who asked.
	handoverSenderPage = 50
)

// ownerTurn returns the grant of the running turn of a connector chat when
// every sender of the grant, and of every message the turn carries, is an
// account that the owner marked as their own, in a direct chat. A group or a
// shared thread keeps earlier words of other members in the context of the
// model, so a handover never starts there. It is false when anything about
// that is unknown, as for a turn that no message started.
func (s *Service) ownerTurn(ctx context.Context, rec session.ChatRecord) (turnGrant, bool) {
	h := s.handovers
	if h == nil {
		return turnGrant{}, false
	}
	g, ok := s.access.get(rec.ID)
	if !ok || len(g.Senders) == 0 || g.Binding != rec.OriginID {
		return turnGrant{}, false
	}
	b, err := h.o.Bindings.GetBinding(ctx, rec.OriginID)
	if err != nil || principal(b.Owner) != rec.Principal {
		return turnGrant{}, false
	}
	now := h.o.Clock()
	other := func(id string) bool { return !b.IsMe(id, now) }
	from := s.carriedNow(rec.Principal, rec.ID)
	if !g.Direct || from.unknown || len(from.senders) == 0 || slices.ContainsFunc(from.senders, other) || slices.ContainsFunc(g.Senders, other) {
		return turnGrant{}, false
	}
	return g, true
}

// carriedNow is who wrote the messages of the turn that runs in this process,
// empty when none runs.
func (s *Service) carriedNow(p, conv string) carried {
	s.mu.Lock()
	defer s.mu.Unlock()
	r := s.runs[key(p, conv)]
	if r == nil {
		return carried{}
	}
	return carried{senders: slices.Clone(r.from.senders), unknown: r.from.unknown}
}

// mayHandOver reports whether the turn of the chat may start a saved agent. A
// messaging chat holds the words of other people, so there only a turn of the
// owner's own accounts may.
func (s *Service) mayHandOver(ctx context.Context, rec session.ChatRecord) bool {
	if rec.Origin != session.OriginConnector {
		return true
	}
	_, ok := s.ownerTurn(ctx, rec)
	return ok
}

// handsOver reports whether a saved agent that the chat starts becomes a
// stored job: always in a messaging chat, and in a web chat when the parent
// does not wait for it. A job keeps the task, so an incognito chat never makes
// one.
func (s *Service) handsOver(ctx context.Context, rec session.ChatRecord, wait bool) bool {
	if s.handovers == nil || s.chatPrivacy(ctx, rec).Incognito() {
		return false
	}
	switch rec.Origin {
	case session.OriginConnector:
		return true
	case "":
		return !wait
	}
	return false
}

// webJob reports whether a job belongs to a web chat. It has no connection and
// no sender, so nothing of it may reach a platform and its worker holds no
// rights of a connection.
func webJob(j handover.Job) bool { return j.Route == (handover.Route{}) }

// subAgentTitle is the title of the chat of a sub-agent that a saved agent
// runs, and of the message that reports its end.
func subAgentTitle(agent, task string) string {
	return "Sub-agent " + agent + ": " + truncate(task, 60)
}

// handOver makes the job of a worker chat that spawn_agent just created, and
// answers the call. A worker chat without a job is removed.
func (s *Service) handOver(ctx context.Context, parent, child session.ChatRecord, ag agents.Agent, task string) (string, error) {
	j, err := s.handovers.start(ctx, parent, child, ag, task)
	if err != nil {
		if derr := s.d.Store.DeleteChat(context.WithoutCancel(ctx), child.Principal, child.ID); derr != nil {
			s.log.Warn("studio: could not remove a sub-agent that did not start", "chat", child.ID, "error", derr)
		}
		return "", err
	}
	s.bus.Publish(key(parent.Principal, parent.ID), session.Event{Kind: session.KindSubAgentStarted, IDs: []string{child.ID}, Text: child.Title})
	if webJob(j) {
		return startedInBackground(child.ID), nil
	}
	return fmt.Sprintf("Handed over to %s as #%s. The server runs it and writes the result in this conversation. Do not wait for it and do not check on it; tell the person in one sentence.", ag.Name, j.Code), nil
}

// start stores the job. It does not run the worker: the stored Input is what
// the first turn of the worker gets. A job of a web chat has no route, sender
// or grant.
func (h *Handovers) start(ctx context.Context, parent, child session.ChatRecord, ag agents.Agent, task string) (handover.Job, error) {
	now := h.o.Clock().UTC()
	j := handover.Job{
		ID: newID(), Owner: parent.Principal, ParentChat: parent.ID, WorkerChat: child.ID,
		BotAgentID: parent.AgentID, AgentID: ag.ID, AgentName: ag.Name, Task: task,
		State: handover.StateRunning, Input: task,
		Created: now, Updated: now,
	}
	limit := maxBackgroundChildren
	if parent.Origin == session.OriginConnector {
		if err := h.fromConnector(ctx, parent, &j); err != nil {
			return handover.Job{}, err
		}
	} else {
		// The sub-agents that this process or a turn runs take places too.
		others, err := h.svc.backgroundWithoutJob(ctx, parent.Principal, parent.ID)
		if err != nil {
			return handover.Job{}, err
		}
		limit -= others
	}
	taken := h.svc.takenCodes(ctx, parent.Principal, j.Route.Binding)
	// An open question of another job has its code too.
	maps.Copy(taken, h.codes(ctx, parent.Principal, j.Route.Binding))
	for range handoverCodeTries {
		var err error
		if j.Code, err = newHandoverCode(); err != nil {
			return handover.Job{}, err
		}
		if taken[j.Code] {
			continue
		}
		switch err := h.o.Store.Add(ctx, j, limit); {
		case errors.Is(err, handover.ErrCodeTaken):
			continue
		case errors.Is(err, handover.ErrLimit):
			return handover.Job{}, ErrSubAgentLimit
		case err != nil:
			return handover.Job{}, err
		}
		h.Notify()
		return j, nil
	}
	return handover.Job{}, errors.New("studio: no free code for a handover job")
}

// fromConnector gives a job of a messaging chat its route, the sender who
// started it and what the starting turn held. It refuses any turn that is not
// the owner's own.
func (h *Handovers) fromConnector(ctx context.Context, parent session.ChatRecord, j *handover.Job) error {
	// The grant is read once: the one that is checked is the one that is kept.
	g, ok := h.svc.ownerTurn(ctx, parent)
	if !ok {
		return ErrHandoverNotYours
	}
	v, found, err := h.o.Bindings.ChatOf(ctx, parent.OriginID, placeKey(parent.ID))
	if err != nil {
		return fmt.Errorf("studio: read the place of the chat: %w", err)
	}
	chat, thread, ok := decodePlace(v)
	if !found || !ok {
		return errHandoverNoPlace
	}
	grant, err := json.Marshal(g.wire())
	if err != nil {
		return err
	}
	j.Route = handover.Route{Binding: parent.OriginID, Chat: chat, Thread: thread}
	j.Sender = handover.Sender{ID: g.Senders[0], Username: h.usernameOf(ctx, parent.ID, g.Senders[0]), Roles: g.Roles, Direct: g.Direct}
	j.Grant = grant
	return nil
}

// usernameOf is the username of the sender, as the host kept it with their
// message: an allowlist may name a person by it. Empty when unknown.
func (h *Handovers) usernameOf(ctx context.Context, conv, senderID string) string {
	tail, ok := h.svc.d.Store.(session.TailStore)
	if !ok {
		return ""
	}
	entries, err := tail.LastEntries(ctx, conv, handoverSenderPage)
	if err != nil {
		return ""
	}
	for _, e := range slices.Backward(entries) {
		if e.Sender != nil && e.Sender.ID == senderID {
			return e.Sender.Username
		}
	}
	return ""
}

func newHandoverCode() (string, error) {
	var raw [handoverCodeLen]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return "", err
	}
	for i, x := range raw {
		raw[i] = pairingAlphabet[int(x)%len(pairingAlphabet)]
	}
	return string(raw[:]), nil
}
