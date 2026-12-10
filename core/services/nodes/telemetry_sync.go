package nodes

import (
	"context"
	"fmt"
	"sync/atomic"
	"time"

	"github.com/google/uuid"
	"github.com/mudler/xlog"

	"github.com/mudler/LocalAI/core/services/hosttelemetry"
	"github.com/mudler/LocalAI/core/services/messaging"
)

const (
	// telemetryFlushInterval is how often the queued observations are
	// published. It bounds the message rate, and the delay that the other
	// frontends see is small against the 10 s window of the rates.
	telemetryFlushInterval = 500 * time.Millisecond
	// telemetryBatch is the most observations in one message, which keeps a
	// message at a few kilobytes on either broadcast bus.
	telemetryBatch = 32
	// telemetryQueue bounds the observations that wait for a flush. Beyond it
	// they are dropped for the other frontends: telemetry is for display and
	// must never slow down a request.
	telemetryQueue = 1024
)

type observation struct {
	item messaging.NodeTelemetryItem
	// at is when it was observed, on the clock of the hub. Zero has no age.
	at time.Time
}

// telemetrySync publishes the observations of this process.
type telemetrySync struct {
	origin  string
	bus     messaging.Broadcaster
	queue   chan observation
	dropped atomic.Int64
}

// StartTelemetrySync shares the node telemetry of this process with the other
// frontends on bus until ctx ends: it publishes what this one observes and
// applies what the others publish. A nil bus leaves the telemetry local.
//
// Delivery is at-most-once and there is no replay: a frontend that starts or
// reconnects has no readings and no history for the time before.
func (r *NodeRegistry) StartTelemetrySync(ctx context.Context, bus messaging.Broadcaster) error {
	if bus == nil {
		return nil
	}
	s := &telemetrySync{origin: uuid.NewString(), bus: bus, queue: make(chan observation, telemetryQueue)}
	sub, err := messaging.SubscribeJSON(bus, messaging.SubjectNodeTelemetry, func(ev messaging.NodeTelemetryEvent) {
		// The buses deliver a publish back to its publisher.
		if ev.Origin != s.origin {
			r.applyTelemetry(ev)
		}
	})
	if err != nil {
		return fmt.Errorf("subscribing to %s: %w", messaging.SubjectNodeTelemetry, err)
	}
	r.telemetrySync.Store(s)
	go func() {
		ticker := time.NewTicker(telemetryFlushInterval)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				r.telemetrySync.CompareAndSwap(s, nil)
				if err := sub.Unsubscribe(); err != nil {
					xlog.Debug("Failed to unsubscribe from node telemetry", "error", err)
				}
				return
			case <-ticker.C:
				s.flush(r.Telemetry().Now())
			}
		}
	}()
	return nil
}

// shareTelemetry queues one observation for the other frontends. It never
// blocks.
func (r *NodeRegistry) shareTelemetry(item messaging.NodeTelemetryItem, at time.Time) {
	s := r.telemetrySync.Load()
	if s == nil {
		return
	}
	select {
	case s.queue <- observation{item: item, at: at}:
	default:
		s.dropped.Add(1)
	}
}

// flush publishes what was queued when it was called.
func (s *telemetrySync) flush(now time.Time) {
	if n := s.dropped.Swap(0); n > 0 {
		xlog.Debug("Node telemetry was not shared with the other frontends", "dropped", n)
	}
	for pending := len(s.queue); pending > 0; {
		ev := messaging.NodeTelemetryEvent{Origin: s.origin}
		for range min(pending, telemetryBatch) {
			o := <-s.queue
			if !o.at.IsZero() {
				o.item.AgeMs = max(now.Sub(o.at).Milliseconds(), 0)
			}
			ev.Items = append(ev.Items, o.item)
		}
		pending -= len(ev.Items)
		if err := s.bus.Publish(messaging.SubjectNodeTelemetry, ev); err != nil {
			xlog.Debug("Failed to publish node telemetry", "error", err)
		}
	}
}

// applyTelemetry takes in what another frontend observed. It publishes nothing.
func (r *NodeRegistry) applyTelemetry(ev messaging.NodeTelemetryEvent) {
	hub := r.Telemetry()
	now := hub.Now()
	for _, it := range ev.Items {
		age := time.Duration(it.AgeMs) * time.Millisecond
		if it.NodeID == "" || age < 0 || age > hosttelemetry.HistoryWindow {
			continue
		}
		at := now.Add(-age)
		switch {
		case it.Removed:
			hub.Forget(it.NodeID)
			r.loadHist.forget(it.NodeID)
		case it.Heartbeat != nil:
			r.applyBeat(it.NodeID, it.Heartbeat, at)
			if it.Heartbeat.LoadPercent != nil {
				r.loadHist.add(it.NodeID, *it.Heartbeat.LoadPercent)
			}
		case it.Request != nil:
			q := it.Request
			hub.Record(it.NodeID, q.Model, hosttelemetry.Sample{
				At:               at,
				CompletionTokens: q.CompletionTokens,
				GenDuration:      q.GenDuration,
				PromptTokens:     q.PromptTokens,
				PromptDuration:   q.PromptDuration,
				TTFT:             q.TTFT,
				Untimed:          q.Untimed,
				Span:             q.Span,
				UntimedTokens:    q.UntimedTokens,
			})
		}
	}
}
