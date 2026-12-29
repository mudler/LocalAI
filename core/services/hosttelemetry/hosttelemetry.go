// Package hosttelemetry keeps the live throughput, latency, power and GPU
// readings of a machine that serves models, and a short history of them.
//
// One Hub serves both modes. A single-mode server keeps one entry for its own
// machine. A distributed frontend keeps one entry for each worker.
//
// Every value is optional. A reading that the platform or the backend did not
// give is nil, and it is never estimated: the API leaves it out and the UI
// shows a dash. The one zero that the hub states itself is in the history: the
// machine was observed and generated nothing. The state lives in memory only
// and is empty after a restart; package hosthistory stores sums of it. A Hub
// does not talk to other processes: a distributed frontend feeds it what the
// other frontends observed (see the At variants of the writers).
package hosttelemetry

import (
	"context"
	"fmt"
	"math"
	"slices"
	"sync"
	"time"
)

const (
	// ThroughputWindow is the window of the tokens per second figures.
	ThroughputWindow = 10 * time.Second
	// LatencyWindow is the window of the time to first token figures.
	LatencyWindow = 5 * time.Minute
	// HistoryInterval is the time between two points of the history.
	HistoryInterval = 30 * time.Second
	// HistoryWindow is the longest history that is kept and served.
	HistoryWindow = time.Hour
	// gpuMaxAge is how long a GPU reading stays valid. An older one means the
	// worker stopped reporting, so it is not shown.
	gpuMaxAge = 2 * time.Minute
	// maxSamples bounds the samples that one window keeps.
	maxSamples = 4096
	// historyPoints is the size of the ring: one hour at the history interval.
	historyPoints = int(HistoryWindow / HistoryInterval)
)

// Telemetry is the live reading of one machine. A field that is nil is
// omitted: there is no reading for it.
type Telemetry struct {
	Live *LivePoint `json:"live,omitempty"`
	// TokensPerSecond is the total generation rate of the machine: the
	// requests that run at once add up.
	TokensPerSecond *float64 `json:"tokens_per_second,omitempty"`
	// RequestTokensPerSecond is the mean rate of one request, over the
	// requests that finished in the window. With concurrent requests it is
	// lower than TokensPerSecond.
	RequestTokensPerSecond *float64  `json:"request_tokens_per_second,omitempty"`
	PromptTokensPerSecond  *float64  `json:"prompt_tokens_per_second,omitempty"`
	TTFTP50Ms              *float64  `json:"ttft_p50_ms,omitempty"`
	TTFTP95Ms              *float64  `json:"ttft_p95_ms,omitempty"`
	GPUUtilizationPercent  *float64  `json:"gpu_utilization_percent,omitempty"`
	PowerWatts             *float64  `json:"power_watts,omitempty"`
	GPUTemperatureC        *float64  `json:"gpu_temperature_c,omitempty"`
	SampledAt              time.Time `json:"sampled_at"`
}

// Point is one entry of the history. A value that was not known at that time
// is null. TokensPerSecond is zero for an observed interval with no
// generation, and null when the machine was not observed or a backend that gave
// no generation timing served in it.
type Point struct {
	TS                    time.Time `json:"ts"`
	TokensPerSecond       *float64  `json:"tokens_per_second"`
	PowerWatts            *float64  `json:"power_watts"`
	GPUUtilizationPercent *float64  `json:"gpu_utilization_percent"`
	VRAMUsedPercent       *float64  `json:"vram_used_percent"`
	// RAMUsedPercent is the used share of the system memory, for the machines
	// whose models do not run in a GPU memory of their own.
	RAMUsedPercent *float64 `json:"ram_used_percent"`
	// Untimed says why TokensPerSecond is null: something generated in the
	// interval and its backend gave no generation timing. It tells a machine
	// that cannot be rated from one that was not observed.
	Untimed bool `json:"untimed,omitempty"`
}

// History is the answer of a history endpoint.
type History struct {
	Live            []LivePoint `json:"live,omitempty"`
	IntervalSeconds int         `json:"interval_seconds"`
	Points          []Point     `json:"points"`
	// WindowSeconds is the window the answer covers, which is shorter than
	// the one asked when there is no stored history.
	WindowSeconds int `json:"window_seconds,omitempty"`
	// Stored says that the server keeps history beyond the last hour.
	Stored  bool           `json:"stored"`
	Summary *WindowSummary `json:"summary,omitempty"`
}

