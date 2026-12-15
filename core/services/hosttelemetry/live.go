// SPDX-License-Identifier: MIT

package hosttelemetry

import (
	"math"
	"sync"
	"time"
)

const (
	liveWindow     = int64(ThroughputWindow / time.Second)
	livePoints     = 60
	liveRing       = livePoints + liveWindow
	maxLiveStreams = 4096
	maxLiveScopes  = 1024
	maxLivePeers   = 128
	maxLiveAge     = 3
	maxLiveTokens  = math.MaxInt32
)

// LivePoint is a wall-clock rate and the counts at the end of its window.
// Null rates distinguish gaps from observed idle time.
type LivePoint struct {
	AsOf          time.Time `json:"as_of"`
	WindowSeconds int       `json:"window_seconds"`
	OutputTPS     *float64  `json:"output_tps"`
	PerStreamTPS  *float64  `json:"per_stream_tps"`
	Generating    *int      `json:"generating"`
	InFlight      *int      `json:"in_flight"`
	Coverage      string    `json:"coverage" enums:"complete,warming,partial,unavailable"`
	streamSeconds float64
}

// LiveBatch replaces one frontend's contribution to [End-1, End).
// An empty set of rows is a heartbeat, not a missing observation.
type LiveBatch struct {
	Origin     string    `json:"origin"`
	End        int64     `json:"end"`
	Incomplete bool      `json:"incomplete,omitempty"`
	Rows       []LiveRow `json:"rows,omitempty"`
}

type LiveRow struct {
	Node  string `json:"node"`
	Model string `json:"model"`
	LiveCounters
}

type LiveCounters struct {
	Tokens       int64         `json:"tokens,omitempty"`
	Duration     time.Duration `json:"duration_ns,omitempty"`
	Generating   int           `json:"generating,omitempty"`
	InFlight     int           `json:"in_flight,omitempty"`
	Unmetered    bool          `json:"unmetered,omitempty"`
	UnknownCount bool          `json:"unknown_count,omitempty"`
}

func (v *LiveCounters) count(delta int64) {
	if delta > maxLiveTokens-v.Tokens {
		v.Unmetered = true
		return
	}
	v.Tokens += delta
}

func (v *LiveCounters) add(other LiveCounters) {
	v.Tokens += other.Tokens
	v.Duration += other.Duration
	v.Generating += other.Generating
	v.InFlight += other.InFlight
	v.Unmetered = v.Unmetered || other.Unmetered
	v.UnknownCount = v.UnknownCount || other.UnknownCount
}

type scope struct{ node, model string }

type accumulator struct {
	LiveCounters
	unknown, unary int
}

type liveSecond struct {
	end        int64
	local      map[scope]LiveCounters
	incomplete bool
	expected   map[string]bool
	remote     map[string]map[scope]LiveCounters
	size       int
	workers    map[string]LiveCounters
}

type liveState struct {
	mu             sync.Mutex
	start, current int64
	open           map[scope]*accumulator
	active, excess int
	overflow       bool
	seconds        [liveRing]liveSecond
	peers          map[string]bool
	membershipAt   int64
	latest         map[string]int64
}

func (l *liveState) init(now time.Time) {
	l.current = now.Unix()
	l.start = l.current
	if now.Nanosecond() != 0 {
		l.start++
	}
	l.open = make(map[scope]*accumulator)
	l.peers = map[string]bool{}
	l.membershipAt = l.current
	l.latest = make(map[string]int64)
}

func (l *liveState) second(end int64) *liveSecond {
	return &l.seconds[(end%liveRing+liveRing)%liveRing]
}

// advance seals whole seconds lazily. Active counts carry over even if a
// stream stalls. Work after a long idle period is bounded by the ring size.
func (l *liveState) advance(now time.Time) {
	end := now.Unix()
	if end-l.current > liveRing {
		l.seal()
		l.current = end - liveRing
	}
	for l.current < end {
		l.seal()
	}
}

func (l *liveState) seal() {
	l.current++
	for peer, end := range l.latest {
		if end <= l.current-maxLiveAge {
			delete(l.latest, peer)
		}
	}
	b := l.second(l.current)
	*b = liveSecond{end: l.current, expected: l.peers, incomplete: l.overflow || l.excess > 0}
	l.overflow = false
	if len(l.open) == 0 {
		return
	}
	b.local = make(map[scope]LiveCounters, len(l.open))
	for k, v := range l.open {
		row := v.LiveCounters
		// Each stream still generating contributes a whole second minus
		// the offset already subtracted on first output.
		row.Duration += time.Duration(row.Generating) * time.Second
		row.Unmetered = row.Unmetered || v.unknown > 0 || v.unary > 0
		b.local[k] = row
		if v.InFlight == 0 {
			delete(l.open, k)
			continue
		}
		v.LiveCounters = LiveCounters{InFlight: row.InFlight, Generating: row.Generating, UnknownCount: v.unary > 0}
	}
}

