package studio

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"sync/atomic"
	"time"

	"github.com/mudler/LocalAI/core/services/notify"
	"github.com/mudler/LocalAI/core/services/studio/acts"
	"github.com/mudler/LocalAI/core/services/studio/builtins"
	"github.com/mudler/LocalAI/core/services/studio/session"
)

// The approve card of an action: when the action policy refuses a call in a
// chat that a person watches, and the owner's ceiling would allow it, the gate
// stores a request in the chat, publishes act_consent, and waits for the
// answer inside the open call, so the same call goes on by itself after the
// click. It is modelled on the network card (egresscards.go): the answer is
// written to the chat record first and then sent on the chat bus; the waiter
// wakes on the message or on a re-read every two seconds.
//
// A run that nobody watches never waits. Its refusal ends the run as before
// (refusedActs); the request stays pending with the chat for the host to
// propose again.

// The answers of a request.
const (
	ActOnce      = "once"
	ActRun       = "run"
	ActPermanent = "permanent"
	ActDeny      = "deny"
)

// DefaultActCardWait is how long a call waits for a request's answer.
const DefaultActCardWait = 60 * time.Second

var (
	// ErrActBadDecision means the answer is not once, run, permanent or deny.
	ErrActBadDecision = errors.New("studio: the answer must be once, run, permanent or deny")
	// ErrActNoRequest means the chat has no such request.
	ErrActNoRequest = errors.New("studio: the chat has no such action request")
	// ErrActAnswered means the request was answered already with another
	// answer. The same answer again is not an error.
	ErrActAnswered = errors.New("studio: the action request was answered already")
	// ErrActAboveCeiling means what the request asks is not something this
	// account or server may grant. The request is refused and stays so.
	ErrActAboveCeiling = errors.New("studio: the permission this action needs is not one this account or server can grant")
	// ErrActReadOnly means the run is fixed to read only, which no answer
	// overrides.
	ErrActReadOnly = errors.New("studio: this run is fixed to read only, so no answer can allow the action")
	// ErrActNotAttended means the request comes from a run nobody watched: it
	// can be denied or made permanent, not allowed once or for a run that is over.
	ErrActNotAttended = errors.New("studio: the run that asked has ended, so allowing it once or for the run does nothing; make it permanent or deny it")
	// ErrActPermanentUnsupported means the permission is not one an agent can
	// keep (a single add-on's action).
	ErrActPermanentUnsupported = errors.New("studio: this permission cannot be made permanent; allow it once or for this run")
	// ErrActNeedsAgentOwner means only the owner of the agent can change its
	// permissions.
	ErrActNeedsAgentOwner = errors.New("studio: only the owner of the agent can make a permission permanent")
)

var (
	// ErrActNotProposable means the request cannot be proposed again: it is not
	// the permanent answer of a run that ended without anybody watching.
	ErrActNotProposable = errors.New("studio: only a permission made permanent for a run that ended can be proposed again")
	// ErrActNotHeld means the next run would still lack the permission (for a
	// trigger: it does not list it), so proposing the call again would only be
	// refused again.
	ErrActNotHeld = errors.New("studio: the next run would still lack this permission; add it to the trigger's permissions first")
	// ErrActNoRepropose means this kind of run cannot be started again from
	// here. The permission still applies to its next run.
	ErrActNoRepropose = errors.New("studio: this kind of run cannot be started again from the request; the permission applies to its next run")
)

var errActCardsFull = errors.New("studio: the chat has as many action requests waiting as it may")

// ActDecision is the answer of a request, sent on the chat bus to the call
// that waits for it.
type ActDecision struct {
	ID       string `json:"id"`
	Decision string `json:"decision"`
}

func (s *Service) actCardWait() time.Duration {
	if s.d.ActCardWait > 0 {
		return s.d.ActCardWait
	}
	return DefaultActCardWait
}

// actCeiling is what a person may grant to a run of theirs at all: the act.*
// grants the server offers and the account has.
func (s *Service) actCeiling(ctx context.Context, user string) []string {
	return actNames(s.usableGrants(ctx, user, builtins.ActGrants()))
}

