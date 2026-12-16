package hosthistory

import (
	"cmp"
	"context"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/mudler/LocalAI/core/services/hosttelemetry"
)

const (
	// DefaultIntervalDays and DefaultDayDays are the retention of the rows
	// while the settings name none.
	DefaultIntervalDays = 7
	DefaultDayDays      = 90

	// MaxWindow is the longest window of a history answer, MaxDays the most
	// days of a daily one.
	MaxWindow   = 7 * day
	MaxDays     = 90
	DefaultDays = 30
	weekDays    = 7
	// A day observed for less than this share of it is partial. A restart of
	// a few minutes does not make it one.
	wholeDay = 0.95
)

// ParseWindow reads the window of a history request: a Go duration such as
// "15m" or "6h", or a number of days such as "7d". An empty value is one hour.
// A longer window than MaxWindow is clamped to it.
func ParseWindow(s string) (time.Duration, error) {
	if s == "" {
		return hosttelemetry.HistoryWindow, nil
	}
	var d time.Duration
	var err error
	if n, ok := strings.CutSuffix(s, "d"); ok {
		var days int
		days, err = strconv.Atoi(n)
		d = time.Duration(min(days, 7)) * day
	} else {
		d, err = time.ParseDuration(s)
	}
	if err != nil {
		return 0, fmt.Errorf("window must be a duration such as 1h, 6h, 24h or 7d: %w", err)
	}
	if d <= 0 {
		return 0, fmt.Errorf("window must be longer than zero")
	}
	return min(d, MaxWindow), nil
}

// ParseDays reads the days parameter of a daily history request.
func ParseDays(s string) (int, error) {
	if s == "" {
		return DefaultDays, nil
	}
	n, err := strconv.Atoi(s)
	if err != nil || n < 1 {
		return 0, fmt.Errorf("days must be a whole number from 1 to %d", MaxDays)
	}
	return min(n, MaxDays), nil
}

// stepOf is the width of a point of a window longer than the in-memory one.
func stepOf(window time.Duration) time.Duration {
	switch {
	case window <= 6*time.Hour:
		return Width
	case window <= day:
		return 15 * time.Minute
	default:
		return time.Hour
	}
}

// Day is one UTC day. Summary is nil for a day with no data, which is a gap
// and not a day of zeros.
type Day struct {
	Date string `json:"date"`
	// Partial is a day that is still running or was observed for only a part.
	Partial bool                         `json:"partial"`
	Summary *hosttelemetry.WindowSummary `json:"summary"`
	// Workers is how many workers have data on the day, in a cluster answer.
	Workers int `json:"workers,omitempty"`
}

// Period adds up some days.
type Period struct {
	DaysWithData int                          `json:"days_with_data"`
	Summary      *hosttelemetry.WindowSummary `json:"summary"`
}

// Daily is the answer of a daily history endpoint.
type Daily struct {
	// Stored is false when the server keeps no history beyond the last hour.
	// Days is then empty.
	Stored bool  `json:"stored"`
	Days   []Day `json:"days"`
	// Last7 is today and the six days before it, Previous7 the seven before
	// those, whatever the range of Days.
	Last7     Period `json:"last_7_days"`
	Previous7 Period `json:"previous_7_days"`
}

// Worker names a worker of a cluster.
type Worker struct {
	ID   string
	Name string
}

// WorkerTotals is one worker over the days of a cluster answer.
type WorkerTotals struct {
	ID   string `json:"id"`
	Name string `json:"name,omitempty"`
	// Removed is a worker that has history and is not registered any more.
	Removed      bool                         `json:"removed,omitempty"`
	DaysWithData int                          `json:"days_with_data"`
	Summary      *hosttelemetry.WindowSummary `json:"summary"`
}

// Cluster is the daily history of every worker and their sum.
type Cluster struct {
	Daily
	Workers []WorkerTotals `json:"workers"`
}

// Service answers history requests from the store and the memory of the Hub.
type Service struct {
	hub   *hosttelemetry.Hub
	store *Store
	now   func() time.Time
}

// NewService returns a reader. A nil store keeps the last hour only; a nil now
// is time.Now.
func NewService(hub *hosttelemetry.Hub, store *Store, now func() time.Time) *Service {
	if now == nil {
		now = hub.Now
	}
	return &Service{hub: hub, store: store, now: now}
}

// Stored says whether history beyond the last hour is kept.
func (s *Service) Stored() bool { return s.store != nil }

