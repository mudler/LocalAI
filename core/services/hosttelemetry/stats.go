package hosttelemetry

import (
	"math"
	"slices"
	"time"
)

// The aggregates of the history. Every figure of Stats is a count, a sum, a
// maximum or a histogram, so that the Stats of any intervals, machines or days
// add up to the Stats of all of them. A percentile is read from a histogram
// after the addition; percentiles are never averaged. Only counters and machine
// readings are kept, never a model name or request content.

// histogramBuckets is the number of buckets for each doubling of a value. The
// middle of a bucket is within 4.5% of every value in it.
const histogramBuckets = 8

// Histogram counts positive values in fixed logarithmic buckets, keyed by the
// index of the bucket. The zero value is empty.
type Histogram map[int]uint64

// Add counts one value. A value that is not positive and finite is ignored.
func (h *Histogram) Add(v float64) {
	if !(v > 0) || math.IsInf(v, 0) {
		return
	}
	if *h == nil {
		*h = Histogram{}
	}
	(*h)[int(math.Floor(math.Log2(v)*histogramBuckets))]++
}

// Merge adds the counts of o.
func (h *Histogram) Merge(o Histogram) {
	if len(o) == 0 {
		return
	}
	if *h == nil {
		*h = make(Histogram, len(o))
	}
	for i, n := range o {
		(*h)[i] += n
	}
}

// Count is the number of values.
func (h Histogram) Count() uint64 {
	var total uint64
	for _, n := range h {
		total += n
	}
	return total
}