// attendedPolicy is the rights of a chat that a person watches, read at each
// call so a change of the agent, of the ceiling or an answer applies at once.
// It is false for a chat that is not gated: the feature is off, the chat has
// no agent (nothing to ask a ceiling of), or the chat started by itself.
//
// Held is what the agent holds plus what the person gave this chat for its run
// (acts.ChatState.Run), both cut to the ceiling. A record that cannot be read
// fails closed: read only.
func (s *Service) attendedPolicy(ctx context.Context, rec session.ChatRecord) (builtins.ActPolicy, bool) {
	if !s.d.AttendedActCards || rec.AgentID == "" || unattended(rec.Origin) {
		return builtins.ActPolicy{}, false
	}
	cur, err := s.getChatEffective(ctx, rec.Principal, rec.ID)
	if err != nil {
		return builtins.ActPolicy{ReadOnly: true, Attended: true}, true
	}
	ceiling := s.actCeiling(ctx, rec.Principal)
	pol := builtins.ActPolicy{Attended: true, Ceiling: ceiling}
	for _, n := range actNames(s.chatGrants(ctx, cur)) {
		pol.Held = append(pol.Held, n)
	}
	for _, n := range cur.Acts.Run {
		if builtins.ValidActGrant(n) && withinCeiling(n, ceiling) && !slices.Contains(pol.Held, n) {
			pol.Held = append(pol.Held, n)
		}
	}
	for _, g := range cur.Acts.Live(s.now().UTC()) {
		pol.Once = append(pol.Once, builtins.OnceGrant{ID: g.RequestID, Tool: g.Tool, ArgsHash: g.ArgsHash, Missing: g.Missing})
	}
	return pol, true
}

// actCardText is the sentence of a card. The host builds it from the tool and
// the grants, never from what the model wrote.
func actCardText(tool string, missing []string) string {
	return "The agent wants to use " + tool + ", which needs permission for " + strings.Join(missing, ", ") + "."
}

// gateAttendedAct wraps the Run of a tool of a chat that a person watches. A
// refused call asks the person and goes on after the answer; every outcome is
// a plain sentence, never an error, so the model does not retry.
func (s *Service) gateAttendedAct(rec session.ChatRecord, req builtins.ActTool, run func(context.Context, json.RawMessage) (string, error)) func(context.Context, json.RawMessage) (string, error) {
	return func(ctx context.Context, args json.RawMessage) (string, error) {
		if req.Read {
			return run(ctx, args)
		}
		call := req
		call.ArgsHash = acts.Hash(args)
		asked := false
		for {
			pol, ok := s.attendedPolicy(ctx, rec)
			if !ok {
				return "I did not run " + call.Name + ": its permissions could not be read. Say in your answer what you wanted to do.", nil
			}
			v := pol.Decide(call)
			s.log.Info("studio: attended action", "chat", rec.ID, "tool", call.Name, "allowed", v.Allowed, "reason", v.Reason, "missing", v.Missing)
			switch {
			case v.Allowed && v.Reason == "once":
				if s.takeOnce(ctx, rec, pol, call, v.GrantID) {
					return run(ctx, args)
				}
				continue // used by another call, or the ceiling went down: decide again
			case v.Allowed:
				return run(ctx, args)
			case !v.Ask || asked:
				return v.Sentence, nil
			}
			asked = true
			switch state := s.askAct(ctx, rec, pol, call, v, args); state {
			case acts.StateOnce, acts.StateRun, acts.StatePermanent:
				continue
			case acts.StateDenied:
				return "The owner said no to " + call.Name + ". Do not try it again; say in your answer what you wanted to do.", nil
			case acts.StateRefused:
				return "I did not run " + call.Name + ": this account or server cannot give the permission it needs. Say in your answer what you wanted to do.", nil
			default:
				return v.Sentence, nil
			}
		}
	}
}