// LiveStream belongs to the inference observer. The hub retains only
// counters per worker and model, never a request ID or its output.
type LiveStream struct {
	hub                                 *Hub
	key                                 scope
	high                                int64
	generating, finished, excess, unary bool
}

func (h *Hub) StartLive(id, model string) *LiveStream {
	s := &LiveStream{hub: h, key: scope{id, model}}
	l := &h.live
	l.mu.Lock()
	defer l.mu.Unlock()
	now := h.now()
	l.advance(now)
	v := l.open[s.key]
	if l.active >= maxLiveStreams || (v == nil && len(l.open) >= maxLiveScopes) || len(id) > 256 || len(model) > 512 {
		l.excess++
		l.overflow = true
		s.excess = true
		return s
	}
	if v == nil {
		v = &accumulator{}
		l.open[s.key] = v
	}
	l.active++
	v.InFlight++
	l.boundary(s.key, now, v)
	return s
}

// Counts are instantaneous, whereas deltas belong to the second of receipt.
// A stream that closes exactly at the boundary contributes time but no count.
func (l *liveState) boundary(k scope, now time.Time, v *accumulator) {
	if now.Nanosecond() != 0 {
		return
	}
	b := l.second(now.Unix())
	if b.end != now.Unix() || b.end <= l.start {
		return
	}
	if b.local == nil {
		b.local = make(map[scope]LiveCounters)
	}
	b.workers = nil
	row := b.local[k]
	row.InFlight, row.Generating = v.InFlight, v.Generating
	row.UnknownCount = v.unary > 0
	b.local[k] = row
}

// Unobservable marks a call that only returns a final reply. Until it
// returns we cannot tell whether it is still processing the prompt.
func (s *LiveStream) Unobservable() {
	if s == nil || s.excess {
		return
	}
	l := &s.hub.live
	l.mu.Lock()
	defer l.mu.Unlock()
	if s.finished || s.generating || s.unary {
		return
	}
	now := s.hub.now()
	l.advance(now)
	s.unary = true
	v := l.open[s.key]
	v.unary++
	v.Unmetered, v.UnknownCount = true, true
	l.boundary(s.key, now, v)
}

// Observe consumes a cumulative counter, independent of visible output.
// Zero means this reply carried no incremental counter.
func (s *LiveStream) Observe(progress int64, output bool) {
	if s == nil || s.excess {
		return
	}
	l := &s.hub.live
	l.mu.Lock()
	defer l.mu.Unlock()
	if s.finished || s.unary || (progress <= s.high && (s.generating || !output)) {
		return
	}
	now := s.hub.now()
	l.advance(now)
	v := l.open[s.key]
	if !s.generating {
		s.generating = true
		v.Generating++
		v.Duration -= time.Duration(now.Nanosecond())
		if progress <= 0 {
			v.unknown++
			v.Unmetered = true
		}
		l.boundary(s.key, now, v)
	} else if s.high == 0 && progress > 0 {
		v.unknown--
	}
	if progress > s.high {
		v.count(progress - s.high)
		s.high = progress
	}
}

// Finish releases the stream on success, cancellation or failure. A missing
// final count leaves delivered tokens intact. Final-only usage cannot locate
// those tokens in time, so it only marks an interval as unmeasured.
func (s *LiveStream) Finish(finalTokens int64) {
	if s == nil {
		return
	}
	l := &s.hub.live
	l.mu.Lock()
	defer l.mu.Unlock()
	if s.finished {
		return
	}
	s.finished = true
	now := s.hub.now()
	l.advance(now)
	if s.excess {
		l.excess--
		return
	}
	l.active--
	v := l.open[s.key]
	v.InFlight--
	if (s.unary || (s.generating && s.high == 0)) && now.Nanosecond() != 0 {
		v.Unmetered = true
	}
	if s.unary {
		v.unary--
		v.UnknownCount = v.unary > 0
	}
	if s.generating {
		v.Generating--
		v.Duration += time.Duration(now.Nanosecond())
		if s.high == 0 {
			v.unknown--
		}
	}
	if finalTokens > 0 {
		switch {
		case s.high == 0:
			// Visible output or a unary call already marked the affected
			// intervals. Do not mark the next idle second at a boundary.
			if !s.generating && !s.unary {
				v.Unmetered = true
			}
		case finalTokens < s.high:
			v.Unmetered = true
		default:
			v.count(finalTokens - s.high)
		}
	}
	l.boundary(s.key, now, v)
}

