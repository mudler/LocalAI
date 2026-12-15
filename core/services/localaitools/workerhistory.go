package localaitools

import "github.com/mudler/LocalAI/core/services/hosthistory"

// DefaultWorkerHistoryDays is the range of get_worker_history while the call
// names none: this week and the one before.
const DefaultWorkerHistoryDays = 14

// WorkerHistoryQuery is the input of get_worker_history.
type WorkerHistoryQuery struct {
	NodeID string `json:"node_id,omitempty" jsonschema:"A node id from list_nodes. Empty: every worker added up, with the totals of each; on a single machine, that machine."`
	Days   int    `json:"days,omitempty"    jsonschema:"How many UTC days, today included: 1 to 90 (default 14)."`
}

// WorkerHistoryFigures are the totals of some time. A figure that was not
// reported is left out.
type WorkerHistoryFigures struct {
	Tokens                 *float64 `json:"tokens,omitempty"`
	AverageTokensPerSecond *float64 `json:"average_tokens_per_second,omitempty"`
	TTFTP50Ms              *float64 `json:"ttft_p50_ms,omitempty"`
	TTFTP95Ms              *float64 `json:"ttft_p95_ms,omitempty"`
	EnergyWh               *float64 `json:"energy_wh,omitempty"`
}

// WorkerHistoryDay is one UTC day with data.
type WorkerHistoryDay struct {
	Date    string `json:"date"`
	Partial bool   `json:"partial,omitempty"`
	WorkerHistoryFigures
}

// WorkerHistoryPeriod is seven days added up.
type WorkerHistoryPeriod struct {
	DaysWithData int `json:"days_with_data"`
	WorkerHistoryFigures
}

// WorkerHistoryWorker is one worker over the range.
type WorkerHistoryWorker struct {
	ID      string `json:"id"`
	Name    string `json:"name,omitempty"`
	Removed bool   `json:"removed,omitempty"`
	WorkerHistoryPeriod
}

// WorkerHistory is the answer of get_worker_history. A day that is not listed
// has no data, which is not the same as zero.
type WorkerHistory struct {
	Stored        bool                  `json:"stored"`
	Days          []WorkerHistoryDay    `json:"days"`
	Last7Days     WorkerHistoryPeriod   `json:"last_7_days"`
	Previous7Days WorkerHistoryPeriod   `json:"previous_7_days"`
	Workers       []WorkerHistoryWorker `json:"workers,omitempty"`
}

// NewWorkerHistory shapes a daily answer of the history service for the tool.
// workers is nil for one machine. Both clients use it, so they answer alike.
func NewWorkerHistory(daily hosthistory.Daily, workers []hosthistory.WorkerTotals) *WorkerHistory {
	out := &WorkerHistory{Stored: daily.Stored, Days: []WorkerHistoryDay{}}
	period := func(p hosthistory.Period) WorkerHistoryPeriod {
		v := WorkerHistoryPeriod{DaysWithData: p.DaysWithData}
		if s := p.Summary; s != nil {
			v.WorkerHistoryFigures = WorkerHistoryFigures{s.Tokens, s.AverageTokensPerSecond, s.TTFTP50Ms, s.TTFTP95Ms, s.EnergyWh}
		}
		return v
	}
	out.Last7Days, out.Previous7Days = period(daily.Last7), period(daily.Previous7)
	for _, d := range daily.Days {
		if d.Summary == nil {
			continue
		}
		out.Days = append(out.Days, WorkerHistoryDay{
			Date: d.Date, Partial: d.Partial,
			WorkerHistoryFigures: period(hosthistory.Period{Summary: d.Summary}).WorkerHistoryFigures,
		})
	}
	for _, w := range workers {
		out.Workers = append(out.Workers, WorkerHistoryWorker{
			ID: w.ID, Name: w.Name, Removed: w.Removed,
			WorkerHistoryPeriod: period(hosthistory.Period{DaysWithData: w.DaysWithData, Summary: w.Summary}),
		})
	}
	return out
}
