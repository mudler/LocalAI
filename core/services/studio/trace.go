package studio

import (
	"context"
	"errors"
	"sync"
	"time"

	"github.com/mudler/LocalAI/core/privacy"
	"github.com/mudler/LocalAI/core/services/studio/session"
)

// The trace of a chat is what its turns sent to the model, kept while the
// setting chat_trace_capture is on. It holds prompts and tool results, so an
// incognito chat has none.

// traceLimit bounds the JSON of the trace of one turn.
const traceLimit = 4 << 20

// traceTimeout bounds the store calls of one report, which runs on the path of
// the model call.
const traceTimeout = 5 * time.Second

// chatTrace serializes the writes of the trace of one chat.
type chatTrace struct {
	mu   sync.Mutex
	full map[int]bool // turns whose record takes no more steps
}

func (s *Service) chatTraceOf(conv string) *chatTrace {
	t, _ := s.traces.LoadOrStore(conv, &chatTrace{full: map[int]bool{}})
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
// the record must not fail the turn. The store refuses the report of a turn
// that a truncate removed.
func (s *Service) recordTrace(principal, conv string, turn int, step session.TraceStep) {
	t := s.chatTraceOf(conv)
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.full[turn] {
		return
	}
	// Not the context of the turn: a stopped turn still reports.
	ctx, cancel := context.WithTimeout(context.Background(), traceTimeout)
	defer cancel()
	trace, found, err := s.d.Store.TurnTrace(ctx, principal, conv, turn)
	if err == nil {
		if !found {
			trace = session.TurnTrace{Turn: turn}
		}
		if !trace.Truncated {
			trace.Add(step, traceLimit)
			err = s.d.Store.PutTrace(ctx, principal, conv, trace)
		}
	}
	switch {
	case errors.Is(err, session.ErrNotFound):
		s.traces.Delete(conv) // the chat is gone
		s.log.Debug("studio: the chat of a trace is gone", "chat", conv)
	case err != nil:
		s.log.Warn("studio: could not keep the trace of a turn", "chat", conv, "turn", turn, "error", err)
	case trace.Truncated:
		t.full[turn] = true
	}
}