// Summary adds up the machines of a cluster. A total is nil when no machine
// reports it.
type Summary struct {
	TotalTokensPerSecond *float64 `json:"total_tokens_per_second,omitempty"`
	TotalPowerWatts      *float64 `json:"total_power_watts,omitempty"`
	// PowerReportingNodes is how many nodes gave a power reading, so a total
	// that misses some nodes can be told from a complete one.
	PowerReportingNodes int `json:"power_reporting_nodes"`
	// Nodes is how many nodes the totals were asked for.
	Nodes int `json:"nodes"`
}

// GPU is one reading of the GPU state of a machine. A nil field is unknown.
type GPU struct {
	UtilizationPercent *float64
	PowerWatts         *float64
	TemperatureC       *float64
}

// Sample is one finished request. A zero duration or count means the backend
// did not report it, and the figures that need it are skipped.
type Sample struct {
	// At is when the request finished.
	At time.Time
	// CompletionTokens were generated in GenDuration.
	CompletionTokens int
	GenDuration      time.Duration
	// PromptTokens were processed in PromptDuration. Tokens that the prompt
	// cache supplied are not counted.
	PromptTokens   int
	PromptDuration time.Duration
	// TTFT is the time to the first token. Zero is unknown.
	TTFT time.Duration
	// Untimed says that the request produced output over the last Span
	// without a generation timing. The history has no rate for that time,
	// instead of calling it idle.
	Untimed bool
	Span    time.Duration
	// UntimedTokens are the tokens of an untimed request, when the backend
	// counted them. They add to the totals of the history, not to a rate.
	UntimedTokens int
}

// rolling keeps the recent samples of one scope.
type rolling struct {
	samples []Sample
}

func (r *rolling) add(s Sample, now time.Time) {
	r.prune(now)
	if len(r.samples) >= maxSamples {
		r.samples = slices.Delete(r.samples, 0, len(r.samples)-maxSamples+1)
	}
	r.samples = append(r.samples, s)
}

func (r *rolling) prune(now time.Time) {
	cut := now.Add(-LatencyWindow)
	i := 0
	for i < len(r.samples) && r.samples[i].At.Before(cut) {
		i++
	}
	if i > 0 {
		r.samples = slices.Delete(r.samples, 0, i)
	}
}

// tokensPerSecond is the generation rate over the last ThroughputWindow.
//
// A request spreads its tokens evenly over the time it spent generating. The
// rate is the tokens that fall inside the window divided by the time in the
// window in which at least one request was generating. So two requests at
// once add up, and an idle gap does not lower the figure. It is nil when no
// request generated in the window.
func (r *rolling) tokensPerSecond(now time.Time) *float64 {
	from := now.Add(-ThroughputWindow)
	var spans []span
	var tokens float64
	for _, s := range r.samples {
		if s.CompletionTokens <= 0 || s.GenDuration <= 0 {
			continue
		}
		end := s.At
		if end.After(now) {
			end = now
		}
		start := s.At.Add(-s.GenDuration)
		a, b := start, end
		if a.Before(from) {
			a = from
		}
		if !b.After(a) {
			continue
		}
		share := float64(b.Sub(a)) / float64(s.GenDuration)
		tokens += float64(s.CompletionTokens) * share
		spans = append(spans, span{a, b})
	}
	if len(spans) == 0 {
		return nil
	}
	slices.SortFunc(spans, func(x, y span) int { return x.a.Compare(y.a) })
	var busy time.Duration
	cur := spans[0]
	for _, sp := range spans[1:] {
		if sp.a.After(cur.b) {
			busy += cur.b.Sub(cur.a)
			cur = sp
			continue
		}
		if sp.b.After(cur.b) {
			cur.b = sp.b
		}
	}
	busy += cur.b.Sub(cur.a)
	if busy <= 0 {
		return nil
	}
	v := tokens / busy.Seconds()
	return &v
}

// requestTokensPerSecond is the mean generation rate of one request, over the
// requests that finished in the last ThroughputWindow. Unlike tokensPerSecond
// it does not add up requests that ran at once.
func (r *rolling) requestTokensPerSecond(now time.Time) *float64 {
	from := now.Add(-ThroughputWindow)
	var sum float64
	var n int
	for _, s := range r.samples {
		if s.At.Before(from) || s.CompletionTokens <= 0 || s.GenDuration <= 0 {
			continue
		}
		sum += float64(s.CompletionTokens) / s.GenDuration.Seconds()
		n++
	}
	if n == 0 {
		return nil
	}
	v := sum / float64(n)
	return &v
}

