package loops

import (
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/mudler/LocalAI/core/services/studio/session"
)

// Errors of a Store and of the checks of this package.
var (
	// ErrNotFound is returned for a loop that does not exist.
	ErrNotFound = errors.New("loops: not found")
	// ErrTooManyInChat means the chat has as many loops as it may.
	ErrTooManyInChat = errors.New("loops: this chat has as many loops as it may")
	// ErrTooManyForOwner means the owner has as many loops as they may.
	ErrTooManyForOwner = errors.New("loops: you have as many loops as you may")
	// ErrInvalid wraps the reason a loop or an interval is refused.
	ErrInvalid = errors.New("loops: invalid")
)

// State is where a loop is in its life.
type State string

// Loop states.
const (
	// StatePending is a loop that waits for the person to confirm it: the
	// first loop of a chat asks before it costs anything.
	StatePending State = "pending"
	// StateActive is a loop that runs.
	StateActive State = "active"
	// StatePaused is a loop that the person, or three failed runs in a row,
	// paused. It keeps its runs and can go on.
	StatePaused State = "paused"
	// StateEnded is a loop that stopped by itself: the model said it is done,
	// it reached its run limit, or the model asked for no further run. It
	// stays for the person to read why, until they dismiss it.
	StateEnded State = "ended"
)

// Live reports whether a loop in state s counts against the limits: every
// state but ended.
func (s State) Live() bool { return s == StatePending || s == StateActive || s == StatePaused }

// Valid reports whether s is one of the states.
func (s State) Valid() bool { return s.Live() || s == StateEnded }

// Defaults and bounds. The chats service reads the operator's settings and
// falls back to these.
const (
	// MinInterval is the shortest interval any setting allows.
	MinInterval = 30 * time.Second
	// MaxInterval is the longest interval, and the longest wait a self-paced
	// loop may ask for.
	MaxInterval = 24 * time.Hour
	// DefaultMinInterval is the shortest interval when the operator set none.
	DefaultMinInterval = time.Minute
	// DefaultMaxRuns is the number of runs after which a loop ends.
	DefaultMaxRuns = 100
	// MaxMaxRuns bounds the run limit an operator can set.
	MaxMaxRuns = 10000
	// DefaultPerChat and DefaultPerUser bound the loops that are not ended.
	DefaultPerChat = 3
	DefaultPerUser = 10
	// MaxPerChat and MaxPerUser bound what an operator can set.
	MaxPerChat = 20
	MaxPerUser = 200
	// DefaultDailyRuns is the number of loop runs one owner may start in one
	// day (UTC), over all their loops.
	DefaultDailyRuns = 200
	// MaxDailyRuns bounds the daily budget an operator can set.
	MaxDailyRuns = 100000
	// DefaultDailyScriptChecks is the number of checks of waits on a script
	// that one owner may spend in one day (UTC), over all their waits. It is
	// separate from DefaultDailyRuns: a check starts a process and calls no
	// model. One wait that checks every minute for a whole day takes 1440, so
	// the default leaves room for about one such wait and some short ones.
	DefaultDailyScriptChecks = 1500
	// MaxDailyScriptChecks bounds the daily budget of script checks.
	MaxDailyScriptChecks = 100000
	// MaxFailures is the number of failed runs in a row that pauses a loop.
	MaxFailures = 3
	// MaxPromptBytes bounds the prompt of a loop.
	MaxPromptBytes = 8000
	// MaxReasonBytes bounds a reason or a note kept on a loop.
	MaxReasonBytes = 300
	// KeepEnded is the number of ended loops a chat keeps; older ones are
	// removed when another one ends.
	KeepEnded = 5
)