// LiveBatch takes a snapshot before publication. No transport operation
// holds the lock that the inference observers use.
func (h *Hub) LiveBatch(origin string) LiveBatch {
	l := &h.live
	l.mu.Lock()
	defer l.mu.Unlock()
	l.advance(h.now())
	b := l.second(l.current)
	out := LiveBatch{Origin: origin, End: l.current, Incomplete: b.incomplete || l.current <= l.start}
	for k, row := range b.local {
		out.Rows = append(out.Rows, LiveRow{Node: k.node, Model: k.model, LiveCounters: row})
	}
	return out
}

// SetLivePeers records the other frontend IDs from cluster membership.
// A failed membership lookup (nil) must not turn a partition into idle time.
func (h *Hub) SetLivePeers(ids []string) {
	l := &h.live
	l.mu.Lock()
	defer l.mu.Unlock()
	l.advance(h.now())
	var peers map[string]bool
	if ids != nil && len(ids) <= maxLivePeers {
		peers = make(map[string]bool, len(ids))
		for _, id := range ids {
			peers[id] = true
		}
	}
	// The membership snapshot has no join timestamp. A new member could
	// have served requests at any time since the previous lookup, even
	// when its first broadcast was lost. Keep the local batch publishable.
	for id := range peers {
		if !l.peers[id] {
			for end := max(l.membershipAt+1, l.current-liveRing+1); end <= l.current; end++ {
				l.second(end).expected = nil
			}
			break
		}
	}
	l.membershipAt = l.current
	l.peers = peers
	for id := range l.latest {
		if !peers[id] {
			delete(l.latest, id)
		}
	}
}

// MergeLive replaces duplicates. A late packet cannot revive a lost
// frontend. Only an immutable bucket, never an old active count, survives.
func (h *Hub) MergeLive(batch LiveBatch) {
	l := &h.live
	l.mu.Lock()
	defer l.mu.Unlock()
	l.advance(h.now())
	if batch.End > l.current || batch.End <= l.current-maxLiveAge || batch.End < l.latest[batch.Origin] {
		return
	}
	b := l.second(batch.End)
	if b.end != batch.End || batch.Origin == "" {
		return
	}
	if !b.expected[batch.Origin] {
		// A broadcast can outrun the membership lookup. Its counters are
		// unverified, but we can no longer claim complete coverage.
		b.expected = nil
		return
	}
	if !l.peers[batch.Origin] {
		return
	}
	l.latest[batch.Origin] = batch.End
	b.workers = nil
	b.size -= len(b.remote[batch.Origin])
	delete(b.remote, batch.Origin)
	if batch.Incomplete || len(batch.Rows) > maxLiveScopes || b.size+len(batch.Rows) > maxLiveStreams {
		return
	}
	rows := make(map[scope]LiveCounters, len(batch.Rows))
	for _, row := range batch.Rows {
		if row.Node == "" || len(row.Node) > 256 || len(row.Model) > 512 ||
			row.Tokens < 0 || row.Tokens > maxLiveTokens ||
			row.Duration < 0 || row.Duration > maxLiveStreams*time.Second ||
			row.InFlight < 0 || row.InFlight > maxLiveStreams ||
			row.Generating < 0 || row.Generating > row.InFlight {
			return
		}
		rows[scope{row.Node, row.Model}] = row.LiveCounters
	}
	if b.remote == nil {
		b.remote = make(map[string]map[scope]LiveCounters)
	}
	b.remote[batch.Origin] = rows
	b.size += len(rows)
}

// A worker list and a minute of overlapping windows read each second
// repeatedly. Fold the worker totals once, invalidating them on replacement.
func (b *liveSecond) counters(key scope) LiveCounters {
	if key.model != "" {
		total := b.local[key]
		for _, rows := range b.remote {
			total.add(rows[key])
		}
		return total
	}
	if b.workers == nil {
		b.workers = make(map[string]LiveCounters)
		fold := func(rows map[scope]LiveCounters) {
			for k, row := range rows {
				total := b.workers[k.node]
				total.add(row)
				b.workers[k.node] = total
			}
		}
		fold(b.local)
		for _, rows := range b.remote {
			fold(rows)
		}
	}
	return b.workers[key.node]
}