// Percentile is the middle of the bucket that holds the value of nearest rank
// p, from 0 to 100. It is false for an empty histogram.
func (h Histogram) Percentile(p float64) (float64, bool) {
	total := h.Count()
	if total == 0 {
		return 0, false
	}
	rank := min(max(uint64(math.Ceil(p/100*float64(total))), 1), total)
	keys := make([]int, 0, len(h))
	for k := range h {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	var seen uint64
	for _, k := range keys {
		seen += h[k]
		if seen >= rank {
			return math.Exp2((float64(k) + 0.5) / histogramBuckets), true
		}
	}
	return 0, false
}

// Gauge adds up a reading of the machine. Sum is the sum of the means of the
// history intervals that had the reading and N their number, so that every
// interval weighs the same however often it was read. Max is the highest single
// reading.
type Gauge struct {
	Sum float64
	N   int64
	Max float64
}

// Merge adds the readings of o.
func (g *Gauge) Merge(o Gauge) {
	if o.N == 0 {
		return
	}
	if g.N == 0 || o.Max > g.Max {
		g.Max = o.Max
	}
	g.Sum += o.Sum
	g.N += o.N
}

func (g *Gauge) addMean(m mean) {
	if v := m.value(); v != nil {
		g.Merge(Gauge{Sum: *v, N: 1, Max: m.max})
	}
}

func (g Gauge) mean() *float64 {
	if g.N == 0 {
		return nil
	}
	v := g.Sum / float64(g.N)
	return &v
}

func (g Gauge) figures() *Figures {
	if g.N == 0 {
		return nil
	}
	return &Figures{Average: g.Sum / float64(g.N), Peak: g.Max}
}

// Stats is everything the history keeps about one machine over some time.
type Stats struct {
	// Observed counts the history intervals in which the machine was seen,
	// and Untimed those with output that had no generation timing.
	Observed int64
	Untimed  int64
	// Weight counts the observations behind the figures. Of two Stats of the
	// same machine and time, the one with the greater Weight knows more.
	Weight int64
	// Requests is the number of finished requests that were measured.
	Requests int64
	// Tokens is every generated token. RatedTokens are those with a
	// generation timing, made in BusySeconds of generation.
	Tokens      float64
	RatedTokens float64
	BusySeconds float64
	// Rate holds the tokens per second of each timed request, and TTFT the
	// time to first token of each request in milliseconds.
	Rate  Histogram `gorm:"serializer:json;type:text"`
	TTFT  Histogram `gorm:"column:ttft;serializer:json;type:text"`
	GPU   Gauge     `gorm:"embedded;embeddedPrefix:gpu_"`
	VRAM  Gauge     `gorm:"embedded;embeddedPrefix:vram_"`
	RAM   Gauge     `gorm:"embedded;embeddedPrefix:ram_"`
	Power Gauge     `gorm:"embedded;embeddedPrefix:power_"`
}

// Merge adds o to s.
func (s *Stats) Merge(o Stats) {
	s.Observed += o.Observed
	s.Untimed += o.Untimed
	s.Weight += o.Weight
	s.Requests += o.Requests
	s.Tokens += o.Tokens
	s.RatedTokens += o.RatedTokens
	s.BusySeconds += o.BusySeconds
	s.Rate.Merge(o.Rate)
	s.TTFT.Merge(o.TTFT)
	s.GPU.Merge(o.GPU)
	s.VRAM.Merge(o.VRAM)
	s.RAM.Merge(o.RAM)
	s.Power.Merge(o.Power)
}

// Point is the history point of these Stats, stamped ts. Its rate follows the
// points of the Hub: the tokens over the time of generation, zero for a machine
// that was seen and generated nothing, null when what it generated could not be
// rated.
func (s Stats) Point(ts time.Time) Point {
	p := Point{
		TS:                    ts,
		PowerWatts:            s.Power.mean(),
		GPUUtilizationPercent: s.GPU.mean(),
		VRAMUsedPercent:       s.VRAM.mean(),
		RAMUsedPercent:        s.RAM.mean(),
	}
	switch {
	case s.BusySeconds > 0:
		v := s.RatedTokens / s.BusySeconds
		p.TokensPerSecond = &v
	case s.Untimed > 0:
		p.Untimed = true
	case s.Observed > 0:
		p.TokensPerSecond = new(float64)
	}
	return p
}

// Figures are the average and the highest value of a reading.
type Figures struct {
	Average float64 `json:"average"`
	Peak    float64 `json:"peak"`
}

// WindowSummary is what a history says about a window of time. A figure that
// nothing was reported for is left out.
type WindowSummary struct {
	// ObservedSeconds is how long the machine was seen in the window.
	ObservedSeconds int64 `json:"observed_seconds"`
	// Tokens is the number of tokens generated.
	Tokens *float64 `json:"tokens,omitempty"`
	// AverageTokensPerSecond is the rate while generating.
	AverageTokensPerSecond *float64 `json:"average_tokens_per_second,omitempty"`
	// RateP5TokensPerSecond is the rate that 95% of the requests beat.
	RateP5TokensPerSecond *float64 `json:"p5_tokens_per_second,omitempty"`
	Requests              int64    `json:"requests"`
	TTFTP50Ms             *float64 `json:"ttft_p50_ms,omitempty"`
	TTFTP95Ms             *float64 `json:"ttft_p95_ms,omitempty"`
	GPUUtilizationPercent *Figures `json:"gpu_utilization_percent,omitempty"`
	VRAMUsedPercent       *Figures `json:"vram_used_percent,omitempty"`
	RAMUsedPercent        *Figures `json:"ram_used_percent,omitempty"`
	PowerWatts            *Figures `json:"power_watts,omitempty"`
	// EnergyWh is the energy of the power readings over the observed time.
	EnergyWh *float64 `json:"energy_wh,omitempty"`
}

// Summary reads the figures of s.
func (s Stats) Summary() WindowSummary {
	out := WindowSummary{
		ObservedSeconds:       s.Observed * int64(HistoryInterval/time.Second),
		Requests:              s.Requests,
		GPUUtilizationPercent: s.GPU.figures(),
		VRAMUsedPercent:       s.VRAM.figures(),
		RAMUsedPercent:        s.RAM.figures(),
		PowerWatts:            s.Power.figures(),
	}
	// "0 tokens" would be wrong for a backend that gives no counts.
	if s.Tokens > 0 || (s.Observed > 0 && s.Untimed == 0) {
		v := math.Round(s.Tokens)
		out.Tokens = &v
	}
	if s.BusySeconds > 0 {
		v := s.RatedTokens / s.BusySeconds
		out.AverageTokensPerSecond = &v
	}
	percentile := func(h Histogram, p float64) *float64 {
		if v, ok := h.Percentile(p); ok {
			return &v
		}
		return nil
	}
	out.RateP5TokensPerSecond = percentile(s.Rate, 5)
	out.TTFTP50Ms = percentile(s.TTFT, 50)
	out.TTFTP95Ms = percentile(s.TTFT, 95)
	if s.Power.N > 0 {
		v := s.Power.Sum * HistoryInterval.Hours()
		out.EnergyWh = &v
	}
	return out
}

// Interval is the Stats of one machine from Start for the width it was asked
// with.
type Interval struct {
	Start time.Time
	Stats Stats
}

// IDs lists the machines the hub keeps, sorted.
func (h *Hub) IDs() []string {
	h.mu.Lock()
	defer h.mu.Unlock()
	ids := make([]string, 0, len(h.entries))
	for id := range h.entries {
		ids = append(ids, id)
	}
	slices.Sort(ids)
	return ids
}

// Intervals returns what the history of a machine holds, grouped into
// intervals of width aligned to the clock, oldest first. width is a multiple of
// HistoryInterval. An interval with nothing observed is left out. The running
// interval is included, so a caller that wants whole ones checks Start.
func (h *Hub) Intervals(id string, width time.Duration) []Interval {
	h.mu.Lock()
	defer h.mu.Unlock()
	e := h.entries[id]
	if e == nil {
		return nil
	}
	current := bucketIndex(h.now())
	var out []Interval
	for idx := current - int64(historyPoints); idx <= current; idx++ {
		b := &e.buckets[idx%ringSize]
		if !b.used || b.idx != idx {
			continue
		}
		s, ok := b.stats()
		if !ok {
			continue
		}
		start := bucketStart(idx).Truncate(width)
		if n := len(out); n == 0 || !out[n-1].Start.Equal(start) {
			out = append(out, Interval{Start: start})
		}
		out[len(out)-1].Stats.Merge(s)
	}
	return out
}

// requestStats is what the requests that finished in one history interval add.
type requestStats struct {
	count      int64
	rate, ttft Histogram
}

// finished counts one request in the interval it ended in.
func (b *bucket) finished(s Sample) {
	if b.requests == nil {
		b.requests = &requestStats{}
	}
	b.requests.count++
	if s.CompletionTokens > 0 && s.GenDuration > 0 {
		b.requests.rate.Add(float64(s.CompletionTokens) / s.GenDuration.Seconds())
	}
	if s.TTFT > 0 {
		b.requests.ttft.Add(float64(s.TTFT) / float64(time.Millisecond))
	}
}

// stats turns one history bucket into Stats, false when it holds nothing.
func (b *bucket) stats() (Stats, bool) {
	var s Stats
	if !b.seen && !b.untimed && len(b.busy) == 0 && b.requests == nil {
		return s, false
	}
	s.Observed = 1
	if b.untimed {
		s.Untimed = 1
	}
	for _, sp := range b.busy {
		s.BusySeconds += sp.b.Sub(sp.a).Seconds()
	}
	s.RatedTokens = b.tokens
	s.Tokens = b.tokens + b.untimedTokens
	s.GPU.addMean(b.util)
	s.VRAM.addMean(b.vram)
	s.RAM.addMean(b.ram)
	s.Power.addMean(b.power)
	s.Weight = 1 + b.contributions + int64(b.util.n+b.vram.n+b.ram.n+b.power.n)
	if r := b.requests; r != nil {
		s.Requests = r.count
		s.Rate.Merge(r.rate)
		s.TTFT.Merge(r.ttft)
		s.Weight += r.count
	}
	return s, true
}