// promptTokensPerSecond is the prompt processing rate of the requests that
// finished in the last ThroughputWindow.
func (r *rolling) promptTokensPerSecond(now time.Time) *float64 {
	from := now.Add(-ThroughputWindow)
	var tokens float64
	var dur time.Duration
	for _, s := range r.samples {
		if s.At.Before(from) || s.PromptTokens <= 0 || s.PromptDuration <= 0 {
			continue
		}
		tokens += float64(s.PromptTokens)
		dur += s.PromptDuration
	}
	if dur <= 0 {
		return nil
	}
	v := tokens / dur.Seconds()
	return &v
}

// ttft returns the 50th and 95th percentile of the time to first token, in
// milliseconds, over the last LatencyWindow.
func (r *rolling) ttft(now time.Time) (p50, p95 *float64) {
	from := now.Add(-LatencyWindow)
	var ms []float64
	for _, s := range r.samples {
		if s.At.Before(from) || s.TTFT <= 0 {
			continue
		}
		ms = append(ms, float64(s.TTFT)/float64(time.Millisecond))
	}
	if len(ms) == 0 {
		return nil, nil
	}
	slices.Sort(ms)
	a, b := nearestRank(ms, 50), nearestRank(ms, 95)
	return &a, &b
}

// nearestRank is the percentile of sorted values by the nearest-rank method.
func nearestRank(sorted []float64, p float64) float64 {
	rank := int(math.Ceil(p / 100 * float64(len(sorted))))
	return sorted[min(max(rank, 1), len(sorted))-1]
}

// maxBusySpans bounds the busy time that one history point tracks.
const maxBusySpans = 512

// span is a time range in which at least one request was generating.
type span struct{ a, b time.Time }

// mean averages the readings of one history point.
type mean struct {
	sum, max float64
	n        int
}

func (m *mean) add(v *float64) {
	if v != nil {
		if m.n == 0 || *v > m.max {
			m.max = *v
		}
		m.sum += *v
		m.n++
	}
}

func (m mean) value() *float64 {
	if m.n == 0 {
		return nil
	}
	v := m.sum / float64(m.n)
	return &v
}

// bucket collects everything of one history interval. Intervals are aligned to
// the wall clock, so that two processes that are given the same observations
// make the same points, whatever order the observations arrive in.
type bucket struct {
	used bool
	idx  int64
	// seen says that the machine was observed in the interval, and untimed
	// that something generated in it that cannot be rated.
	seen, untimed bool
	// tokens were generated in the busy time.
	tokens float64
	busy   []span // sorted and disjoint

	power, util, vram, ram mean

	// untimedTokens, contributions (requests that generated in the interval)
	// and requests are only read by the stored history (stats.go).
	untimedTokens float64
	contributions int64
	requests      *requestStats
}

// addBusy merges one range into the busy time.
func (b *bucket) addBusy(s span) {
	i := 0
	for i < len(b.busy) && b.busy[i].b.Before(s.a) {
		i++
	}
	j := i
	for j < len(b.busy) && !b.busy[j].a.After(s.b) {
		if b.busy[j].a.Before(s.a) {
			s.a = b.busy[j].a
		}
		if b.busy[j].b.After(s.b) {
			s.b = b.busy[j].b
		}
		j++
	}
	// A full list joins the new range to a neighbour rather than grow.
	if i == j && len(b.busy) >= maxBusySpans {
		if i == len(b.busy) {
			b.busy[i-1].b = s.b
		} else {
			b.busy[i].a = s.a
		}
		return
	}
	b.busy = slices.Replace(b.busy, i, j, s)
}

func (b *bucket) point() Point {
	p := Point{
		TS:                    bucketStart(b.idx + 1),
		PowerWatts:            b.power.value(),
		GPUUtilizationPercent: b.util.value(),
		VRAMUsedPercent:       b.vram.value(),
		RAMUsedPercent:        b.ram.value(),
	}
	var busy time.Duration
	for _, s := range b.busy {
		busy += s.b.Sub(s.a)
	}
	switch {
	case busy > 0:
		v := b.tokens / busy.Seconds()
		p.TokensPerSecond = &v
	case b.untimed:
		p.Untimed = true
	case b.seen:
		p.TokensPerSecond = new(float64)
	}
	return p
}

func bucketIndex(t time.Time) int64 { return t.UnixNano() / int64(HistoryInterval) }

func bucketStart(idx int64) time.Time {
	return time.Unix(0, idx*int64(HistoryInterval)).UTC()
}