// Loop is one loop of a chat.
type Loop struct {
	ID     string `json:"id"`
	Owner  string `json:"owner"`
	ChatID string `json:"chat_id"`
	// Prompt is the text each run sends to the chat.
	Prompt string `json:"prompt"`
	// Interval is the time between two runs. Zero makes the loop self-paced:
	// the model says after each run when the next one is due.
	Interval time.Duration `json:"interval"`
	State    State         `json:"state"`
	// Reason says why the loop is paused or ended, or why it waits. Empty
	// while it runs normally.
	Reason string `json:"reason,omitempty"`
	// Runs counts the runs that started; Failures the failed runs in a row.
	Runs     int `json:"runs"`
	Failures int `json:"failures"`
	// Next is when the next run is due. Zero while a run goes on, while the
	// loop is not active, and while a self-paced loop waits for the model.
	Next time.Time `json:"next"`
	// Running is true while a run of this loop goes on in the chat.
	Running bool `json:"running"`
	// Scheduled is true when the model of a self-paced loop asked for the next
	// run during the current run. Wait is the reason it gave.
	Scheduled bool      `json:"scheduled,omitempty"`
	Wait      string    `json:"wait,omitempty"`
	Created   time.Time `json:"created"`
	Updated   time.Time `json:"updated"`
	LastRun   time.Time `json:"last_run"`
	// Watch is set on a wait: a loop whose check is code, not a model call.
	// The host polls the source at the loop's Interval and runs the model once,
	// when the condition holds, the source fails or the deadline passes.
	// Treat it as immutable: change it by copying (Watch.Clone).
	Watch *Watch `json:"watch,omitempty"`
	// Report is where the loop tells the owner how it ended, in a channel of
	// one of the owner's connections. Nil means nothing is sent. The host
	// checks the destination when the loop starts and again at each delivery;
	// the package only stores it. Treat it as immutable.
	Report *Report `json:"report,omitempty"`
	// Grant holds the loop capabilities (loops.wait, loops.start) that the
	// sender of the connector turn held when the model armed this loop or
	// wait. The run of the loop has no sender, so the host reads it to offer
	// the same tools again in that run. It is set by the host only, is never
	// shown by the API and dies with the loop. Empty means no grant: a run
	// then holds nothing. Besides the capabilities it may hold GrantPaired.
	// Treat it as immutable.
	Grant []string `json:"grant,omitempty"`
	// SetBy says who set up a loop or a wait of a messaging chat. It decides
	// which runs and checks get the MCP tools and the LocalAI client tools
	// (see session.SetBy); Grant covers the loop tools only. It is set by the
	// host only and never shown by the API. Treat it as immutable.
	SetBy *session.SetBy `json:"set_by,omitempty"`
	// To is where the turn that armed the loop in a messaging chat answered,
	// so its runs answer there. Nil: where the chat was answered last.
	To *session.Destination `json:"to,omitempty"`
}

// GrantPaired in Loop.Grant says that the sender who armed the loop was
// paired with the bot. It is not a capability: a run reads it only to allow a
// wait on a command, which needs a paired sender in a connector chat.
const GrantPaired = "sender.paired"

// When a loop reports to its destination.
const (
	// ReportOnDone reports the summary that the model gives to loop_done.
	ReportOnDone = "on_done"
	// ReportOnProblem reports a run that fails, a loop that stops at a limit
	// and a loop that the system stops.
	ReportOnProblem = "on_problem"
	// ReportNever sends nothing. It is the value of a loop with no report; a
	// loop never stores it.
	ReportNever = "never"
)

// Report is the destination of the report of a loop: a connection of the
// owner and one of the channels that the owner approved for it, and when the
// loop reports.
type Report struct {
	Connection string `json:"connection"`
	Channel    string `json:"channel"`
	// Mode is ReportOnDone or ReportOnProblem.
	Mode string `json:"mode"`
}

// maxReportRef bounds the connection and the channel of a Report: the width of
// the references of the connector stores.
const maxReportRef = 64

// Validate checks the shape of a Report. Whether the connection is the owner's
// and the channel is approved is for the host to check.
func (r Report) Validate() error {
	switch r.Mode {
	case ReportOnDone, ReportOnProblem:
	default:
		return fmt.Errorf("%w: the report mode must be %q, %q or %q", ErrInvalid, ReportOnDone, ReportOnProblem, ReportNever)
	}
	if r.Connection == "" || r.Channel == "" {
		return fmt.Errorf("%w: a report names a connection and a channel", ErrInvalid)
	}
	for _, v := range []string{r.Connection, r.Channel} {
		if len(v) > maxReportRef || strings.ContainsFunc(v, unicode.IsControl) {
			return fmt.Errorf("%w: the connection or the channel of a report is too long or has control characters", ErrInvalid)
		}
	}
	return nil
}

// Reports says whether the loop tells the owner about an end of kind mode: the
// loop has a report and its mode is mode.
func (l Loop) Reports(mode string) bool { return l.Report != nil && l.Report.Mode == mode }

