package hosttelemetry

import (
	"time"

	pb "github.com/mudler/LocalAI/pkg/grpc/proto"
)

// Observer measures one inference request from the replies of the backend.
// Make one for each request, give it every reply, and call Finish once.
//
// The figures come from what the backend already reports: the token counts and
// the prompt and generation timings of a Reply. The time to first token of a
// streamed request is the wall time to the first reply with content. For a
// request that is not streamed it is the prompt processing time that the
// backend reports. A figure the backend did not report is left out.
type Observer struct {
	live     *LiveStream
	start    time.Time
	firstAt  time.Time
	streamed bool
	output   bool

	completion int
	prompt     int
	cached     int
	genMs      float64
	promptMs   float64
}

// NewObserver starts to measure a request that began at start.
func NewObserver(start time.Time) *Observer {
	return &Observer{start: start}
}

// ObserveRequest measures both live progress and the completed request.
// Call Finish on success or Abandon on every other exit.
func (h *Hub) ObserveRequest(id, model string, start time.Time, streamed bool) *Observer {
	o := &Observer{start: start, live: h.StartLive(id, model)}
	if !streamed {
		o.live.Unobservable()
	}
	return o
}

// Reply gives the observer one reply of the backend. streamed is true for the
// replies of a streaming call. now is the time the reply arrived.
func (o *Observer) Reply(r *pb.Reply, streamed bool, now time.Time) {
	if r == nil {
		return
	}
	content := len(r.GetMessage()) > 0 || len(r.GetChatDeltas()) > 0
	if streamed {
		o.live.Observe(int64(r.GetProgressTokens()), content)
	}
	if r.GetProgressOnly() {
		return
	}
	o.streamed = o.streamed || streamed
	o.output = o.output || content || r.GetTokens() > 0
	if streamed && o.firstAt.IsZero() && content {
		o.firstAt = now
	}
	// The counts and timings are totals of the request, so the last non-zero
	// value is the one to keep.
	if v := int(r.GetTokens()); v > 0 {
		o.completion = v
	}
	if v := int(r.GetPromptTokens()); v > 0 {
		o.prompt = v
	}
	if v := int(r.GetCachedTokens()); v > 0 {
		o.cached = v
	}
	if v := r.GetTimingTokenGeneration(); v > 0 {
		o.genMs = v
	}
	if v := r.GetTimingPromptProcessing(); v > 0 {
		o.promptMs = v
	}
}

// Finish returns the sample of the finished request, and false when the
// request gave nothing to measure. Call it only for a request that succeeded.
func (o *Observer) Finish(end time.Time) (Sample, bool) {
	// Reconcile the raw total before the historical TTFT correction below.
	o.live.Finish(int64(o.completion))
	s := Sample{At: end}
	if o.genMs > 0 {
		s.CompletionTokens = o.completion
		s.GenDuration = msToDuration(o.genMs)
	} else if o.streamed && !o.firstAt.IsZero() && o.completion > 1 {
		// No timing from the backend: the time from the first reply to the
		// end is what the client waited while tokens were produced.
		s.CompletionTokens = o.completion - 1
		s.GenDuration = end.Sub(o.firstAt)
	}
	if o.promptMs > 0 {
		processed := o.prompt
		if o.cached > 0 && o.cached < o.prompt {
			processed = o.prompt - o.cached
		}
		s.PromptTokens = processed
		s.PromptDuration = msToDuration(o.promptMs)
	}
	switch {
	case o.streamed && !o.firstAt.IsZero():
		s.TTFT = o.firstAt.Sub(o.start)
	case !o.streamed && o.promptMs > 0:
		s.TTFT = msToDuration(o.promptMs)
	}
	if s.GenDuration <= 0 && o.output {
		s.Untimed = true
		s.Span = end.Sub(o.start)
		s.UntimedTokens = o.completion
	}
	if !s.Untimed && s.GenDuration <= 0 && s.PromptDuration <= 0 && s.TTFT <= 0 {
		return Sample{}, false
	}
	return s, true
}

// Abandon is Finish for a request that failed or was cancelled. Nothing of it
// is rated, but when it had produced output the history must not show that time
// as idle.
func (o *Observer) Abandon(end time.Time) (Sample, bool) {
	o.live.Finish(0)
	if !o.output {
		return Sample{}, false
	}
	return Sample{At: end, Untimed: true, Span: end.Sub(o.start)}, true
}

func msToDuration(ms float64) time.Duration {
	return time.Duration(ms * float64(time.Millisecond))
}