// History returns the points and the summary of the last window of a machine.
//
// Up to an hour it is the 30 s points of memory. A longer window reads the
// stored rows and needs a store: without one it answers the last hour and says
// so in window_seconds.
func (s *Service) History(ctx context.Context, id string, window time.Duration) (hosttelemetry.History, error) {
	now := s.now()
	if window <= hosttelemetry.HistoryWindow || s.store == nil {
		window = min(window, hosttelemetry.HistoryWindow)
		out := s.hub.History(id, window)
		out.Live = s.hub.LiveHistory(id)
		var total hosttelemetry.Stats
		for _, iv := range s.hub.Intervals(id, hosttelemetry.HistoryInterval) {
			// The same intervals as the points: closed, and in the window.
			end := iv.Start.Add(hosttelemetry.HistoryInterval)
			if !end.After(now) && !end.Before(now.Add(-window)) {
				total.Merge(iv.Stats)
			}
		}
		summary := total.Summary()
		out.Summary, out.Stored, out.WindowSeconds = &summary, s.store != nil, int(window/time.Second)
		return out, nil
	}
	window = min(window, MaxWindow)
	step := stepOf(window)
	from := now.Add(-window).Truncate(Width)
	intervals, err := s.intervals(ctx, id, from, now.Add(Width))
	if err != nil {
		return hosttelemetry.History{}, err
	}
	out := hosttelemetry.History{
		IntervalSeconds: int(step / time.Second), WindowSeconds: int(window / time.Second),
		Stored: true, Points: []hosttelemetry.Point{}, Live: s.hub.LiveHistory(id),
	}
	var total, group hosttelemetry.Stats
	var groupStart time.Time
	flush := func() {
		if !groupStart.IsZero() {
			out.Points = append(out.Points, group.Point(groupStart.Add(step)))
		}
	}
	for _, row := range intervals {
		start := time.Unix(row.Start, 0).UTC()
		if at := start.Truncate(step); !at.Equal(groupStart) {
			flush()
			groupStart, group = at, hosttelemetry.Stats{}
		}
		group.Merge(row.Stats)
		total.Merge(row.Stats)
	}
	flush()
	summary := total.Summary()
	out.Summary = &summary
	return out, nil
}

// intervals returns the interval rows in [from, to), oldest first, with what
// memory knows better than the database: the interval that is not written yet,
// and late data. id is empty for every machine.
func (s *Service) intervals(ctx context.Context, id string, from, to time.Time) ([]Row, error) {
	rows, err := s.store.IntervalRows(ctx, id, from, to)
	if err != nil {
		return nil, err
	}
	at := make(map[rowKey]int, len(rows))
	for i, row := range rows {
		at[rowKey{row.NodeID, row.Start}] = i
	}
	ids := []string{id}
	if id == "" {
		ids = s.hub.IDs()
	}
	added := false
	for _, node := range ids {
		for _, iv := range s.hub.Intervals(node, Width) {
			if iv.Start.Before(from) || !iv.Start.Before(to) {
				continue
			}
			row := Row{NodeID: node, Start: iv.Start.Unix(), Stats: iv.Stats}
			if i, ok := at[rowKey{node, row.Start}]; !ok {
				rows = append(rows, row)
				added = true
			} else if row.Stats.Weight > rows[i].Stats.Weight {
				rows[i] = row
			}
		}
	}
	if added {
		slices.SortStableFunc(rows, func(a, b Row) int { return cmp.Compare(a.Start, b.Start) })
	}
	return rows, nil
}

// perDay returns the Stats of each machine and day from first, a UTC midnight,
// to now. id is empty for every machine.
func (s *Service) perDay(ctx context.Context, id string, first, now time.Time) (map[rowKey]hosttelemetry.Stats, error) {
	rows, err := s.store.DayRows(ctx, id, first, now.Add(day))
	if err != nil {
		return nil, err
	}
	out := make(map[rowKey]hosttelemetry.Stats, len(rows))
	for _, row := range rows {
		out[rowKey{row.NodeID, row.Start}] = row.Stats
	}
	// The days that memory still reaches are added up again, so that today is
	// current. The one that knows more wins.
	recent := now.Add(-hosttelemetry.HistoryWindow).UTC().Truncate(day)
	if recent.Before(first) {
		recent = first
	}
	intervals, err := s.intervals(ctx, id, recent, now.Add(Width))
	if err != nil {
		return nil, err
	}
	fresh := map[rowKey]hosttelemetry.Stats{}
	for _, row := range intervals {
		k := rowKey{row.NodeID, time.Unix(row.Start, 0).UTC().Truncate(day).Unix()}
		total := fresh[k]
		total.Merge(row.Stats)
		fresh[k] = total
	}
	for k, total := range fresh {
		if total.Weight > out[k].Weight {
			out[k] = total
		}
	}
	return out, nil
}