// Kinds of condition a Watch waits for.
const (
	// UntilChange waits for the output to differ from the first check.
	UntilChange = "change"
	// UntilMatch waits for the output to match Pattern.
	UntilMatch = "match"
	// UntilJSONEquals waits for the JSON field Field of the output to equal Equals.
	UntilJSONEquals = "json_equals"
	// UntilAll waits for every selected item of a list in the JSON output to
	// have Field equal to one of Values.
	UntilAll = "all"
	// UntilExitZero waits for the script to exit with status 0. It needs a
	// script.
	UntilExitZero = "exit_zero"
	// UntilExit waits for a background job to end, with any status. It needs
	// a job.
	UntilExit = "exit"
	// UntilStall waits for a background job that still runs to write no
	// output for Idle. It needs a job.
	UntilStall = "stall"
)

// What the last check of a wait found.
const (
	OutcomeUnchanged = "unchanged"
	OutcomeChanged   = "changed"
	OutcomeError     = "error"
	// OutcomeBaseline is the first check of a change wait: there is nothing
	// yet to compare it with.
	OutcomeBaseline = "baseline"
	// OutcomeNotYet is a check of an UntilAll wait that did not end it.
	OutcomeNotYet = "not_yet"
)

// How a wait ended.
const (
	// EndMet means the condition held.
	EndMet = "condition_met"
	// EndSourceFailing means the source failed MaxErrors checks in a row.
	EndSourceFailing = "source_failing"
	// EndTimedOut means the deadline or the most checks came first.
	EndTimedOut = "timed_out"
	// EndNotMet means an UntilAll wait ended early with its condition not met:
	// an item reached a value of WakeOn, or an item that was there is gone.
	EndNotMet = "condition_not_met"
	// EndStopped is how a wait that ended without any of these reads.
	EndStopped = "stopped"
)

// Bounds of a wait.
const (
	// DefaultWaitTimeout is how long a wait lasts when the model names none.
	DefaultWaitTimeout = time.Hour
	// MaxWaitTimeout is the longest a wait may last.
	MaxWaitTimeout = 24 * time.Hour
	// MaxWatchChecks ends a wait after that many checks, as a timeout.
	MaxWatchChecks = 2000
	// MaxWatchOutput bounds the output kept as the baseline of a wait.
	MaxWatchOutput = 8000
	// MaxScriptBytes bounds the command of a wait on a script.
	MaxScriptBytes = 8000
	// MaxRounds is the number of earlier rounds that a wait keeps.
	MaxRounds = 20
)

// Round is one time that a wait ended and woke the model, which then armed the
// same wait again.
type Round struct {
	// At is when the round ended, Checks how many checks it made and End how it
	// ended (one of the End constants).
	At     time.Time `json:"at"`
	Checks int       `json:"checks"`
	End    string    `json:"end,omitempty"`
}

