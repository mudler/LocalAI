package hosthistory

import (
	"context"
	"sync"
	"time"

	"github.com/mudler/xlog"

	"github.com/mudler/LocalAI/core/services/hosttelemetry"
)

const (
	// recordInterval is how often the closed intervals are written. A crash
	// loses what closed since the last write and the interval still open.
	recordInterval = hosttelemetry.HistoryInterval
	pruneInterval  = time.Hour
	// writeTimeout bounds one pass, so a hung database cannot hold up the
	// shutdown of the server.
	writeTimeout = 10 * time.Second
)

// RecorderOptions configure a Recorder.
type RecorderOptions struct {
	Hub   *hosttelemetry.Hub
	Store *Store
	// Retention returns how many days interval rows and day rows are kept.
	// Nil, or a value below 1, uses the defaults of the settings.
	Retention func() (intervalDays, dayDays int)
	// Lead says whether this process writes. In a cluster one frontend does:
	// all of them are given the same observations. Nil always writes.
	Lead func(ctx context.Context) bool
	// Now is the clock; nil is time.Now. It must be the clock of the Hub.
	Now func() time.Time
}

type rowKey struct {
	id    string
	start int64
}

// Recorder writes the history of a Hub to the store.
type Recorder struct {
	opts RecorderOptions

	mu sync.Mutex // one pass at a time
	// written is the weight of each interval already written, so that an
	// interval is written again only when late data added to it.
	written   map[rowKey]int64
	lastPrune time.Time
	failing   bool
}

// NewRecorder returns a recorder that has written nothing yet.
func NewRecorder(opts RecorderOptions) *Recorder {
	if opts.Now == nil {
		opts.Now = time.Now
	}
	return &Recorder{opts: opts, written: map[rowKey]int64{}}
}

// Run writes until ctx ends. Call Close afterwards to write what is left.
func (r *Recorder) Run(ctx context.Context) {
	t := time.NewTicker(recordInterval)
	defer t.Stop()
	for {
		r.Tick(ctx)
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

// Tick writes the closed intervals and, once an hour, removes old rows. A
// failure is logged and the next tick tries again.
func (r *Recorder) Tick(ctx context.Context) {
	ctx, cancel := context.WithTimeout(ctx, writeTimeout)
	defer cancel()
	if r.opts.Lead != nil && !r.opts.Lead(ctx) {
		return
	}
	err := r.Flush(ctx, false)
	if err == nil && r.opts.Now().Sub(r.lastPrune) >= pruneInterval {
		if err = r.Prune(ctx); err == nil {
			r.lastPrune = r.opts.Now()
		}
	}
	r.report(err)
}

// Close writes what is left, with the interval that is still open.
func (r *Recorder) Close() {
	ctx, cancel := context.WithTimeout(context.Background(), writeTimeout)
	defer cancel()
	if r.opts.Lead != nil && !r.opts.Lead(ctx) {
		return
	}
	r.report(r.Flush(ctx, true))
}

// report warns once for each run of failures.
func (r *Recorder) report(err error) {
	switch {
	case err == nil:
		if r.failing {
			xlog.Info("The telemetry history is written again")
		}
		r.failing = false
	case !r.failing:
		r.failing = true
		xlog.Warn("Could not write the telemetry history; requests are not affected", "error", err)
	default:
		xlog.Debug("Could not write the telemetry history", "error", err)
	}
}

// Flush writes the intervals that hold more than was written before, and
// rolls the days they belong to up again. open includes the running interval.
func (r *Recorder) Flush(ctx context.Context, open bool) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	now := r.opts.Now()
	var rows []Row
	for _, id := range r.opts.Hub.IDs() {
		for _, iv := range r.opts.Hub.Intervals(id, Width) {
			if !open && iv.Start.Add(Width).After(now) {
				continue
			}
			if iv.Stats.Weight <= r.written[rowKey{id, iv.Start.Unix()}] {
				continue
			}
			rows = append(rows, Row{NodeID: id, Start: iv.Start.Unix(), Stats: iv.Stats})
		}
	}
	if len(rows) == 0 {
		return nil
	}
	if err := r.opts.Store.upsert(ctx, intervalTable, rows); err != nil {
		return err
	}
	if err := r.rollUp(ctx, rows); err != nil {
		return err
	}
	for _, row := range rows {
		r.written[rowKey{row.NodeID, row.Start}] = row.Stats.Weight
	}
	// The Hub keeps an hour, so older keys are never asked for again.
	old := now.Add(-2 * hosttelemetry.HistoryWindow).Unix()
	for k := range r.written {
		if k.start < old {
			delete(r.written, k)
		}
	}
	return nil
}

// rollUp adds up the days that the written rows belong to, from the rows of
// the database, so that a day never depends on what this process has seen.
func (r *Recorder) rollUp(ctx context.Context, rows []Row) error {
	touched := map[rowKey]bool{}
	for _, row := range rows {
		touched[rowKey{row.NodeID, time.Unix(row.Start, 0).UTC().Truncate(day).Unix()}] = true
	}
	days := make([]Row, 0, len(touched))
	for k := range touched {
		from := time.Unix(k.start, 0)
		intervals, err := r.opts.Store.IntervalRows(ctx, k.id, from, from.Add(day))
		if err != nil {
			return err
		}
		total := Row{NodeID: k.id, Start: k.start}
		for _, iv := range intervals {
			total.Stats.Merge(iv.Stats)
		}
		days = append(days, total)
	}
	return r.opts.Store.upsert(ctx, dayTable, days)
}

// Prune removes the rows past their retention. Interval rows are removed by
// whole days, so a day is never rolled up from a part of its rows.
func (r *Recorder) Prune(ctx context.Context) error {
	intervalDays, dayDays := 0, 0
	if r.opts.Retention != nil {
		intervalDays, dayDays = r.opts.Retention()
	}
	if intervalDays < 1 {
		intervalDays = DefaultIntervalDays
	}
	if dayDays < 1 {
		dayDays = DefaultDayDays
	}
	today := r.opts.Now().UTC().Truncate(day)
	if err := r.opts.Store.prune(ctx, intervalTable, today.AddDate(0, 0, -intervalDays)); err != nil {
		return err
	}
	// dayDays counts today.
	return r.opts.Store.prune(ctx, dayTable, today.AddDate(0, 0, 1-dayDays))
}
