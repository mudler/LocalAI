package studio

import (
	"context"

	"github.com/mudler/LocalAI/core/services/studio/session"
	"github.com/mudler/LocalAI/core/services/studio/store"
)

// A connector chat can be written from several places: a reply to an answer
// goes on in its chat from another thread. The people of one place must not
// read what another place asked for, so each message keeps its destination
// (session.Sender.To) and a turn carries the messages of one destination only.

// splitByDestination parts the taken messages into those that a turn answering
// to may carry and the IDs of those that must wait for a turn of their own.
// With no destination yet, the oldest message that has one chooses it. A
// message with none, such as one of the web interface, goes with any turn.
func splitByDestination(taken []store.Pending, to *session.Destination) (keep []store.Pending, wait []string, dest *session.Destination) {
	for _, t := range taken {
		var d *session.Destination
		if t.Sender != nil {
			d = t.Sender.To
		}
		switch {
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

// takeFor takes the waiting messages that a turn answering to may carry and
// leaves the others waiting. The caller holds no lock of takeMu.
func (s *Service) takeFor(ctx context.Context, p, conv string, to *session.Destination) ([]store.Pending, *session.Destination, error) {
	// A message put back is absent for a moment; takeMu keeps that moment from
	// the check that drops the grants of messages that left the queue.
	s.takeMu.Lock()
	defer s.takeMu.Unlock()
	taken, err := s.d.Store.TakePending(ctx, p, conv)
	if err != nil {
		return nil, to, err
	}
	keep, wait, to := splitByDestination(taken, to)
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
// or a wake turn, answers where the chat was answered last.
func (s *Service) turnDestination(ctx context.Context, p, conv string, to *session.Destination) *session.Destination {
	c := s.connectors
	if c == nil || c.o.Store == nil {
		return to
	}
	rec, err := s.getChatEffective(ctx, p, conv)
	if err != nil || rec.Origin != session.OriginConnector {
		return to
	}
	if to != nil {
		c.rememberPlace(ctx, rec.OriginID, conv, to.Chat, to.Thread)
		return to
	}
	chat, thread, ok := c.PlaceOf(ctx, rec.OriginID, conv)
	if !ok {
		return nil
	}
	info, _ := c.InfoOf(ctx, rec.OriginID, conv)
	return &session.Destination{Chat: chat, Thread: thread, Direct: info.Direct}
}