func (l *liveState) point(key scope, end int64) LivePoint {
	p := LivePoint{AsOf: time.Unix(end, 0).UTC(), WindowSeconds: int(liveWindow), Coverage: "complete"}
	var tokens int64
	var duration time.Duration
	for i := end - liveWindow + 1; i <= end; i++ {
		b := l.second(i)
		if i <= l.start || b.end != i {
			p.Coverage = "warming"
			continue
		}
		if b.incomplete || b.expected == nil || len(b.expected) != len(b.remote) {
			p.Coverage = "partial"
			continue
		}
		v := b.counters(key)
		if i == end {
			p.InFlight = &v.InFlight
			if !v.UnknownCount {
				p.Generating = &v.Generating
			}
		}
		if v.Unmetered {
			p.Coverage = "unavailable"
		}
		tokens += v.Tokens
		duration += v.Duration
	}
	if p.Coverage == "complete" {
		total := float64(tokens) / float64(liveWindow)
		p.OutputTPS = &total
		p.streamSeconds = duration.Seconds()
		if p.streamSeconds > 0 {
			mean := float64(tokens) / p.streamSeconds
			p.PerStreamTPS = &mean
		}
	}
	return p
}

// Allow one second for peer publication. Only the newest second can be
// unsettled. Older missing batches must appear as gaps.
func (l *liveState) settled() int64 {
	b := l.second(l.current)
	if len(b.expected) > len(b.remote) {
		return l.current - 1
	}
	return l.current
}

// Live returns a model's live reading or, with an empty model, a worker's.
func (h *Hub) Live(id, model string) *LivePoint {
	l := &h.live
	l.mu.Lock()
	defer l.mu.Unlock()
	l.advance(h.now())
	p := l.point(scope{id, model}, l.settled())
	return &p
}

func (h *Hub) LiveHistory(id string) []LivePoint {
	l := &h.live
	l.mu.Lock()
	defer l.mu.Unlock()
	l.advance(h.now())
	out := make([]LivePoint, 0, livePoints)
	last := l.settled()
	for end := last - livePoints + 1; end <= last; end++ {
		out = append(out, l.point(scope{node: id}, end))
	}
	return out
}

// LiveTelemetry adds the current wall-clock reading even when no historical
// measurements or GPU counters are available.
func (h *Hub) LiveTelemetry(id string) *Telemetry {
	t := h.Telemetry(id)
	if t == nil {
		t = &Telemetry{}
	}
	t.Live = h.Live(id, "")
	if t.SampledAt.IsZero() {
		t.SampledAt = t.Live.AsOf
	}
	return t
}

// SumLive combines model readings from distinct workers in one frontend.
// Reuse the measured stream time, including streams that produced zero
// tokens. A mean of worker speeds would give small workers too much weight.
func SumLive(workers map[string]*LivePoint) *LivePoint {
	var out *LivePoint
	var generating, inFlight int
	var total float64
	complete, knownCount, knownFlight := true, true, true
	for _, p := range workers {
		if p == nil {
			complete, knownCount, knownFlight = false, false, false
			continue
		}
		if out == nil {
			out = &LivePoint{AsOf: p.AsOf, WindowSeconds: p.WindowSeconds, Coverage: p.Coverage}
		}
		if !p.AsOf.Equal(out.AsOf) || p.WindowSeconds != out.WindowSeconds {
			complete, knownCount, knownFlight = false, false, false
		}
		if p.OutputTPS == nil {
			complete = false
		} else {
			total += *p.OutputTPS
			out.streamSeconds += p.streamSeconds
		}
		if p.Generating == nil {
			knownCount = false
		} else {
			generating += *p.Generating
		}
		if p.InFlight == nil {
			knownFlight = false
		} else {
			inFlight += *p.InFlight
		}
	}
	if out == nil {
		return nil
	}
	if knownCount {
		out.Generating = &generating
	}
	if knownFlight {
		out.InFlight = &inFlight
	}
	if complete {
		out.OutputTPS = &total
		if out.streamSeconds > 0 {
			mean := total * float64(out.WindowSeconds) / out.streamSeconds
			out.PerStreamTPS = &mean
		}
	} else if len(workers) > 1 {
		out.Coverage = "partial"
	}
	return out
}
