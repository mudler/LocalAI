package studio

import (
	"context"
	"errors"
	"sync"

	"github.com/mudler/LocalAI/core/privacy"
	"github.com/mudler/LocalAI/core/services/studio/session"
)

// The trace of a chat is what its turns sent to the model, kept while the
// setting chat_trace_capture is on. It holds prompts and tool results, so an
// incognito chat has none.

// traceLimit bounds the JSON of the trace of one turn.
const traceLimit = 4 << 20

// chatTrace serializes the writes of the trace of one chat.
type chatTrace struct {
	mu sync.Mutex
	// removed is the number of the last turn the chat had when its transcript
	// was last cut. A report of a turn up to it can be of a removed turn, and
	// keeping it would bring the trace of that turn back.
	removed int
}

func (s *Service) chatTraceOf(conv string) *chatTrace {
	t, _ := s.traces.LoadOrStore(conv, &chatTrace{})
	return t.(*chatTrace)
}

// tracing says whether a model request of conv that starts now is recorded.
func (s *Service) tracing(conv string) bool {
	if s.d.TraceCapture == nil || !s.d.TraceCapture() {
		return false
	}
	l := s.incognito.Level(conv)
	return !l.Incognito() && privacy.Allows(privacy.WithLevel(context.Background(), l), privacy.StoreTrace)
}

// recordTrace adds a step to the trace of a turn. A failure is logged only:
// the record must not fail the turn.
func (s *Service) recordTrace(principal, conv string, turn int, step session.TraceStep) {
	t := s.chatTraceOf(conv)
	t.mu.Lock()
	defer t.mu.Unlock()
	if turn <= t.removed {
		return
	}
	// Not the context of the turn: a stopped turn still reports.
	ctx := context.Background()
	err := s.addTrace(ctx, principal, conv, turn, step)
	switch {
	case errors.Is(err, session.ErrNotFound):
		s.log.Debug("studio: the chat of a trace is gone", "chat", conv)
	case err != nil:
		s.log.Warn("studio: could not keep the trace of a turn", "chat", conv, "turn", turn, "error", err)
	}
}

func (s *Service) addTrace(ctx context.Context, principal, conv string, turn int, step session.TraceStep) error {
	kept, err := s.d.Store.Traces(ctx, principal, conv)
	if err != nil {
		return err
	}
	trace := session.TurnTrace{Turn: turn}
	for _, k := range kept {
		if k.Turn == turn {
			trace = k
		}
	}
	if trace.Truncated {
		return nil
	}
	trace.Add(step, traceLimit)
	return s.d.Store.PutTrace(ctx, principal, conv, trace)
}

// truncate is Store.TruncateEntries, which also removes the traces of the
// turns it cuts, and keeps a late report from writing one of them again.
func (s *Service) truncate(ctx context.Context, principal, conv string, keep int64) error {
	t := s.chatTraceOf(conv)
	t.mu.Lock()
	defer t.mu.Unlock()
	rec, err := s.getChatRaw(ctx, principal, conv)
	if err != nil {
		return err
	}
	if err := s.d.Store.TruncateEntries(ctx, principal, conv, keep); err != nil {
		return err
	}
	t.removed = rec.Turns
	return nil
}