// ringSize holds the closed points of the history and the one still open.
const ringSize = int64(historyPoints + 1)

type entry struct {
	all     rolling
	models  map[string]*rolling
	gpu     GPU
	gpuAt   time.Time
	buckets [historyPoints + 1]bucket
}

// bucket returns the history bucket of idx, or nil when idx is older than the
// history that is kept at current.
func (e *entry) bucket(idx, current int64) *bucket {
	idx = min(idx, current) // a clock ahead of ours writes into the open point
	if idx < current-int64(historyPoints) {
		return nil
	}
	b := &e.buckets[idx%ringSize]
	if !b.used || b.idx != idx {
		*b = bucket{used: true, idx: idx}
	}
	return b
}

// spread gives each history interval that a request generated in its share of
// the tokens and of the busy time. A request is known only when it finishes, so
// this also completes points that are already closed.
func (e *entry) spread(s Sample, now time.Time) {
	timed := s.CompletionTokens > 0 && s.GenDuration > 0
	dur := s.GenDuration
	if !timed {
		if !s.Untimed {
			return
		}
		dur = max(s.Span, time.Nanosecond)
	}
	current := bucketIndex(now)
	start, end := s.At.Add(-dur), s.At
	if end.After(now) {
		end = now
	}
	first := max(bucketIndex(start), current-int64(historyPoints))
	for idx := first; idx <= bucketIndex(end); idx++ {
		a, b := bucketStart(idx), bucketStart(idx+1)
		if start.After(a) {
			a = start
		}
		if end.Before(b) {
			b = end
		}
		if !b.After(a) {
			continue
		}
		bk := e.bucket(idx, current)
		switch {
		case bk == nil:
		case !timed:
			bk.untimed = true
			bk.contributions++
			bk.untimedTokens += float64(s.UntimedTokens) * float64(b.Sub(a)) / float64(dur)
		default:
			bk.tokens += float64(s.CompletionTokens) * float64(b.Sub(a)) / float64(s.GenDuration)
			bk.contributions++
			bk.addBusy(span{a, b})
		}
	}
}

// Hub keeps the telemetry of any number of machines, keyed by an ID chosen by
// the caller. The zero value is not ready: use New. It is safe for concurrent
// use.
type Hub struct {
	live    liveState
	mu      sync.Mutex
	now     func() time.Time
	entries map[string]*entry
}

// New returns an empty hub.
func New() *Hub { return NewWithClock(time.Now) }

// NewWithClock returns an empty hub that reads the time from now. Tests use
// it.
func NewWithClock(now func() time.Time) *Hub {
	h := &Hub{now: now, entries: make(map[string]*entry)}
	h.live.init(now())
	return h
}

func (h *Hub) entry(id string) *entry {
	e := h.entries[id]
	if e == nil {
		e = &entry{models: make(map[string]*rolling)}
		h.entries[id] = e
	}
	return e
}

// Now is the time of the clock of the hub.
func (h *Hub) Now() time.Time { return h.now() }

// Record adds one finished request of a model on a machine.
func (h *Hub) Record(id, model string, s Sample) {
	h.mu.Lock()
	defer h.mu.Unlock()
	now := h.now()
	if s.At.IsZero() {
		s.At = now
	}
	e := h.entry(id)
	e.spread(s, now)
	current := bucketIndex(now)
	if b := e.bucket(bucketIndex(s.At), current); b != nil {
		b.finished(s)
	}
	// A sample with no figure only concerns the history.
	if s.GenDuration <= 0 && s.PromptDuration <= 0 && s.TTFT <= 0 {
		return
	}
	e.all.add(s, now)
	m := e.models[model]
	if m == nil {
		m = &rolling{}
		e.models[model] = m
	}
	m.add(s, now)
	// A model that has not served for the whole latency window leaves no
	// trace, so the map is bounded by the models in use.
	for name, r := range e.models {
		r.prune(now)
		if len(r.samples) == 0 {
			delete(e.models, name)
		}
	}
}

// SetGPU stores a GPU reading taken now. A reading with no value is ignored, so
// a platform that reports nothing never creates an entry.
func (h *Hub) SetGPU(id string, g GPU) { h.SetGPUAt(id, g, h.now()) }

