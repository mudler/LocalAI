package hosttelemetry

import (
	"fmt"
	"slices"
	"time"
)

// DefaultBatchStep is the width of one point of a batch history when the
// request names none: 40 points for the hour, which fills a small graph.
const DefaultBatchStep = 90 * time.Second

// Reading is one value of the history and the end of its interval.
type Reading struct {
	TS    time.Time `json:"ts"`
	Value float64   `json:"value"`
}

// Last holds, for each series of a machine, its latest value in the window at
// the resolution of the history (HistoryInterval), whatever the step of the
// points. A downsampled point cannot say when a rate was measured; these can.
// For the tokens per second it is the latest rate above zero, so an idle
// machine can show what it did last. A series with no value is omitted.
type Last struct {
	TokensPerSecond       *Reading `json:"tokens_per_second,omitempty"`
	PowerWatts            *Reading `json:"power_watts,omitempty"`
	GPUUtilizationPercent *Reading `json:"gpu_utilization_percent,omitempty"`
	VRAMUsedPercent       *Reading `json:"vram_used_percent,omitempty"`
	RAMUsedPercent        *Reading `json:"ram_used_percent,omitempty"`
}

// Series is the downsampled history of one machine.
type Series struct {
	Points []Point `json:"points"`
	Last   Last    `json:"last"`
}

// Batch is the answer of the batch history endpoint: the series of many
// machines, and their sum.
type Batch struct {
	IntervalSeconds int               `json:"interval_seconds"`
	Nodes           map[string]Series `json:"nodes"`
	// Total adds up the tokens per second of the machines. Its other values
	// are null.
	Total Series `json:"total"`
}

// ParseStep reads the step parameter of a batch history request: a Go duration
// of at most HistoryWindow, rounded up to a multiple of HistoryInterval. An
// empty value is DefaultBatchStep.
func ParseStep(s string) (time.Duration, error) {
	if s == "" {
		return DefaultBatchStep, nil
	}
	d, err := time.ParseDuration(s)
	if err != nil {
		return 0, fmt.Errorf("step must be a duration such as 90s or 5m: %w", err)
	}
	if d <= 0 {
		return 0, fmt.Errorf("step must be longer than zero")
	}
	d = min(d, HistoryWindow)
	return (d + HistoryInterval - 1) / HistoryInterval * HistoryInterval, nil
}

// Batch returns the history of the given machines in points of step each. A
// machine without points is left out of the answer.
//
// A point of a series is stamped with the end of the latest interval it covers.
// Its tokens per second is the highest of its intervals, so that one short
// generation is not averaged away; it is null with Untimed set when none could
// be rated, and zero when the machine was observed and idle. The other values
// are averages. The total is summed interval by interval before it is
// downsampled, so two generations at different times do not add up.
func (h *Hub) Batch(ids []string, window, step time.Duration) Batch {
	return batchOf(ids, func(id string) []Point { return h.History(id, window).Points }, step)
}

// BatchWith is Batch with one more machine, whose readings another hub holds:
// the machine of a worker pool, which runs models but is not a node.
func (h *Hub) BatchWith(ids []string, other *Hub, otherID string, window, step time.Duration) Batch {
	return batchOf(append(slices.Clone(ids), otherID), func(id string) []Point {
		if id == otherID {
			return other.History(id, window).Points
		}
		return h.History(id, window).Points
	}, step)
}

func batchOf(ids []string, history func(id string) []Point, step time.Duration) Batch {
	out := Batch{IntervalSeconds: int(step / time.Second), Nodes: map[string]Series{}}
	total := map[int64]*Point{}
	for _, id := range ids {
		points := history(id)
		if len(points) == 0 {
			continue
		}
		out.Nodes[id] = Series{Points: downsample(points, step), Last: lastOf(points)}
		for _, p := range points {
			key := p.TS.UnixNano()
			sum := total[key]
			if sum == nil {
				sum = &Point{TS: p.TS}
				total[key] = sum
			}
			sum.Untimed = sum.Untimed || p.Untimed
			if p.TokensPerSecond != nil {
				v := *p.TokensPerSecond
				if sum.TokensPerSecond != nil {
					v += *sum.TokensPerSecond
				}
				sum.TokensPerSecond = &v
			}
		}
	}
	summed := make([]Point, 0, len(total))
	for _, p := range total {
		summed = append(summed, *p)
	}
	slices.SortFunc(summed, func(a, b Point) int { return a.TS.Compare(b.TS) })
	out.Total = Series{Points: downsample(summed, step), Last: lastOf(summed)}
	return out
}

// downsample joins sorted history points into points of step each, aligned to
// the clock so that two frontends cut the hour at the same places.
func downsample(points []Point, step time.Duration) []Point {
	out := []Point{}
	var (
		idx                    int64
		rate                   *float64
		untimed                bool
		power, util, vram, ram mean
		end                    time.Time
		open                   bool
	)
	flush := func() {
		if !open {
			return
		}
		p := Point{
			TS: end, PowerWatts: power.value(), GPUUtilizationPercent: util.value(),
			VRAMUsedPercent: vram.value(), RAMUsedPercent: ram.value(), TokensPerSecond: rate,
		}
		// An interval that could not be rated hides the idle zeros beside
		// it: "0" would say that nothing ran.
		if untimed && (rate == nil || *rate == 0) {
			p.TokensPerSecond, p.Untimed = nil, true
		}
		out = append(out, p)
	}
	for _, p := range points {
		// A point is stamped with its end, so the instant before it names
		// the step it belongs to.
		i := (p.TS.UnixNano() - 1) / int64(step)
		if !open || i != idx {
			flush()
			idx, rate, untimed, open = i, nil, false, true
			power, util, vram, ram = mean{}, mean{}, mean{}, mean{}
		}
		end = p.TS
		untimed = untimed || p.Untimed
		if p.TokensPerSecond != nil && (rate == nil || *p.TokensPerSecond > *rate) {
			v := *p.TokensPerSecond
			rate = &v
		}
		power.add(p.PowerWatts)
		util.add(p.GPUUtilizationPercent)
		vram.add(p.VRAMUsedPercent)
		ram.add(p.RAMUsedPercent)
	}
	flush()
	return out
}

func lastOf(points []Point) Last {
	var last Last
	set := func(dst **Reading, v *float64, ts time.Time) {
		if v != nil {
			*dst = &Reading{TS: ts, Value: *v}
		}
	}
	for _, p := range points {
		if p.TokensPerSecond != nil && *p.TokensPerSecond > 0 {
			set(&last.TokensPerSecond, p.TokensPerSecond, p.TS)
		}
		set(&last.PowerWatts, p.PowerWatts, p.TS)
		set(&last.GPUUtilizationPercent, p.GPUUtilizationPercent, p.TS)
		set(&last.VRAMUsedPercent, p.VRAMUsedPercent, p.TS)
		set(&last.RAMUsedPercent, p.RAMUsedPercent, p.TS)
	}
	return last
}