// Watch is the state of a wait: what it checks, the condition, and what the
// checks found so far. It is kept in the store so that the next leader of a
// cluster goes on from the baseline of the last one.
type Watch struct {
	// Tool and Args name a read-only tool of the chat that is polled; URL is
	// fetched with web_fetch.
	Tool string          `json:"tool,omitempty"`
	Args json.RawMessage `json:"args,omitempty"`
	URL  string          `json:"url,omitempty"`
	// Script is a shell command that is run for each check, with no model
	// call; it is the third source. It is kept here, which only the owner
	// reads, and never in a label or in a list that is shown: Describe and
	// the API name a script, not its text. Exactly one of Tool, URL and
	// Script is set.
	Script string `json:"script,omitempty"`
	// Job is the id of a background job of the chat that is watched; it is the
	// fourth source. JobLabel is the name the person sees. Node is where the
	// job runs (the instance, or "addon:<id>@<incarnation>"): it is copied
	// from the job when the wait is armed and never resolved again, so a
	// loop leader on another node asks the same one. No field here holds the
	// command of the job. Exactly one of Tool, URL, Script and Job is set.
	Job      string `json:"job,omitempty"`
	JobLabel string `json:"job_label,omitempty"`
	Node     string `json:"node,omitempty"`
	// Idle is the silence that ends an UntilStall wait.
	Idle time.Duration `json:"idle,omitempty"`
	// JobOffset is the absolute output offset where the next check of an
	// UntilMatch wait reads on, so each byte is matched once.
	JobOffset int64 `json:"job_offset,omitempty"`
	// What the last check saw of the job, for the wake-up: its exit status
	// (-1 when not known), how it ended, how long it ran, and the two ways a
	// job wait ends without its condition: the job is gone with its node, or
	// it exited and its output never matched.
	JobExit    int           `json:"job_exit,omitempty"`
	JobEnd     string        `json:"job_end,omitempty"`
	JobRan     time.Duration `json:"job_ran,omitempty"`
	JobGone    bool          `json:"job_gone,omitempty"`
	JobNoMatch bool          `json:"job_no_match,omitempty"`
	// Agent says that Job is the id of a background sub-agent of the chat, not
	// a job: the wait reads the sub-agent's transcript from the store, so it
	// has no Node. AgentSeq is the last transcript row seen and SeenAt when a
	// new one was first seen; the idle time is measured from SeenAt.
	Agent    bool      `json:"agent,omitempty"`
	AgentSeq int64     `json:"agent_seq,omitempty"`
	SeenAt   time.Time `json:"seen_at,omitzero"`
	// Mode is UntilChange, UntilMatch, UntilJSONEquals or UntilAll; Pattern, Field and
	// Equals are its arguments.
	Mode    string `json:"mode"`
	Pattern string `json:"pattern,omitempty"`
	Field   string `json:"field,omitempty"`
	Equals  string `json:"equals,omitempty"`
	// Items, Where, Values and WakeOn are the other arguments of UntilAll:
	// the path of the list in the output (empty for the output itself), the
	// item fields and values that select the items, the values of Field that
	// match, and those that end the wait at once.
	Items  string              `json:"items,omitempty"`
	Where  map[string][]string `json:"where,omitempty"`
	Values []string            `json:"values,omitempty"`
	WakeOn []string            `json:"wake_on,omitempty"`
	// Matched and Total are the counts of the last check of UntilAll. Total
	// includes the values of Where that no item has.
	Matched int `json:"matched,omitempty"`
	Total   int `json:"total,omitempty"`
	// ListSeen is set once a check of UntilAll has read the list, Selected once
	// it selected an item. Seen are the values of Where found in the list so
	// far, as field=value.
	ListSeen bool     `json:"list_seen,omitempty"`
	Selected bool     `json:"selected,omitempty"`
	Seen     []string `json:"seen,omitempty"`
	// Deadline ends the wait; MaxErrors failed checks in a row end it too.
	Deadline  time.Time `json:"deadline"`
	MaxErrors int       `json:"max_errors"`
	// Then is what the model is asked to do when the wait ends; Note is the
	// reason the model gave, which the person sees.
	Then string `json:"then,omitempty"`
	Note string `json:"note,omitempty"`
	// Checks counts the checks made; Errors the failed ones in a row.
	Checks  int    `json:"checks"`
	Errors  int    `json:"errors"`
	LastErr string `json:"last_err,omitempty"`
	// LastExit is the exit status of the last check of a script. A non-zero
	// status is a value of the check, not a failure of it.
	LastExit int `json:"last_exit,omitempty"`
	// FieldSeen is set once a json_equals check has read Field, whatever its
	// value. An older stored wait without it reads as "not seen".
	FieldSeen bool `json:"field_seen,omitempty"`
	// LastCheck is when the last check ended; Outcome is what it found (one of
	// the Outcome constants). Both are empty before the first check.
	LastCheck time.Time `json:"last_check,omitzero"`
	Outcome   string    `json:"outcome,omitempty"`
	// End is how the wait ended (one of the End constants); empty while it goes
	// on, and for a wait that ended some other way (the person's stop).
	End string `json:"end,omitempty"`
	// BaseHash and BaseOut are the first successful check, or the last one
	// that differed (the hash is stored before the model is woken).
	BaseHash string `json:"base_hash,omitempty"`
	BaseOut  string `json:"base_out,omitempty"`
	// Wake is the text of the run that the end of the wait asks for; Why is
	// the short reason shown to the person. Both are set when the wait ends.
	Wake string `json:"wake,omitempty"`
	Why  string `json:"why,omitempty"`
	// Armed is when the wait was armed. It is empty on a wait stored before the
	// field existed, which was armed when its loop was created.
	Armed time.Time `json:"armed,omitzero"`
	// Earlier are the last MaxRounds rounds of this wait, oldest first, and
	// EarlierChecks counts the checks of all of them, also those not kept.
	Earlier       []Round `json:"earlier,omitempty"`
	EarlierChecks int     `json:"earlier_checks,omitempty"`
	// Prior is the watch that woke the run that goes on, when that run armed
	// the same wait again. It is dropped when the run ends well. When the run
	// fails it takes its place back, so that the model is asked again.
	Prior *Watch `json:"prior,omitempty"`
}