// takeOnce uses up the one-use grant id for call, in one atomic change of the
// chat: the policy decides the call again with the grants as stored in that
// step, so a grant that another call took, that ran out, or that the ceiling no
// longer admits does not serve. It says whether the call may run.
func (s *Service) takeOnce(ctx context.Context, rec session.ChatRecord, pol builtins.ActPolicy, call builtins.ActTool, id string) bool {
	now := s.now().UTC()
	errGone := errors.New("grant gone")
	err := s.d.Store.UpdateActs(ctx, rec.Principal, rec.ID, func(st *acts.ChatState) error {
		p := pol
		p.Once = nil
		for _, g := range st.Live(now) {
			p.Once = append(p.Once, builtins.OnceGrant{ID: g.RequestID, Tool: g.Tool, ArgsHash: g.ArgsHash, Missing: g.Missing})
		}
		if v := p.Decide(call); !v.Allowed || v.GrantID != id {
			return errGone
		}
		if _, ok := st.Take(id, now); !ok {
			return errGone
		}
		return nil
	})
	if err == nil {
		s.log.Info("studio: one-use action grant used", "chat", rec.ID, "tool", call.Name, "args_hash", call.ArgsHash, "request", id)
	}
	return err == nil
}

// askAct stores a request in the chat and waits for the answer. A second call
// with the same tool and arguments waits on the same request. It returns the
// state the request settled in, or "" when nobody answered in time or the
// request could not be kept.
func (s *Service) askAct(ctx context.Context, rec session.ChatRecord, pol builtins.ActPolicy, call builtins.ActTool, v builtins.ActVerdict, args json.RawMessage) string {
	k := key(rec.Principal, rec.ID)
	var want atomic.Value
	want.Store(newID())
	wake, cancel := s.listenConsent(k, func(m ControlMsg) bool { return m.Act != nil && m.Act.ID == want.Load().(string) })
	defer cancel()
	id := want.Load().(string)

	now := s.now().UTC()
	wait := s.actCardWait()
	info := s.chatTurn(ctx, rec.Principal, rec.ID)
	created := false
	var settled string
	err := s.d.Store.UpdateActs(ctx, rec.Principal, rec.ID, func(st *acts.ChatState) error {
		// A pending request nobody waits on expires here: it neither takes a
		// place of the cap nor gets a second call to wait on it.
		var live []acts.Request
		for _, r := range st.Pending() {
			if r.Origin == "" && !consentLive(r.Turn, r.AskedAt, wait, info, now) {
				r.State, r.AnsweredAt = acts.StateExpired, now
				st.PutRequest(r)
				continue
			}
			live = append(live, r)
		}
		for _, r := range live {
			if r.Tool == call.Name && r.ArgsHash == call.ArgsHash {
				id = r.ID
				want.Store(id)
				return nil
			}
		}
		if len(live) >= acts.MaxPending {
			return errActCardsFull
		}
		st.PutRequest(acts.Request{ID: id, ChatID: rec.ID, Owner: rec.Principal, Tool: call.Name, ArgsHash: call.ArgsHash,
			Summary: acts.Summarize(args), Missing: slices.Clone(v.MissingAll), Origin: rec.Origin, Text: actCardText(call.Name, v.MissingAll),
			State: acts.StatePending, Turn: consentTurn(info), AskedAt: now, ExpiresAt: now.Add(wait)})
		created = true
		return nil
	})
	switch {
	case errors.Is(err, errActCardsFull):
		return ""
	case err != nil:
		s.log.Warn("Chats: could not keep an action request with the chat", "chat", rec.ID, "error", err)
		return ""
	}
	if created {
		s.bus.Publish(k, session.Event{Kind: session.KindActConsent, IDs: []string{id}, Text: call.Name})
	}

	if dl, ok := ctx.Deadline(); ok {
		// Never past the call's own timeout.
		if left := time.Until(dl) - 5*time.Second; left < wait {
			wait = max(left, 0)
		}
	}
	if !s.waitConsent(ctx, wake, wait, func() bool {
		var done bool
		settled, done = s.actRequestState(ctx, rec, pol, id)
		return done
	}) {
		return ""
	}
	return settled
}

