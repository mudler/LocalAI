package studio

import (
	"context"
	"errors"
	"slices"
	"strings"
	"time"

	"github.com/mudler/LocalAI/core/services/studio/session"
	"github.com/mudler/LocalAI/core/services/studio/store"
	"github.com/mudler/LocalAI/pkg/addons/contract"
)

// A connector chat can be written from several places: a reply to an answer
// goes on in its chat from another thread. The people of one place must not
// read what another place asked for, so each message keeps its destination
// (session.Sender.To) and a turn carries the messages of one destination only.
// What the owner types at the web UI has a destination of its own, the web page:
// nothing of its turn reaches the messaging app, where others read.

// webOnly is the destination of what the owner typed at the web UI.
func webOnly() *session.Destination { return &session.Destination{WebOnly: true} }

// destinationOf is where the answer to a waiting message goes; nil: anywhere.
func destinationOf(t store.Pending) *session.Destination {
	if t.Typed {
		return webOnly()
	}
	if t.Sender != nil && t.Sender.To != nil {
		return t.Sender.To
	}
	return t.To
}

// messageDestination is destinationOf for a message that is not queued.
func messageDestination(msg session.Message) *session.Destination {
	if msg.Typed {
		return webOnly()
	}
	if msg.Sender != nil && msg.Sender.To != nil {
		return msg.Sender.To
	}
	return msg.To
}

// splitByDestination parts the taken messages into those that a turn answering
// to may carry and the IDs of those that must wait for a turn of their own.
// With no destination yet, the oldest message that has one chooses it. A
// message with none, such as one of the web interface, goes with any turn.
func splitByDestination(taken []store.Pending, to *session.Destination) (keep []store.Pending, wait []string, dest *session.Destination) {
	for _, t := range taken {
		switch d := destinationOf(t); {
		case d == nil:
		case to == nil:
			to = d
		case !to.SamePlace(*d):
			wait = append(wait, t.ID)
			continue
		}
		keep = append(keep, t)
	}
	return keep, wait, to
}

// turnTo is where the turn that runs in chat conv answers.
func (s *Service) turnTo(p, conv string) *session.Destination {
	s.mu.Lock()
	defer s.mu.Unlock()
	if r := s.runs[key(p, conv)]; r != nil {
		return r.from.to
	}
	return nil
}

// elsewhere keeps the waiting messages whose answer goes to a place of the
// messaging app other than not's. A message with no destination is not one of
// them, nor one for the web page: the owner decides about those there.
func elsewhere(waiting []store.Pending, not session.Destination) []store.Pending {
	return slices.DeleteFunc(slices.Clone(waiting), func(t store.Pending) bool {
		d := destinationOf(t)
		return d == nil || d.IsWebOnly() || d.SamePlace(not)
	})
}

// chatDestination is the place of the connector chat conv.
func (s *Service) chatDestination(ctx context.Context, p, conv string) (session.Destination, bool) {
	c := s.connectors
	if c == nil || c.o.Store == nil {
		return session.Destination{}, false
	}
	rec, err := s.getChatEffective(ctx, p, conv)
	if err != nil || rec.Origin != session.OriginConnector {
		return session.Destination{}, false
	}
	chat, thread, ok := c.PlaceOf(ctx, rec.OriginID, conv)
	if !ok {
		return session.Destination{}, false
	}
	return session.Destination{Chat: chat, Thread: thread, Direct: c.directAt(ctx, rec.OriginID, conv)}, true
}

// waitingElsewhere says whether messages of waiting are of other places than
// ended. A nil ended is the place of the chat.
func (s *Service) waitingElsewhere(ctx context.Context, p, conv string, waiting []store.Pending, ended *session.Destination) bool {
	if ended == nil {
		here, ok := s.chatDestination(ctx, p, conv)
		if !ok {
			return false
		}
		ended = &here
	}
	return len(elsewhere(waiting, *ended)) > 0
}