// Follow makes w the next round of prior: w keeps the history of prior and
// gets what prior itself found as its last entry.
func (w *Watch) Follow(prior *Watch) {
	p := prior.Clone()
	p.Prior = nil
	w.Prior = p
	w.EarlierChecks = p.EarlierChecks + p.Checks
	w.Earlier = append(slices.Clone(p.Earlier), Round{At: p.LastCheck, Checks: p.Checks, End: p.End})
	if n := len(w.Earlier) - MaxRounds; n > 0 {
		w.Earlier = w.Earlier[n:]
	}
}

// Clone returns a copy that is safe to change.
func (w *Watch) Clone() *Watch {
	if w == nil {
		return nil
	}
	c := *w
	c.Args = append(json.RawMessage(nil), w.Args...)
	if w.Where != nil {
		c.Where = make(map[string][]string, len(w.Where))
		for k, v := range w.Where {
			c.Where[k] = slices.Clone(v)
		}
	}
	c.Values, c.WakeOn, c.Seen = slices.Clone(w.Values), slices.Clone(w.WakeOn), slices.Clone(w.Seen)
	c.Earlier = slices.Clone(w.Earlier)
	return &c
}

// Describe is one short line about what the wait waits for.
//
// A script is never named by its text: the line goes to lists that other
// people read.
func (w *Watch) Describe() string {
	switch {
	case w.Agent:
		if w.Mode == UntilStall {
			return fmt.Sprintf("sub-agent %s to go quiet for %s", w.Job, ShortDuration(w.Idle))
		}
		return fmt.Sprintf("sub-agent %s to finish", w.Job)
	case w.Job != "":
		switch w.Mode {
		case UntilStall:
			return fmt.Sprintf("job %s to go quiet for %s", w.Job, ShortDuration(w.Idle))
		case UntilMatch:
			return fmt.Sprintf("job %s to print a match of %q", w.Job, w.Pattern)
		}
		return fmt.Sprintf("job %s to exit", w.Job)
	}
	src := "the URL " + w.URL
	switch {
	case w.Script != "":
		src = "the script"
	case w.Tool != "":
		src = "the tool " + w.Tool
	}
	switch w.Mode {
	case UntilExitZero:
		return "the script to exit with status 0"
	case UntilMatch:
		return fmt.Sprintf("%s to match %q", src, w.Pattern)
	case UntilJSONEquals:
		return fmt.Sprintf("the field %s of %s to equal %q", w.Field, src, w.Equals)
	case UntilAll:
		return fmt.Sprintf("%s in %s to have %s %s", w.listName(), src, w.Field, orList(w.Values))
	}
	return "the output of " + src + " to change"
}

// listName names the items that an UntilAll wait counts. The values of Where
// are not named: the line goes to lists that other people read.
func (w *Watch) listName() string {
	s := "every item"
	if len(w.Where) > 0 {
		s = "every selected item"
	}
	if w.Items != "" {
		s += " of " + w.Items
	}
	return s
}

// Condition says what an UntilAll wait waits for, without its source.
func (w *Watch) Condition() string {
	return fmt.Sprintf("%s has %s %s", w.listName(), w.Field, orList(w.Values))
}

// orList writes the values that match: "done", or "done" or "seeding".
func orList(values []string) string {
	q := make([]string, len(values))
	for i, v := range values {
		q[i] = strconv.Quote(v)
	}
	return Cut(strings.Join(q, " or "))
}

// SelfPaced reports whether the model decides when the loop runs again.
func (l Loop) SelfPaced() bool { return l.Interval == 0 }