// actRequestState reads the request again. done is false while it waits. A
// request whose grant the ceiling no longer admits is refused, whatever the
// person may click later.
func (s *Service) actRequestState(ctx context.Context, owner session.ChatRecord, pol builtins.ActPolicy, id string) (state string, done bool) {
	rec, err := s.getChatEffective(ctx, owner.Principal, owner.ID)
	if err != nil {
		return "", false
	}
	r, ok := rec.Acts.Request(id)
	if !ok || r.State == acts.StateExpired {
		return acts.StateExpired, true
	}
	if r.State != acts.StatePending {
		return r.State, true
	}
	ceiling := s.actCeiling(ctx, owner.Principal)
	if cur, ok := s.attendedPolicy(ctx, owner); ok {
		if cur.ReadOnly {
			s.refuseAct(ctx, owner, id)
			return acts.StateRefused, true
		}
		ceiling = cur.Ceiling
	}
	if !slices.ContainsFunc(r.Missing, func(n string) bool { return !withinCeiling(n, ceiling) }) {
		return "", false
	}
	s.refuseAct(ctx, owner, id)
	return acts.StateRefused, true
}

func (s *Service) refuseAct(ctx context.Context, owner session.ChatRecord, id string) {
	_ = s.d.Store.UpdateActs(context.WithoutCancel(ctx), owner.Principal, owner.ID, func(st *acts.ChatState) error {
		if r, ok := st.Request(id); ok && r.State == acts.StatePending {
			r.State = acts.StateRefused
			r.AnsweredAt = s.now().UTC()
			st.PutRequest(r)
		}
		return nil
	})
	s.publishActs(owner.Principal, owner.ID, id)
}

// recordUnattendedAct keeps a refusal of a run nobody watches as a pending
// request of the chat, once per tool and grants (a run that tries the same tool
// with other arguments adds nothing, so a batch of calls is one card), for the
// host to propose again. It never waits and never publishes a card to answer
// now. It returns the ID of the request that holds the refusal, "" when the
// request could not be kept, and tells the owner's inbox.
func (s *Service) recordUnattendedAct(ctx context.Context, rec session.ChatRecord, req builtins.ActTool, v builtins.ActVerdict, args json.RawMessage) string {
	call := req
	call.ArgsHash = acts.Hash(args)
	now := s.now().UTC()
	missing := v.MissingAll
	if len(missing) == 0 && v.Missing != "" {
		missing = []string{v.Missing}
	}
	var id string
	err := s.d.Store.UpdateActs(context.WithoutCancel(ctx), rec.Principal, rec.ID, func(st *acts.ChatState) error {
		live := 0
		for _, r := range st.Pending() {
			if r.ExpiresAt.After(now) {
				live++
				if r.SameGrant(call.Name, missing) {
					id = r.ID
					return nil
				}
			}
		}
		if live >= acts.MaxPending {
			return errActCardsFull
		}
		id = newID()
		st.PutRequest(acts.Request{ID: id, ChatID: rec.ID, Owner: rec.Principal, Tool: call.Name, ArgsHash: call.ArgsHash,
			Summary: acts.Summarize(args), Missing: slices.Clone(missing), Origin: rec.Origin, OriginID: rec.OriginID, Text: actCardText(call.Name, missing),
			State: acts.StatePending, AskedAt: now, ExpiresAt: now.Add(acts.UnattendedTTL)})
		return nil
	})
	if err != nil {
		if !errors.Is(err, errActCardsFull) {
			s.log.Warn("Chats: could not keep an action request of an unattended run", "chat", rec.ID, "error", err)
		}
		return ""
	}
	s.syncActInbox(ctx, rec.Principal, rec.ID)
	return id
}

// actInboxKey is the key of the inbox row of a chat's waiting action requests.
func actInboxKey(conv string) string { return "act-requests:" + conv }

