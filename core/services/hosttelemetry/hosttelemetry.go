// Package hosttelemetry keeps the live throughput, latency, power and GPU
// readings of a machine that serves models, and a short history of them.
//
// One Hub serves both modes. A single-mode server keeps one entry for its own
// machine. A distributed frontend keeps one entry for each worker.
//
// Every value is optional. A reading that the platform or the backend did not
// give is nil, and it is never estimated: the API leaves it out and the UI
// shows a dash. The state lives in memory only. It is empty after a restart
// and it is not shared between frontends.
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
	TokensPerSecond       *float64  `json:"tokens_per_second,omitempty"`
	PromptTokensPerSecond *float64  `json:"prompt_tokens_per_second,omitempty"`
	TTFTP50Ms             *float64  `json:"ttft_p50_ms,omitempty"`
	TTFTP95Ms             *float64  `json:"ttft_p95_ms,omitempty"`
	GPUUtilizationPercent *float64  `json:"gpu_utilization_percent,omitempty"`
	PowerWatts            *float64  `json:"power_watts,omitempty"`
	GPUTemperatureC       *float64  `json:"gpu_temperature_c,omitempty"`
	SampledAt             time.Time `json:"sampled_at"`
}

// Point is one entry of the history. A value that was not known at that time
// is null.
type Point struct {
	TS                    time.Time `json:"ts"`
	TokensPerSecond       *float64  `json:"tokens_per_second"`
	PowerWatts            *float64  `json:"power_watts"`
	GPUUtilizationPercent *float64  `json:"gpu_utilization_percent"`
	VRAMUsedPercent       *float64  `json:"vram_used_percent"`
}

// History is the answer of a history endpoint.
type History struct {
	IntervalSeconds int     `json:"interval_seconds"`
	Points          []Point `json:"points"`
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
	type span struct{ a, b time.Time }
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

// ring is a fixed-size ring of history points, oldest overwritten first.
type ring struct {
	points [historyPoints]Point
	next   int
	count  int
}

func (g *ring) add(p Point) {
	g.points[g.next] = p
	g.next = (g.next + 1) % historyPoints
	g.count = min(g.count+1, historyPoints)
}

// since returns the points not older than from, oldest first.
func (g *ring) since(from time.Time) []Point {
	out := make([]Point, 0, g.count)
	start := (g.next - g.count + historyPoints) % historyPoints
	for i := range g.count {
		p := g.points[(start+i)%historyPoints]
		if !p.TS.Before(from) {
			out = append(out, p)
		}
	}
	return out
}

type entry struct {
	all    rolling
	models map[string]*rolling
	gpu    GPU
	gpuAt  time.Time
	hist   ring
	lastPt time.Time
}

// Hub keeps the telemetry of any number of machines, keyed by an ID chosen by
// the caller. The zero value is not ready: use New. It is safe for concurrent
// use.
type Hub struct {
	mu      sync.Mutex
	now     func() time.Time
	entries map[string]*entry
}

// New returns an empty hub.
func New() *Hub { return NewWithClock(time.Now) }

// NewWithClock returns an empty hub that reads the time from now. Tests use
// it.
func NewWithClock(now func() time.Time) *Hub {
	return &Hub{now: now, entries: make(map[string]*entry)}
}

func (h *Hub) entry(id string) *entry {
	e := h.entries[id]
	if e == nil {
		e = &entry{models: make(map[string]*rolling)}
		h.entries[id] = e
	}
	return e
}

// Record adds one finished request of a model on a machine.
func (h *Hub) Record(id, model string, s Sample) {
	h.mu.Lock()
	defer h.mu.Unlock()
	now := h.now()
	if s.At.IsZero() {
		s.At = now
	}
	e := h.entry(id)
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

// SetGPU stores a GPU reading. A reading with no value is ignored, so a
// platform that reports nothing never creates an entry.
func (h *Hub) SetGPU(id string, g GPU) {
	if g.UtilizationPercent == nil && g.PowerWatts == nil && g.TemperatureC == nil {
		return
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	e := h.entry(id)
	e.gpu = g
	e.gpuAt = h.now()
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
		TokensPerSecond:       e.all.tokensPerSecond(now),
		PromptTokensPerSecond: e.all.promptTokensPerSecond(now),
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

// Tick adds a point to the history of a machine when a history interval has
// passed since the last one. vramUsedPercent is nil when unknown. Call it on
// every heartbeat or timer tick: it is cheap and does nothing in between.
func (h *Hub) Tick(id string, vramUsedPercent *float64) {
	h.mu.Lock()
	defer h.mu.Unlock()
	now := h.now()
	e := h.entry(id)
	// A tick a little early still counts, so that jitter of the heartbeat does
	// not skip a point.
	if !e.lastPt.IsZero() && now.Sub(e.lastPt) < HistoryInterval-HistoryInterval/10 {
		return
	}
	e.lastPt = now
	p := Point{TS: now, VRAMUsedPercent: vramUsedPercent}
	if t := h.telemetryLocked(id); t != nil {
		p.TokensPerSecond = t.TokensPerSecond
		p.PowerWatts = t.PowerWatts
		p.GPUUtilizationPercent = t.GPUUtilizationPercent
	}
	e.hist.add(p)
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
func (h *Hub) History(id string, window time.Duration) History {
	window, ok := ClampWindow(window)
	if !ok {
		window = HistoryWindow
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	out := History{IntervalSeconds: int(HistoryInterval / time.Second), Points: []Point{}}
	if e := h.entries[id]; e != nil {
		out.Points = e.hist.since(h.now().Add(-window))
	}
	return out
}

// Forget drops everything kept for a machine.
func (h *Hub) Forget(id string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	delete(h.entries, id)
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
}

// RunSampler feeds one machine of the hub until ctx ends: every interval it
// stores the GPU reading and adds a history point when one is due. It is for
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