// build lays the days of the answer out: the last n, and the two weeks.
func build(stats map[rowKey]hosttelemetry.Stats, n int, now time.Time) Daily {
	today := now.UTC().Truncate(day)
	byDay := map[int64][]hosttelemetry.Stats{}
	for k, s := range stats {
		byDay[k.start] = append(byDay[k.start], s)
	}
	period := func(from, to int) Period {
		var total hosttelemetry.Stats
		var p Period
		for back := from; back < to; back++ {
			list := byDay[today.AddDate(0, 0, -back).Unix()]
			if len(list) > 0 {
				p.DaysWithData++
			}
			for _, s := range list {
				total.Merge(s)
			}
		}
		if p.DaysWithData > 0 {
			summary := total.Summary()
			p.Summary = &summary
		}
		return p
	}
	out := Daily{Stored: true, Days: make([]Day, 0, n), Last7: period(0, weekDays), Previous7: period(weekDays, 2*weekDays)}
	for back := n - 1; back >= 0; back-- {
		start := today.AddDate(0, 0, -back)
		d := Day{Date: start.Format(time.DateOnly)}
		if list := byDay[start.Unix()]; len(list) > 0 {
			var total hosttelemetry.Stats
			var longest int64
			for _, s := range list {
				total.Merge(s)
				longest = max(longest, s.Observed)
			}
			summary := total.Summary()
			d.Summary = &summary
			observed := time.Duration(longest) * hosttelemetry.HistoryInterval
			d.Partial = back == 0 || float64(observed) < wholeDay*float64(day)
		}
		out.Days = append(out.Days, d)
	}
	return out
}

// firstDay is the first UTC day that a daily answer of n days reads: the two
// weeks of the comparison are read also for a shorter range.
func firstDay(now time.Time, n int) time.Time {
	return now.UTC().Truncate(day).AddDate(0, 0, 1-max(n, 2*weekDays))
}

func empty() Daily { return Daily{Days: []Day{}} }

// Daily returns the last n days of one machine.
func (s *Service) Daily(ctx context.Context, id string, n int) (Daily, error) {
	if s.store == nil {
		return empty(), nil
	}
	n = min(max(n, 1), MaxDays)
	now := s.now()
	stats, err := s.perDay(ctx, id, firstDay(now, n), now)
	if err != nil {
		return Daily{}, err
	}
	return build(stats, n, now), nil
}

// Cluster returns the last n days of every machine: their sum for each day,
// and the totals of each over the range. workers are the registered ones.
func (s *Service) Cluster(ctx context.Context, workers []Worker, n int) (Cluster, error) {
	if s.store == nil {
		return Cluster{Daily: empty(), Workers: []WorkerTotals{}}, nil
	}
	n = min(max(n, 1), MaxDays)
	now := s.now()
	stats, err := s.perDay(ctx, "", firstDay(now, n), now)
	if err != nil {
		return Cluster{}, err
	}
	out := Cluster{Daily: build(stats, n, now)}
	rangeStart := now.UTC().Truncate(day).AddDate(0, 0, 1-n)
	totals := map[string]*hosttelemetry.Stats{}
	days := map[string]int{}
	index := map[string]int{}
	for i, d := range out.Days {
		index[d.Date] = i
	}
	for k, v := range stats {
		start := time.Unix(k.start, 0).UTC()
		if start.Before(rangeStart) {
			continue
		}
		if i, ok := index[start.Format(time.DateOnly)]; ok {
			out.Days[i].Workers++
		}
		if totals[k.id] == nil {
			totals[k.id] = &hosttelemetry.Stats{}
		}
		totals[k.id].Merge(v)
		days[k.id]++
	}
	row := func(id, name string, removed bool) WorkerTotals {
		w := WorkerTotals{ID: id, Name: name, Removed: removed, DaysWithData: days[id]}
		if total := totals[id]; total != nil {
			summary := total.Summary()
			w.Summary = &summary
		}
		return w
	}
	known := map[string]bool{}
	for _, w := range workers {
		known[w.ID] = true
		out.Workers = append(out.Workers, row(w.ID, w.Name, false))
	}
	for id := range totals {
		if !known[id] {
			out.Workers = append(out.Workers, row(id, "", true))
		}
	}
	// Most tokens first; workers without data last.
	tokens := func(w WorkerTotals) float64 {
		switch {
		case w.Summary == nil:
			return -1
		case w.Summary.Tokens == nil:
			return 0
		}
		return *w.Summary.Tokens
	}
	slices.SortFunc(out.Workers, func(a, b WorkerTotals) int {
		return cmp.Or(cmp.Compare(tokens(b), tokens(a)), cmp.Compare(a.Name, b.Name), cmp.Compare(a.ID, b.ID))
	})
	return out, nil
}