// syncActInbox makes the owner's inbox show the action requests of a run that
// outlived its chat: one row for each chat, a set of the request IDs. Further
// requests of the same run join the row, and only a new request brings it back
// as unread (notify.ModeSet), so a run that asks five times is one item. A
// request that was answered, proposed again or ran out leaves the row, and an
// empty row goes away.
func (s *Service) syncActInbox(ctx context.Context, p, conv string) {
	n := s.d.Notify
	if n == nil {
		return
	}
	ctx = context.WithoutCancel(ctx)
	rec, err := s.getChatEffective(ctx, p, conv)
	if err != nil {
		return
	}
	now := s.now().UTC()
	row := notify.Notification{Principal: p, Kind: notify.KindNeedsAttention, Status: notify.StatusOK, Source: notify.SourceTrigger,
		Key: actInboxKey(conv), Link: notify.ChatLink(conv)}
	var tools []string
	for _, r := range rec.Acts.Requests {
		if r.Waiting(now) {
			row.Ids = append(row.Ids, r.ID)
			if !slices.Contains(tools, r.Tool) {
				tools = append(tools, r.Tool)
			}
		}
	}
	if len(row.Ids) > 0 {
		row.Title = "A run waits for your permission"
		row.Body = "It was refused: " + strings.Join(tools, ", ") + ". Open the run's chat to allow it and run it again."
	}
	if _, _, err := n.Upsert(ctx, notify.Clean(row), notify.ModeSet); err != nil {
		s.log.Warn("studio: could not update the Inbox row of action requests", "chat", conv, "error", err)
	}
}

// ActRepropose proposes the call of a run that ended again, after the person
// made its permission permanent ("Re-run with this grant"). The host never kept
// the arguments, so what it proposes again is the run: the trigger starts a new
// run, under the same policy as any run.
//
//   - It happens at most once for a request. The run is claimed under a key
//     that names the request and the call (acts.Request.ProposalKey), the same
//     for every attempt, so a second click, another frontend or a retry claims
//     nothing and starts nothing; the answer is the same as for the first.
//   - The ceiling is read again now. A permission that the account or server no
//     longer offers, or that the agent no longer holds, refuses the request for
//     good (ErrActAboveCeiling), and a run that is fixed to read only is
//     ErrActReadOnly. The run itself is decided by the policy at each call, so
//     a ceiling lowered after this point wins as well.
//
// The chat of another user is session.ErrNotFound.
func (s *Service) ActRepropose(ctx context.Context, user, conv, id string) error {
	p := principal(user)
	rec, err := s.getChatEffective(ctx, p, conv)
	if err != nil {
		return err
	}
	r, ok := rec.Acts.Request(id)
	if !ok {
		return ErrActNoRequest
	}
	if !r.Unattended() || (r.State != acts.StatePermanent && r.State != acts.StateRefused) {
		return ErrActNotProposable
	}
	if r.State == acts.StateRefused {
		return ErrActAboveCeiling
	}
	if !r.ReproposedAt.IsZero() {
		return nil // proposed already: the same answer, nothing more runs
	}
	if slices.ContainsFunc(r.Missing, func(n string) bool {
		return !withinCeiling(n, s.actCeiling(ctx, p)) || !withinCeiling(n, actNames(s.chatGrants(ctx, rec)))
	}) {
		s.refuseActStored(ctx, p, conv, id)
		return ErrActAboveCeiling
	}
	pol, ok := s.actPolicy(ctx, rec)
	if !ok || pol.ReadOnly {
		return ErrActReadOnly
	}
	if slices.ContainsFunc(r.Missing, func(n string) bool { return !withinCeiling(n, pol.Held) }) {
		return ErrActNotHeld
	}
	propose := s.proposeRun
	if propose == nil {
		propose = s.proposeTriggerRun
	}
	// Claim first, then record: a crash in between leaves a claimed run and an
	// unmarked request, and the next attempt claims nothing.
	if err := propose(ctx, p, r); err != nil {
		return err
	}
	now := s.now().UTC()
	err = s.d.Store.UpdateActs(ctx, p, conv, func(st *acts.ChatState) error {
		if cur, ok := st.Request(id); ok && cur.ReproposedAt.IsZero() {
			cur.ReproposedAt = now
			st.PutRequest(cur)
		}
		return nil
	})
	if err != nil {
		return err
	}
	s.syncActInbox(ctx, p, conv)
	s.publishActs(p, conv, id)
	return nil
}

// proposeTriggerRun starts the run of a trigger again for r, under the key of
// the request. Other kinds of run cannot be started from here.
func (s *Service) proposeTriggerRun(ctx context.Context, p string, r acts.Request) error {
	if r.Origin != session.OriginTrigger || s.triggers == nil || r.OriginID == "" {
		return ErrActNoRepropose
	}
	_, err := s.triggers.ProposeAgain(ctx, p, r.OriginID, r.ProposalKey())
	return err
}