// startElsewhere starts the messages that wait for another place than ended,
// that of the turn that just stopped or failed. The messages of that place stay for
// the person to decide, but the others did not stop anything and nothing else
// would answer them. The caller holds the lock of the chat.
func (s *Service) startElsewhere(ctx context.Context, p, conv string, ended session.Destination) {
	for {
		if _, ok := s.deleting.Load(key(p, conv)); ok {
			return
		}
		waiting, err := s.d.Store.Pending(ctx, p, conv)
		// What is behind a message that is being edited starts when the edit
		// ends (startOwed).
		if err != nil || len(elsewhere(store.Takeable(waiting), ended)) == 0 {
			return
		}
		info, err := s.d.Store.Turn(ctx, p, conv)
		if err != nil {
			return
		}
		last := info.Last
		runID := newID()
		switch err := s.claimTurn(ctx, p, conv, runID); {
		case errors.Is(err, store.ErrTurnRunning):
			return
		case errors.Is(err, store.ErrAgentBusy):
			if err := s.joinLine(ctx, p, conv); err != nil {
				s.dropElsewhere(ctx, p, conv, ended, "failed", err)
			}
			return
		case err != nil:
			s.dropElsewhere(ctx, p, conv, ended, "failed", err)
			return
		}
		taken, to, err := s.takeElsewhere(ctx, p, conv, ended)
		if err != nil || len(taken) == 0 {
			_ = s.giveBackTurn(ctx, p, conv, runID, last)
			return
		}
		ids := pendingIDs(taken)
		grant, carried := s.access.carried(conv, false, nil, nil, taken)
		if carried {
			s.access.set(conv, grant)
		}
		from := carriedBy(taken)
		from.to = to
		if err := s.startTurn(ctx, p, conv, runID, joinPending(taken, session.Message{}), from); err != nil {
			if carried {
				s.access.clear(conv)
			}
			// As a message that starts no turn: the sender is told and sends
			// it again.
			s.access.drop(conv, ids)
			s.confirm(p, conv, ids)
			_ = s.connectors.tellWaiting(ctx, p, conv, taken, "failed", err)
			continue
		}
		s.access.drop(conv, ids)
		s.confirm(p, conv, ids)
		s.bus.Publish(key(p, conv), session.Event{Kind: session.KindPendingDelivered, IDs: ids})
		s.limitWorkerRun(ctx, p, conv)
		return
	}
}

// takeElsewhere takes the messages of one place other than not's, the oldest
// first, and leaves the rest waiting.
func (s *Service) takeElsewhere(ctx context.Context, p, conv string, not session.Destination) ([]store.Pending, *session.Destination, error) {
	s.takeMu.Lock()
	defer s.takeMu.Unlock()
	taken, err := s.d.Store.TakePending(ctx, p, conv)
	if err != nil {
		return nil, nil, err
	}
	var to *session.Destination
	var keep []store.Pending
	// A typed message waits here, so it holds no report back.
	taken, wait := reportsApart(taken, slices.ContainsFunc(taken, func(t store.Pending) bool { return t.Sender != nil }))
	var others []store.Pending
	for _, t := range taken {
		if d := destinationOf(t); d == nil || d.IsWebOnly() || d.SamePlace(not) {
			wait = append(wait, t.ID)
			continue
		}
		others = append(others, t)
	}
	others, apart := setUpApart(others, true)
	wait = append(wait, apart...)
	for _, t := range others {
		d := destinationOf(t)
		if to != nil && !to.SamePlace(*d) {
			wait = append(wait, t.ID)
			continue
		}
		to = d
		keep = append(keep, t)
	}
	if len(wait) > 0 {
		if err := s.d.Store.RestorePending(ctx, p, conv, wait); err != nil {
			return nil, nil, err
		}
	}
	return keep, to, nil
}

// dropElsewhere takes the messages that wait for other places than not's out
// of the queue and tells their senders: no turn will answer them.
func (s *Service) dropElsewhere(ctx context.Context, p, conv string, not session.Destination, sentence string, cause error) {
	for {
		taken, _, err := s.takeElsewhere(ctx, p, conv, not)
		if err != nil || len(taken) == 0 {
			return
		}
		ids := pendingIDs(taken)
		s.access.drop(conv, ids)
		s.confirm(p, conv, ids)
		_ = s.connectors.tellWaiting(ctx, p, conv, taken, sentence, cause)
	}
}

// tellWaiting tells the senders of the waiting messages, at their place, why
// no answer comes. sentence is a key of the host's sentences. Messages that no
// person sent, such as the report of a sub-agent, are dropped without a word:
// there is nobody to ask to send them again.
func (c *Connectors) tellWaiting(ctx context.Context, p, chatID string, waiting []store.Pending, sentence string, cause error) error {
	if c == nil {
		return nil
	}
	i := slices.IndexFunc(waiting, func(t store.Pending) bool { return t.Sender != nil && t.Sender.To != nil })
	if i < 0 {
		c.log.Info("studio: a message that no person sent is not answered", "chat", chatID, "cause", cause)
		return nil
	}
	to := waiting[i].Sender.To
	err := func() error {
		rec, err := c.svc.getChatEffective(ctx, p, chatID)
		if err != nil {
			return err
		}
		b, err := c.o.Store.GetBinding(ctx, rec.OriginID)
		if err != nil {
			return err
		}
		token, err := c.openToken(ctx, b)
		if err != nil {
			return err
		}
		v := c.voice(ctx, b, to.Sender, to.Chat)
		text := v.T(sentence)
		if sentence == "failed" {
			text = c.failureText(v, b, cause)
		}
		sctx, cancel := context.WithTimeout(ctx, 30*time.Second)
		defer cancel()
		return c.send(sctx, b, contract.ConnectorRequest{Op: contract.ConnectorOpSend, Token: token, Chat: to.Chat, Thread: to.Thread, Text: text})
	}()
	if err != nil {
		c.log.Warn("studio: could not tell a sender that a message is not answered", "chat", chatID, "error", err)
	}
	return err
}

