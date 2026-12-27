package studio

import (
	"context"
	"fmt"
	"slices"
	"time"

	"github.com/mudler/LocalAI/core/services/studio/session"
	"github.com/mudler/LocalAI/core/services/studio/store"
)

// A person who edits a waiting message holds it, so that the model does not
// take it with the old words. The hold is a field of the message in the store,
// so it holds on every frontend and in the process that runs the turn:
//
//   - A held message is not taken, and neither is what was sent after it: the
//     order in which the person wrote is kept (store.Takeable). What was sent
//     before it goes on.
//   - The hold lapses after pendingHoldFor on the clock of the store unless the
//     editor renews it, so a closed tab does not keep the queue.
//   - A turn that would have started from held messages (the last one ended,
//     the person pressed Send now or sent another message) is owed: the end of
//     the hold starts it (store.Store.OweStart). Messages that waited for the
//     person before the edit still wait for the person after it.

// pendingHoldFor is how long a hold lasts with no renewal. A page in the
// background may run its timers once a minute only, so it is longer than that.
var pendingHoldFor = newWaitKnob(90 * time.Second)

// PendingHold is a hold as its editor sees it.
type PendingHold struct {
	// ID names the hold; the editor gives it back to renew, save or release.
	ID string
	// For is how long the hold lasts from now.
	For time.Duration
	// Message is the message as it is now.
	Message store.Pending
}

// HoldPending keeps a waiting message from the model while the person edits it.
// hold is empty to start and the ID of the hold to renew it. store.ErrDelivered
// says that the model has the message already, and store.ErrHeld that it is
// being edited somewhere else. typed is as for EditTypedPending: who may not
// edit a message may not hold it either.
func (s *Service) HoldPending(ctx context.Context, user, conv, id, hold string, typed bool) (PendingHold, error) {
	p := principal(user)
	if len(hold) > 64 {
		return PendingHold{}, fmt.Errorf("%w: the hold is not valid", session.ErrInvalid)
	}
	if _, err := s.changeablePending(ctx, p, conv, id, typed); err != nil {
		return PendingHold{}, err
	}
	first := hold == ""
	if first {
		hold = newID()
	}
	d := pendingHoldFor.get()
	// take puts back what a turn may not carry; without takeMu such a message
	// would read as delivered for that moment.
	s.takeMu.Lock()
	m, err := s.d.Store.HoldPending(ctx, p, conv, id, hold, d)
	s.takeMu.Unlock()
	if err != nil {
		return PendingHold{}, err
	}
	// This process looks when the hold lapses. The sweep (SweepHolds) is for a
	// process that is gone by then.
	time.AfterFunc(d+100*time.Millisecond, func() { s.holdLapsed(p, conv) })
	if first {
		s.pendingChanged(p, conv)
	}
	return PendingHold{ID: hold, For: d, Message: m}, nil
}

// ReleasePending ends a hold with no change of the message.
func (s *Service) ReleasePending(ctx context.Context, user, conv, id, hold string) error {
	p := principal(user)
	if err := s.d.Store.ReleasePending(ctx, p, conv, id, hold); err != nil {
		return err
	}
	s.pendingChanged(p, conv)
	s.holdEnded(ctx, p, conv)
	return nil
}

// changeablePending returns the waiting message id when the caller may change
// it. The message of a sender runs with the sender's rights, which whoever
// calls the API need not have. An unknown message is left to the store, which
// tells a delivered one from one that never was.
func (s *Service) changeablePending(ctx context.Context, p, conv, id string, typed bool) (store.Pending, error) {
	waiting, err := s.d.Store.Pending(ctx, p, conv)
	if err != nil {
		return store.Pending{}, err
	}
	i := slices.IndexFunc(waiting, func(w store.Pending) bool { return w.ID == id })
	if i < 0 {
		return store.Pending{}, nil
	}
	if waiting[i].Sender != nil && !typed {
		return store.Pending{}, fmt.Errorf("%w: only the web page can change the message of a sender", session.ErrInvalid)
	}
	return waiting[i], nil
}

// pendingChanged tells the other pages that show the chat.
func (s *Service) pendingChanged(p, conv string) {
	s.bus.Publish(key(p, conv), session.Event{Kind: session.KindPending})
}