// refuseActStored marks a request refused by id, whatever its state was.
func (s *Service) refuseActStored(ctx context.Context, p, conv, id string) {
	_ = s.d.Store.UpdateActs(context.WithoutCancel(ctx), p, conv, func(st *acts.ChatState) error {
		if r, ok := st.Request(id); ok && r.ReproposedAt.IsZero() {
			r.State, r.AnsweredAt = acts.StateRefused, s.now().UTC()
			st.PutRequest(r)
		}
		return nil
	})
	s.syncActInbox(ctx, p, conv)
	s.publishActs(p, conv, id)
}

// ActRequests lists the action requests of the user's chat, a pending one that
// nobody waits on reading as expired. The chat of another user is
// session.ErrNotFound.
func (s *Service) ActRequests(ctx context.Context, user, conv string) ([]acts.Request, error) {
	p := principal(user)
	rec, err := s.getChatEffective(ctx, p, conv)
	if err != nil {
		return nil, err
	}
	info := s.chatTurn(ctx, p, conv)
	now, wait := s.now(), s.actCardWait()
	out := slices.Clone(rec.Acts.Requests)
	for i, r := range out {
		if r.State == acts.StatePending && r.Origin == "" && !consentLive(r.Turn, r.AskedAt, wait, info, now) {
			out[i].State = acts.StateExpired
		}
		if r.State == acts.StatePending && r.Unattended() && !r.ExpiresAt.After(now) {
			out[i].State = acts.StateExpired
		}
	}
	return out, nil
}

func actAnswerState(decision string) string {
	switch decision {
	case ActOnce:
		return acts.StateOnce
	case ActRun:
		return acts.StateRun
	case ActPermanent:
		return acts.StatePermanent
	case ActDeny:
		return acts.StateDenied
	}
	return ""
}

// ActDecide answers a request of the user's chat.
//
//   - once: one call with this tool and these arguments, within ten minutes
//     (the waiting call takes it at once).
//   - run: the grants are added to what this chat holds, never to the agent.
//   - permanent: the grants are saved on the agent the user owns. It is
//     audited like a settings change.
//   - deny: nothing is granted.
//
// The ceiling and a read only run are checked again here: a grant the account
// or server no longer offers is refused, and the request stays refused. A
// request that expired with its turn may still be answered. The chat of
// another user is session.ErrNotFound.
func (s *Service) ActDecide(ctx context.Context, user, conv, id, decision string) error {
	p := principal(user)
	if id == "" || len(id) > 64 {
		return ErrActNoRequest
	}
	if actAnswerState(decision) == "" {
		return ErrActBadDecision
	}
	rec, err := s.getChatEffective(ctx, p, conv)
	if err != nil {
		return err
	}
	ceiling, readOnly := s.actCeiling(ctx, p), false
	if pol, ok := s.actPolicy(ctx, rec); ok {
		readOnly = pol.ReadOnly
		if pol.Attended {
			ceiling = pol.Ceiling
		}
	}
	now := s.now().UTC()
	// The agent is saved before the chat record changes, never inside the
	// store's atomic step: a second store call there could wait on the first.
	// A failed save leaves the request pending.
	if decision == ActPermanent && !readOnly {
		if r, ok := rec.Acts.Request(id); ok && (r.State == acts.StatePending || r.State == acts.StateExpired) &&
			!slices.ContainsFunc(r.Missing, func(n string) bool { return !withinCeiling(n, ceiling) }) {
			if err := s.makePermanent(ctx, rec, user, r, now); err != nil {
				return err
			}
		}
	}
	var refusal error
	again := false
	err = s.d.Store.UpdateActs(ctx, p, conv, func(st *acts.ChatState) error {
		r, ok := st.Request(id)
		if !ok {
			return ErrActNoRequest
		}
		switch r.State {
		case acts.StatePending, acts.StateExpired:
		case acts.StateRefused:
			again, refusal = true, ErrActAboveCeiling
			return nil
		default:
			if actAnswerState(decision) == r.State {
				again = true // a double click: it is applied, say so again
				return nil
			}
			return ErrActAnswered
		}
		if decision == ActDeny {
			r.State, r.AnsweredAt, r.AnsweredBy = acts.StateDenied, now, p
			st.PutRequest(r)
			return nil
		}
		if r.Origin != "" && decision != ActPermanent {
			return ErrActNotAttended
		}
		if readOnly || slices.ContainsFunc(r.Missing, func(n string) bool { return !withinCeiling(n, ceiling) }) {
			r.State, r.AnsweredAt = acts.StateRefused, now
			st.PutRequest(r)
			refusal = ErrActAboveCeiling
			if readOnly {
				refusal = ErrActReadOnly
			}
			return nil
		}
		switch decision {
		case ActOnce:
			st.AddGrant(acts.Grant{RequestID: r.ID, Tool: r.Tool, ArgsHash: r.ArgsHash, Missing: slices.Clone(r.Missing), ExpiresAt: now.Add(acts.OnceTTL)}, now)
		case ActRun:
			st.AddRun(r.Missing...)
		}
		r.State, r.AnsweredAt, r.AnsweredBy = actAnswerState(decision), now, p
		st.PutRequest(r)
		return nil
	})
	if err != nil {
		return err
	}
	if again {
		return refusal
	}
	s.bus.Control(key(p, conv), ControlMsg{Act: &ActDecision{ID: id, Decision: decision}})
	s.publishActs(p, conv, id)
	s.syncActInbox(ctx, p, conv)
	return refusal
}