// RecoverWaiting takes the messages of other places out of the chats whose turn
// was lost, and asks their senders to send them again. The application calls it
// once the connectors are up: a start that finds a turn lost has no reply for
// them, and could not tell anybody before.
func (c *Connectors) RecoverWaiting(ctx context.Context) {
	s := c.svc
	// With no leader to follow this process is the only one, and a line that
	// it finds is from before it started: nobody waits for its answer.
	chats, err := s.d.Store.Stranded(ctx, c.o.Lead == nil)
	if err != nil {
		c.log.Warn("studio: could not look for messages that no turn will answer", "error", err)
		return
	}
	for _, r := range chats {
		s.dropLost(ctx, r.Principal, r.ChatID)
	}
}

// dropLost takes the messages of other places than that of the lost turn of
// the chat out of its queue, and tells their senders in the background: the
// add-on may not be up yet, and the message is gone from the queue.
func (s *Service) dropLost(ctx context.Context, p, conv string) {
	here, ok := s.chatDestination(ctx, p, conv)
	if !ok {
		return
	}
	for {
		taken, _, err := s.takeElsewhere(ctx, p, conv, here)
		if err != nil || len(taken) == 0 {
			return
		}
		ids := pendingIDs(taken)
		s.access.drop(conv, ids)
		s.confirm(p, conv, ids)
		go s.connectors.tellRestarted(ctx, p, conv, taken)
	}
}

// retryTellEvery is the wait between two tries of the notice of a lost turn.
var retryTellEvery = newWaitKnob(5 * time.Second)

// tellRestarted is tellWaiting after a restart, tried again for a while.
func (c *Connectors) tellRestarted(ctx context.Context, p, chatID string, waiting []store.Pending) {
	for range 12 {
		if c.tellWaiting(ctx, p, chatID, waiting, "interrupted", nil) == nil {
			return
		}
		select {
		case <-ctx.Done():
			return
		case <-c.done:
			return
		case <-time.After(retryTellEvery.get()):
		}
	}
}

func pendingIDs(ps []store.Pending) []string {
	ids := make([]string, len(ps))
	for i, p := range ps {
		ids[i] = p.ID
	}
	return ids
}

// reportsApart keeps a message of a person of a messaging app and the report of
// a sub-agent out of one turn: the report may bring text that another sender
// asked for, and it must not run with the rights of this one. bySender says
// that the turn is one a person started; then the reports wait, else the
// messages of persons do: a sender's, and one the owner typed, which would
// lose its right in a turn that no one started.
func reportsApart(taken []store.Pending, bySender bool) (keep []store.Pending, wait []string) {
	for _, t := range taken {
		held := fromPerson(t)
		if bySender {
			held = t.Sender == nil && strings.HasPrefix(t.Text, subAgentFinishedPrefix)
		}
		if held {
			wait = append(wait, t.ID)
			continue
		}
		keep = append(keep, t)
	}
	return keep, wait
}

// isReport says that a waiting message is the report of a sub-agent. No person
// wrote it, so a turn that reads it counts as one that started by itself.
func isReport(t store.Pending) bool {
	return t.Sender == nil && !t.Typed && strings.HasPrefix(t.Text, subAgentFinishedPrefix)
}

// fromPerson says that a waiting message was written by a person of a messaging
// app, or typed by the owner.
func fromPerson(t store.Pending) bool { return t.Sender != nil || t.Typed }

// fromSender says whether one of the messages was written by a person.
func fromSender(taken []store.Pending) bool { return slices.ContainsFunc(taken, fromPerson) }

// audiencesApart keeps what the owner typed and what senders wrote out of one
// turn. A turn is answered on the web page or in the messaging app, and each
// gets its own turn with its own rights. to says where the turn answers and
// toApp that it answers a sender; with neither, the oldest message of a person
// chooses.
func audiencesApart(taken []store.Pending, to *session.Destination, toApp bool) (keep []store.Pending, wait []string) {
	web, known := to.IsWebOnly(), to != nil || toApp
	if i := slices.IndexFunc(taken, fromPerson); !known && i >= 0 {
		web, known = taken[i].Typed, true
	}
	for _, t := range taken {
		if known && (web && t.Sender != nil || !web && t.Typed) {
			wait = append(wait, t.ID)
			continue
		}
		keep = append(keep, t)
	}
	return keep, wait
}