// Validate checks the fields a person or a client sets.
func (l Loop) Validate() error {
	switch {
	case l.ID == "" || l.Owner == "" || l.ChatID == "":
		return fmt.Errorf("%w: a loop needs an ID, an owner and a chat", ErrInvalid)
	case strings.TrimSpace(l.Prompt) == "":
		return fmt.Errorf("%w: the prompt is empty", ErrInvalid)
	case len(l.Prompt) > MaxPromptBytes:
		return fmt.Errorf("%w: the prompt is longer than %d bytes", ErrInvalid, MaxPromptBytes)
	case l.Interval < 0 || l.Interval > MaxInterval:
		return fmt.Errorf("%w: the interval must be at most %s", ErrInvalid, ShortDuration(MaxInterval))
	case !l.State.Valid():
		return fmt.Errorf("%w: unknown state %q", ErrInvalid, l.State)
	}
	return nil
}

// Limits are what the operator allows.
type Limits struct {
	// PerChat and PerUser bound the loops that are not ended.
	PerChat, PerUser int
}

// ParseInterval reads an interval such as 30s, 5m, 2h or 1h30m. It refuses
// what is shorter than minimum or longer than MaxInterval.
func ParseInterval(s string, minimum time.Duration) (time.Duration, error) {
	s = strings.TrimSpace(s)
	if !LooksLikeInterval(s) {
		return 0, fmt.Errorf("%w: %q is not an interval; write it like 30s, 5m or 2h", ErrInvalid, s)
	}
	d, err := time.ParseDuration(s)
	if err != nil {
		return 0, fmt.Errorf("%w: %q is not an interval; write it like 30s, 5m or 2h", ErrInvalid, s)
	}
	if d < minimum {
		return 0, fmt.Errorf("%w: the interval must be at least %s", ErrInvalid, ShortDuration(minimum))
	}
	if d > MaxInterval {
		return 0, fmt.Errorf("%w: the interval must be at most %s", ErrInvalid, ShortDuration(MaxInterval))
	}
	return d, nil
}

// LooksLikeInterval reports whether s is written as an interval: digits
// followed by s, m or h, one or more times (90s, 5m, 1h30m). The first word
// of "/loop 5m check the build" is one; the first word of "/loop check the
// build" is not, so that loop is self-paced.
func LooksLikeInterval(s string) bool {
	if s == "" {
		return false
	}
	digits := false
	for _, r := range s {
		switch {
		case r >= '0' && r <= '9':
			digits = true
		case (r == 's' || r == 'm' || r == 'h') && digits:
			digits = false
		default:
			return false
		}
	}
	return !digits
}

// Clamp bounds the wait that the model of a self-paced loop asks for.
func Clamp(d, minimum time.Duration) time.Duration {
	if d < minimum {
		return minimum
	}
	if d > MaxInterval {
		return MaxInterval
	}
	return d
}

// NextSlot returns the first due time after now on the grid of interval that
// starts at from. A loop that missed slots (the chat was busy, the server was
// down) runs at the next slot instead of running the missed ones.
func NextSlot(from time.Time, interval time.Duration, now time.Time) time.Time {
	if interval <= 0 {
		return now
	}
	next := from.Add(interval)
	if next.After(now) {
		return next
	}
	missed := now.Sub(from) / interval
	return from.Add((missed + 1) * interval)
}

// ShortDuration writes d the short way: 5m, 2h, 1h30m, 90s.
func ShortDuration(d time.Duration) string {
	s := d.String()
	if strings.HasSuffix(s, "m0s") {
		s = strings.TrimSuffix(s, "0s")
	}
	if strings.HasSuffix(s, "h0m") {
		s = strings.TrimSuffix(s, "0m")
	}
	return s
}

// Cut shortens a reason or a note to MaxReasonBytes, at a rune boundary.
func Cut(s string) string {
	s = strings.TrimSpace(s)
	if len(s) <= MaxReasonBytes {
		return s
	}
	cut := MaxReasonBytes - len("…")
	for cut > 0 && !utf8.RuneStart(s[cut]) {
		cut--
	}
	return s[:cut] + "…"
}

// Day is the budget day of t: its UTC date.
func Day(t time.Time) string { return t.UTC().Format("2006-01-02") }

// NextDay is the start of the UTC day after t.
func NextDay(t time.Time) time.Time {
	y, m, d := t.UTC().Date()
	return time.Date(y, m, d+1, 0, 0, 0, 0, time.UTC)
}