// heldBack reports whether a hold keeps every waiting message, and records that
// a turn is owed when it ends. The caller holds the lock of the chat, and no
// turn runs.
func (s *Service) heldBack(ctx context.Context, p, conv string) (bool, error) {
	waiting, err := s.d.Store.Pending(ctx, p, conv)
	if err != nil || len(waiting) == 0 || len(store.Takeable(waiting)) > 0 {
		return false, err
	}
	owed, err := s.d.Store.OweStart(ctx, p, conv)
	if owed {
		s.pendingChanged(p, conv) // a page now says that the edit starts a turn
	}
	return owed, err
}

// behindHold reports whether a new message of an idle chat must wait: one that
// waits already is held. With a turn running the message waits anyway.
func (s *Service) behindHold(ctx context.Context, p, conv string) (bool, error) {
	waiting, err := s.d.Store.Pending(ctx, p, conv)
	if err != nil || !slices.ContainsFunc(waiting, func(m store.Pending) bool { return m.Held }) {
		return false, err
	}
	info, err := s.d.Store.Turn(ctx, p, conv)
	return err == nil && !info.Running, err
}

// holdEnded starts the turn that a hold kept back. The end of a hold during a
// turn needs nothing: the turn takes the message at its next request, or finds
// it when it ends. A start that fails is not a failure of what ended the hold.
func (s *Service) holdEnded(ctx context.Context, p, conv string) {
	ctx = context.WithoutCancel(ctx)
	// A compaction holds both the turn and the lock for minutes.
	if info, err := s.d.Store.Turn(ctx, p, conv); err == nil && info.Running {
		return
	}
	unlock := s.lock(key(p, conv))
	defer unlock()
	if err := s.startOwed(ctx, p, conv); err != nil {
		s.log.Warn("studio: could not start the messages that an edit kept back", "chat", conv, "error", err)
	}
}

// startOwed is the work of holdEnded. The caller holds the lock of the chat.
func (s *Service) startOwed(ctx context.Context, p, conv string) error {
	info, err := s.d.Store.Turn(ctx, p, conv)
	if err != nil || info.Running || s.isClosed() {
		return err
	}
	waiting, err := s.d.Store.Pending(ctx, p, conv)
	if err != nil {
		return err
	}
	switch {
	case slices.ContainsFunc(waiting, func(m store.Pending) bool { return m.StartOwed }):
		started, err := s.startFromPending(ctx, p, conv)
		if err != nil {
			return err
		}
		if started {
			// Nothing else watches it on a chat worker.
			s.limitWorkerRun(ctx, p, conv)
		}
	case info.Last == store.TurnStopped, info.Last == store.TurnFailed:
		// Messages of other places did not stop anything, and the look for
		// them when the turn ended may have found them behind the hold.
		if here, ok := s.chatDestination(ctx, p, conv); ok {
			s.startElsewhere(ctx, p, conv, here)
		}
	case info.Last == store.TurnInterrupted:
		if !info.WillResume {
			s.dropLost(ctx, p, conv)
		}
	}
	return s.d.Store.DropEndedHolds(ctx, p, conv)
}

// holdLapsed looks at a chat when a hold of this process may have lapsed.
func (s *Service) holdLapsed(p, conv string) {
	if s.isClosed() {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	waiting, err := s.d.Store.Pending(ctx, p, conv)
	if err != nil || !slices.ContainsFunc(waiting, func(m store.Pending) bool { return m.HeldBy != "" && !m.Held }) {
		return // renewed, saved, taken, or the chat is gone
	}
	s.pendingChanged(p, conv)
	s.holdEnded(ctx, p, conv)
}

// SweepHolds goes on with the chats whose hold lapsed while the process that
// gave it was gone. Any frontend may run it: the claim decides who starts a
// turn. It returns how many chats it looked at.
func (s *Service) SweepHolds(ctx context.Context) (int, error) {
	if s.isClosed() {
		return 0, nil
	}
	chats, err := s.d.Store.HoldsEnded(ctx)
	for _, c := range chats {
		if ctx.Err() != nil {
			break
		}
		s.holdEnded(ctx, c.Principal, c.ChatID)
	}
	return len(chats), err
}