// setUpApart keeps a message that brings its own rights (see Pending.SetBy) out
// of a turn that carries other words. With alone, the turn has no message of
// its own: when the oldest is such a one, it is the whole turn.
func setUpApart(taken []store.Pending, alone bool) (keep []store.Pending, wait []string) {
	if alone && len(taken) > 0 && taken[0].SetBy != nil {
		return taken[:1], pendingIDs(taken[1:])
	}
	for _, t := range taken {
		if t.SetBy != nil {
			wait = append(wait, t.ID)
			continue
		}
		keep = append(keep, t)
	}
	return keep, wait
}

// takeFor takes the waiting messages that a turn which starts, answering to,
// may carry and leaves the others waiting. bySender says that a person already
// stands behind the turn, toApp that the turn answers a sender of a messaging
// app, and alone that the turn has no message of its own. The caller holds no
// lock of takeMu.
func (s *Service) takeFor(ctx context.Context, p, conv string, to *session.Destination, bySender, toApp, alone bool) ([]store.Pending, *session.Destination, error) {
	return s.take(ctx, p, conv, to, toApp, func(taken []store.Pending) ([]store.Pending, []string) {
		keep, wait := reportsApart(taken, bySender || fromSender(taken))
		keep, apart := setUpApart(keep, alone)
		return keep, append(wait, apart...)
	})
}

// takeMidTurn is takeFor for the running turn: who started it is settled, and
// what arrives does not change that. ofSender is a turn that runs with the
// rights of a sender: only what senders write joins it. Words of an API client,
// a page or an add-on wait, or they would run with those rights.
func (s *Service) takeMidTurn(ctx context.Context, p, conv string, to *session.Destination, bySender, ofSender bool) ([]store.Pending, *session.Destination, error) {
	return s.take(ctx, p, conv, to, !to.IsWebOnly(), func(taken []store.Pending) ([]store.Pending, []string) {
		keep, wait := reportsApart(taken, bySender)
		keep, apart := setUpApart(keep, false)
		wait = append(wait, apart...)
		if ofSender {
			keep = slices.DeleteFunc(keep, func(t store.Pending) bool {
				if t.Sender == nil {
					wait = append(wait, t.ID)
				}
				return t.Sender == nil
			})
		}
		return keep, wait
	})
}

// take takes the waiting messages; split says which of them the turn carries,
// and audiencesApart which of those (see there for toApp).
func (s *Service) take(ctx context.Context, p, conv string, to *session.Destination, toApp bool, split func([]store.Pending) ([]store.Pending, []string)) ([]store.Pending, *session.Destination, error) {
	// A message put back is absent for a moment; takeMu keeps that moment from
	// the check that drops the grants of messages that left the queue.
	s.takeMu.Lock()
	defer s.takeMu.Unlock()
	taken, err := s.d.Store.TakePending(ctx, p, conv)
	if err != nil {
		return nil, to, err
	}
	mine, apart := split(taken)
	mine, others := audiencesApart(mine, to, toApp)
	keep, wait, to := splitByDestination(mine, to)
	wait = append(append(wait, apart...), others...)
	if len(wait) > 0 {
		if err := s.d.Store.RestorePending(ctx, p, conv, wait); err != nil {
			return nil, to, err
		}
	}
	return keep, to, nil
}

// turnDestination is where a turn that starts in chat conv answers. to is the
// destination of its messages; it is kept as the place of the chat, which the
// tools and the host write to. A turn with none, such as a goal, a scheduled
// or a wake turn, answers where the chat was answered last. One for the web
// page leaves the place of the chat as it is.
func (s *Service) turnDestination(ctx context.Context, p, conv string, to *session.Destination) *session.Destination {
	c := s.connectors
	if c == nil || c.o.Store == nil || to.IsWebOnly() {
		return to
	}
	rec, err := s.getChatEffective(ctx, p, conv)
	if err != nil || rec.Origin != session.OriginConnector {
		return to
	}
	if to != nil {
		c.rememberPlace(ctx, rec.OriginID, conv, *to)
		return to
	}
	chat, thread, ok := c.PlaceOf(ctx, rec.OriginID, conv)
	if !ok {
		return nil
	}
	return &session.Destination{Chat: chat, Thread: thread, Direct: c.directAt(ctx, rec.OriginID, conv)}
}