// makePermanent adds the grants of r to the stored grants of the chat's agent.
// Only the owner of the agent may, only plain act.* classes the ceiling admits,
// and a missing agent or a shared one is refused. It writes the audit line.
func (s *Service) makePermanent(ctx context.Context, rec session.ChatRecord, user string, r acts.Request, now time.Time) error {
	if rec.AgentID == "" {
		return ErrActPermanentUnsupported
	}
	for _, n := range r.Missing {
		if !slices.Contains(builtins.ActGrants(), n) {
			return ErrActPermanentUnsupported
		}
	}
	ag, err := s.ownAgent(ctx, user, rec.AgentID)
	if err != nil {
		if errors.Is(err, ErrAgentNotOwner) {
			return ErrActNeedsAgentOwner
		}
		return err
	}
	grants := slices.Clone(ag.Builtins)
	if grants == nil {
		grants = []string{}
	}
	for _, n := range r.Missing {
		if !slices.Contains(grants, n) {
			grants = append(grants, n)
		}
	}
	ag.Builtins = grants
	if _, err := s.SaveAgent(ctx, user, ag); err != nil {
		return err
	}
	s.log.Info("studio: settings change", "event", "act_grant_permanent", "by", principal(user), "at", now.Format(time.RFC3339),
		"tool", r.Tool, "grants", r.Missing, "args_hash", r.ArgsHash, "origin", r.Origin, "chat", rec.ID, "agent", rec.AgentID, "request", r.ID)
	return nil
}

func (s *Service) publishActs(p, conv, id string) {
	ev := session.Event{Kind: session.KindActCard}
	if id != "" {
		ev.IDs = []string{id}
	}
	s.bus.Publish(key(p, conv), ev)
}

// settleActCards runs when a turn of the chat ends: a request nobody answered
// expires (it stays visible and can still be answered late, which gives a
// one-use grant for the next identical call). A request of an unattended run
// stays pending until its own expiry, for the host to propose again.
func (s *Service) settleActCards(ctx context.Context, p, conv string) {
	rec, err := s.getChatEffective(ctx, p, conv)
	if err != nil || len(rec.Acts.Pending()) == 0 {
		return
	}
	now := s.now().UTC()
	changed := false
	_ = s.d.Store.UpdateActs(ctx, p, conv, func(st *acts.ChatState) error {
		for _, r := range st.Pending() {
			if (r.Origin == "") || !r.ExpiresAt.After(now) {
				r.State, r.AnsweredAt = acts.StateExpired, now
				st.PutRequest(r)
				changed = true
			}
		}
		return nil
	})
	if changed {
		s.publishActs(p, conv, "")
	}
	s.syncActInbox(ctx, p, conv)
}