// SetGPUAt is SetGPU for a reading taken at the given time.
func (h *Hub) SetGPUAt(id string, g GPU, at time.Time) {
	if g.UtilizationPercent == nil && g.PowerWatts == nil && g.TemperatureC == nil {
		return
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	e := h.entry(id)
	// A reading that arrives late must not replace a newer one.
	if !at.Before(e.gpuAt) {
		e.gpu = g
		e.gpuAt = at
	}
	if b := e.bucket(bucketIndex(at), bucketIndex(h.now())); b != nil {
		b.seen = true
		b.power.add(g.PowerWatts)
		b.util.add(g.UtilizationPercent)
	}
}

// SetRAMAt adds the used share of the system memory, read at the given time, to
// the history. A nil reading is ignored.
func (h *Hub) SetRAMAt(id string, usedPercent *float64, at time.Time) {
	if usedPercent == nil {
		return
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	if b := h.entry(id).bucket(bucketIndex(at), bucketIndex(h.now())); b != nil {
		b.seen = true
		b.ram.add(usedPercent)
	}
}

// ModelTTFTP50Ms is the median time to first token of one model on a machine
// over the last LatencyWindow, or nil when no request gave one.
func (h *Hub) ModelTTFTP50Ms(id, model string) *float64 {
	h.mu.Lock()
	defer h.mu.Unlock()
	e := h.entries[id]
	if e == nil || e.models[model] == nil {
		return nil
	}
	p50, _ := e.models[model].ttft(h.now())
	return p50
}

// ModelTokensPerSecond is the generation rate of one model on a machine, or
// nil when it did not generate in the last ThroughputWindow.
func (h *Hub) ModelTokensPerSecond(id, model string) *float64 {
	h.mu.Lock()
	defer h.mu.Unlock()
	e := h.entries[id]
	if e == nil || e.models[model] == nil {
		return nil
	}
	return e.models[model].tokensPerSecond(h.now())
}

// Telemetry returns the live reading of a machine, or nil when no field has a
// value.
func (h *Hub) Telemetry(id string) *Telemetry {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.telemetryLocked(id)
}

func (h *Hub) telemetryLocked(id string) *Telemetry {
	e := h.entries[id]
	if e == nil {
		return nil
	}
	now := h.now()
	t := &Telemetry{
		TokensPerSecond:        e.all.tokensPerSecond(now),
		RequestTokensPerSecond: e.all.requestTokensPerSecond(now),
		PromptTokensPerSecond:  e.all.promptTokensPerSecond(now),
	}
	t.TTFTP50Ms, t.TTFTP95Ms = e.all.ttft(now)
	var newest time.Time
	for _, s := range e.all.samples {
		if s.At.After(newest) && !s.At.Before(now.Add(-LatencyWindow)) {
			newest = s.At
		}
	}
	if !e.gpuAt.IsZero() && now.Sub(e.gpuAt) <= gpuMaxAge {
		t.GPUUtilizationPercent = e.gpu.UtilizationPercent
		t.PowerWatts = e.gpu.PowerWatts
		t.GPUTemperatureC = e.gpu.TemperatureC
		if e.gpuAt.After(newest) {
			newest = e.gpuAt
		}
	}
	if t.TokensPerSecond == nil && t.PromptTokensPerSecond == nil && t.TTFTP50Ms == nil &&
		t.GPUUtilizationPercent == nil && t.PowerWatts == nil && t.GPUTemperatureC == nil {
		return nil
	}
	t.SampledAt = newest
	return t
}

// Tick says that the machine is present now, so that its history has a point
// for this interval even when it is idle. vramUsedPercent is nil when unknown.
// Call it on every heartbeat or timer tick.
func (h *Hub) Tick(id string, vramUsedPercent *float64) { h.TickAt(id, vramUsedPercent, h.now()) }

// TickAt is Tick for a machine that was seen at the given time.
func (h *Hub) TickAt(id string, vramUsedPercent *float64, at time.Time) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if b := h.entry(id).bucket(bucketIndex(at), bucketIndex(h.now())); b != nil {
		b.seen = true
		b.vram.add(vramUsedPercent)
	}
}

// ClampWindow limits a history window to HistoryWindow. A window of zero or
// less is not valid and gives false.
func ClampWindow(d time.Duration) (time.Duration, bool) {
	if d <= 0 {
		return 0, false
	}
	return min(d, HistoryWindow), true
}

// History returns the points of the last window, oldest first. The window is
// clamped to HistoryWindow. A machine without points gets an empty list.
//
// A point covers one whole HistoryInterval and is stamped with its end. The
// interval that is still running has no point yet. The tokens per second of a
// point is the tokens generated in the interval divided by the time in it in
// which at least one request was generating, zero when nothing generated while
// the machine was observed; the other values are the average of the readings of
// the interval. A request is rated when it finishes, so the points of a running
// one read zero until then.
func (h *Hub) History(id string, window time.Duration) History {
	window, ok := ClampWindow(window)
	if !ok {
		window = HistoryWindow
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	out := History{IntervalSeconds: int(HistoryInterval / time.Second), Points: []Point{}}
	e := h.entries[id]
	if e == nil {
		return out
	}
	now := h.now()
	current := bucketIndex(now)
	from := now.Add(-window)
	for idx := current - int64(historyPoints); idx < current; idx++ {
		b := &e.buckets[idx%ringSize]
		if !b.used || b.idx != idx || bucketStart(idx+1).Before(from) {
			continue
		}
		out.Points = append(out.Points, b.point())
	}
	return out
}

// Forget drops everything kept for a machine.
func (h *Hub) Forget(id string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	delete(h.entries, id)
}

// Add joins the totals of two sets of machines.
func (s Summary) Add(o Summary) Summary {
	sum := func(a, b *float64) *float64 {
		if a == nil {
			return b
		}
		if b == nil {
			return a
		}
		v := *a + *b
		return &v
	}
	return Summary{
		Nodes:                s.Nodes + o.Nodes,
		TotalTokensPerSecond: sum(s.TotalTokensPerSecond, o.TotalTokensPerSecond),
		TotalPowerWatts:      sum(s.TotalPowerWatts, o.TotalPowerWatts),
		PowerReportingNodes:  s.PowerReportingNodes + o.PowerReportingNodes,
	}
}

// Summarize adds up the given machines.
func (h *Hub) Summarize(ids []string) Summary {
	h.mu.Lock()
	defer h.mu.Unlock()
	s := Summary{Nodes: len(ids)}
	var tps, watts float64
	var haveTPS bool
	for _, id := range ids {
		t := h.telemetryLocked(id)
		if t == nil {
			continue
		}
		if t.TokensPerSecond != nil {
			tps += *t.TokensPerSecond
			haveTPS = true
		}
		if t.PowerWatts != nil {
			watts += *t.PowerWatts
			s.PowerReportingNodes++
		}
	}
	if haveTPS {
		s.TotalTokensPerSecond = &tps
	}
	if s.PowerReportingNodes > 0 {
		s.TotalPowerWatts = &watts
	}
	return s
}

// ParseWindow reads the window parameter of a history request: a Go duration
// such as "15m" or "1h". An empty value is HistoryWindow. A longer window is
// clamped to HistoryWindow. A value that is not a duration, or that is zero or
// negative, gives an error.
func ParseWindow(s string) (time.Duration, error) {
	if s == "" {
		return HistoryWindow, nil
	}
	d, err := time.ParseDuration(s)
	if err != nil {
		return 0, fmt.Errorf("window must be a duration such as 15m or 1h: %w", err)
	}
	w, ok := ClampWindow(d)
	if !ok {
		return 0, fmt.Errorf("window must be longer than zero")
	}
	return w, nil
}

// LocalID is the ID of the machine that runs this process, in the hub of
// Local.
const LocalID = "local"

var (
	localOnce sync.Once
	localHub  *Hub
)

// Local returns the hub of the machine that runs this process. A single-mode
// server measures its own requests into it and the local sampler feeds it the
// GPU readings. A distributed frontend does not use it for worker nodes: it
// keeps one hub in its node registry.
func Local() *Hub {
	localOnce.Do(func() { localHub = New() })
	return localHub
}

// Sources are the readings that RunSampler asks for. A nil function, or a
// function that returns nil, means the platform has no such reading.
type Sources struct {
	GPU             func() GPU
	VRAMUsedPercent func() *float64
	RAMUsedPercent  func() *float64
}

// RunSampler feeds one machine of the hub until ctx ends: every interval it
// stores the GPU reading and marks the machine as present. It is for
// a machine that nothing else reports on, such as the host of a single-mode
// server.
func (h *Hub) RunSampler(ctx context.Context, id string, interval time.Duration, src Sources) {
	tick := func() {
		if src.GPU != nil {
			h.SetGPU(id, src.GPU())
		}
		var vram *float64
		if src.VRAMUsedPercent != nil {
			vram = src.VRAMUsedPercent()
		}
		h.Tick(id, vram)
		if src.RAMUsedPercent != nil {
			h.SetRAMAt(id, src.RAMUsedPercent(), h.now())
		}
	}
	tick()
	t := time.NewTicker(interval)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			tick()
		}
	}
}
