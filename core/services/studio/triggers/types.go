package triggers

import (
	"errors"
	"fmt"
	"path"
	"regexp"
	"slices"
	"strings"
	"time"
	_ "time/tzdata" // zone data in the binary: the image and a plain host may have none
	"unicode"
	"unicode/utf8"

	"github.com/mudler/LocalAI/core/services/studio/workflows/fields"
	"github.com/mudler/LocalAI/pkg/addons/contract"
)

// Kind is the kind of a trigger.
type Kind string

// Trigger kinds.
const (
	KindSchedule Kind = "schedule"
	KindFile     Kind = "file"
	// KindEvent is a trigger that a device client starts by sending an event
	// to the hook of the trigger.
	KindEvent Kind = "event"
)

// Status is the state of a run.
type Status string

// Run states. A run is queued when it waits for a free slot, running while the
// host works on it, and done, failed, blocked or skipped at the end. A skipped
// run never started; its Reason says why. A blocked run ended, but an action it
// tried was refused because nobody had granted it; its Reason names the grant.
const (
	StatusQueued  Status = "queued"
	StatusRunning Status = "running"
	StatusDone    Status = "done"
	StatusFailed  Status = "failed"
	StatusSkipped Status = "skipped"
	StatusBlocked Status = "blocked"
)

// Final tells whether the status is an end state.
func (s Status) Final() bool {
	return s == StatusDone || s == StatusFailed || s == StatusSkipped || s == StatusBlocked || s == StatusHandled
}

// Defaults and limits.
const (
	DefaultQuiet    = 30 * time.Second
	MaxQuiet        = 24 * time.Hour
	DefaultDailyCap = 24
	MaxDailyCap     = 1000
	// MinRunLimit and MaxRunLimit bound a trigger's RunLimit. They are the
	// bounds of the administrator's run limit too.
	MinRunLimit    = time.Minute
	MaxRunLimit    = 24 * time.Hour
	MaxNameLen     = 80
	MaxPromptBytes = 8000
	// MaxRefLen is the longest AgentID, Model or SourceChatID, in characters.
	MaxRefLen = 200
	// ReasonLen is the longest Reason, in characters.
	ReasonLen = 200
	// DefaultFileGap is the shortest time between two runs that a file
	// trigger starts, when its MinGap is zero. Files that arrive meanwhile wait
	// for it, so a writer that reacts to the run's own output, such as a page
	// that saves after each change it sees, cannot start runs in a loop.
	DefaultFileGap = time.Minute
	// MaxFileGap bounds MinGap.
	MaxFileGap = 24 * time.Hour
	// MaxPlanText is the longest Reads, in characters, and MaxPlanPath the
	// longest Writes, in bytes.
	MaxPlanText = 200
	MaxPlanPath = 256
	// MaxEstTokens bounds EstTokens.
	MaxEstTokens = 10_000_000
	// MaxPayloadBytes is the longest payload text kept in a run and shown in
	// its prompt, in bytes.
	MaxPayloadBytes = 8000
	// MaxEventSecret is the longest secret of an event trigger, in bytes. The
	// size tag of the Secret column in gorm.go is the same number.
	MaxEventSecret = 255
	// MaxEventBody is the largest request body the hook reads, in bytes: the
	// payload limit of events.emit too.
	MaxEventBody = contract.MaxEventPayload
	// MaxMatches is the most matches an event trigger has.
	MaxMatches = 8
	// MaxEventField is the longest Source, EventType or match, in bytes.
	MaxEventField = 120
)

// widgetRE is the id of a Home widget, as home.json allows it.
var widgetRE = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,39}$`)

// Trigger starts runs for its owner.
type Trigger struct {
	ID string
	// Owner is the workspace principal that the runs act as.
	Owner   string
	Name    string
	Prompt  string
	Enabled bool
	Kind    Kind
	// Schedule is the text that ParseSchedule reads, and TZ the IANA name of
	// the time zone it is read in. Both are set for a schedule trigger. A file
	// trigger may set TZ too: it is the zone of the days of its daily cap.
	Schedule string
	TZ       string
	// Folder is the workspace path to watch, and Quiet how long a file must
	// stay unchanged before it starts a run (zero means DefaultQuiet). Both
	// are set for a file trigger.
	Folder string
	Quiet  time.Duration
	// DailyCap is the number of runs one day may admit, by due day (zero means
	// the default of EffectiveCap, which grows with the cadence of a schedule).
	// A day is a day of TZ; a file trigger
	// without TZ uses the location of the Runner's clock.
	DailyCap int
	// RunLimit is the longest one run may take. Zero means the administrator's
	// run limit, which is also the ceiling: see EffectiveRunLimit.
	RunLimit time.Duration
	// AgentID is the saved agent whose tools and instructions the runs get. Empty:
	// the runs use the tool set of SourceChatID's chat as it was when the trigger
	// was made (see Model), or the default one.
	AgentID string
	// SourceChatID is the chat that proposed the trigger, if any, and Model the
	// model of that chat or the one chosen on the page. The host reads them; the
	// package only stores them.
	SourceChatID string
	Model        string
	// ByOther says that somebody other than the owner set the trigger up, or
	// wrote its prompt, from a chat of a messaging app, and ByName is what the
	// platform calls them. The runs are theirs. The host sets both; the
	// package only stores them.
	ByOther bool
	ByName  string
	// Proposed marks a trigger that a model proposed in a chat and its owner has
	// not confirmed. It is never enabled, so it never runs; confirming it clears
	// the mark and switches it on. The package only stores the mark.
	Proposed bool
	// Outcome is the answer to a proposal, kept so the chat can show a receipt
	// after a reload: OutcomeAccepted on the trigger that confirming made (same
	// id as the proposal), OutcomeDeclined and OutcomeUndone on a row that
	// stays a Proposed, never enabled record. Empty: a proposal that waits, or a
	// trigger nobody proposed. OutcomeAt is when it was answered, and Touched
	// says that the owner edited or switched the accepted trigger since. The
	// package only stores them.
	Outcome   string
	OutcomeAt time.Time
	Touched   bool
	// Since is when the trigger began to watch. Times and changes before it
	// start no run. Arm sets it.
	Since time.Time
	// MinGap is the shortest time between two runs of a file or event trigger (zero
	// means DefaultFileGap). A file that settles sooner waits for it.
	MinGap time.Duration
	// The plan of a run, shown to the person before they confirm and on the
	// Home widget the run feeds: what a run reads (free text), the file it
	// writes (a path in the owner's home), the id of the Home widget that shows
	// that file, and about how many tokens one run uses. All are optional; the
	// package only stores them.
	Reads     string
	Writes    string
	Widget    string
	EstTokens int
	// Change is set on a record that is not a trigger but a change of one
	// that a model asked for in a chat (see Change). Such a record is also
	// Proposed and never enabled, so it never runs. The package only stores it.
	Change Change
	// Route says where a trigger that a connector chat proposed came from and
	// where its runs report. The zero value is a trigger made in Studio, whose
	// runs go to the Inbox. The package only stores it.
	Route Route
	// Acts are the action classes (act.files, act.addons, act.addons:<id>,
	// act.send, act.spend) that the owner allowed for the runs of this
	// trigger. A run with none only reads. The host checks them at each tool
	// call; the package only stores them.
	Acts []string
	// Source and EventType say which events an event trigger takes: the name
	// of the sender (for example "github") and the type of the event (empty:
	// any type). Matches narrows them: each is "field=value", where field is a
	// dot path into the JSON payload such as pull_request.base.ref. Secret is
	// the key that the sender signs with. It is stored as it is, because
	// verifying a signature needs the key, and it never appears in the output
	// of String. All four are set only on an event trigger.
	Source    string
	EventType string
	Matches   []string
	Secret    string
	// Conditions are the typed "Only when…" tests of an event trigger, and
	// Fields the data the owner says a webhook call sends. Capture is a test
	// request that is waited for or was received.
	Conditions []fields.Condition
	Fields     []DataField
	Capture    *Capture
	// Setup holds the choices that a start of an add-on event needs (a
	// connection, a folder), by the setup name of the declaration. A watched
	// event is polled with them.
	Setup map[string]string
	// Watch is the reminder rule of an event trigger that is a watch; nil on
	// every other trigger.
	Watch *WatchRule
	// Reminder holds the fields of a reminder (KindReminder); nil on every
	// other trigger.
	Reminder *Reminder
}

// String describes the trigger without its prompt and without its Secret, so
// that a log line or a %v of a trigger cannot leak the key.
func (t Trigger) String() string {
	return fmt.Sprintf("trigger{id=%q owner=%q kind=%q name=%q enabled=%t source=%q type=%q}",
		t.ID, t.Owner, t.Kind, t.Name, t.Enabled, t.Source, t.EventType)
}

// GoString is String for %#v.
func (t Trigger) GoString() string { return t.String() }

// Where the runs of a trigger report. Inbox is the default: the owner's Inbox
// and the chat the owner chose for notices. Origin is the chat and thread
// where the trigger was proposed.
const (
	TargetInbox  = "inbox"
	TargetOrigin = "origin"
	// TargetChannel reports in a channel that the owner listed for the
	// binding, named by Route.Channel.
	TargetChannel = "channel"
)

// When a run is reported. Always reports every run, OnChange a run whose
// answer differs from the one before, and OnProblem only a run that failed.
const (
	ModeAlways    = "always"
	ModeOnChange  = "on_change"
	ModeOnProblem = "on_problem"
)

// Bounds of Trigger.Acts.
const (
	MaxActs     = 16
	MaxActBytes = 80
)

// MaxRefBytes bounds the binding, chat and thread of a Route: the width of
// the sender column of the connector stores.
const MaxRefBytes = 64

// Route is the connector side of a trigger: the place it was proposed from
// and the delivery of its runs. Binding, Chat and Thread name the place in
// the host's own words, with no platform in them; they are set only for a
// trigger that a connector chat proposed. Code is what a person types in that
// place to confirm or cancel the proposal while it waits. Expires is when a
// waiting proposal lapses; zero means it never does.
type Route struct {
	Binding string `json:",omitempty"`
	Chat    string `json:",omitempty"`
	Thread  string `json:",omitempty"`
	Code    string `json:",omitempty"`
	// ProposedAt is when the proposal was made.
	ProposedAt time.Time `json:",omitzero"`
	Expires    time.Time `json:",omitzero"`
	// Target and Mode are the delivery; empty means TargetInbox and
	// ModeAlways.
	Target string `json:",omitempty"`
	Mode   string `json:",omitempty"`
	// Channel is the channel of TargetChannel, as the owner listed it.
	Channel string `json:",omitempty"`
	// Connection is the binding that a trigger proposed in Studio reports to
	// with TargetChannel. It is not a place the trigger came from: Binding
	// stays empty, so the trigger is not a connector trigger and none of the
	// rules of one (code, hourly limit, run gate) apply to it. A route has
	// Binding or Connection, never both.
	Connection string `json:",omitempty"`
	// Auto says that the trigger was made without asking, under the approval
	// mode of its binding; Until is when such a recurring trigger is removed
	// (zero: never). ReadOnly says that the proposal declared that its runs
	// only read and report. Code stays on an Auto trigger so that a person can
	// cancel it from the chat.
	Auto     bool      `json:",omitempty"`
	ReadOnly bool      `json:",omitempty"`
	Until    time.Time `json:",omitzero"`
}

// FromConnector says whether a connector chat proposed the trigger.
func (r Route) FromConnector() bool { return r.Binding != "" }

// ChannelBinding is the binding whose channel TargetChannel writes in: the
// binding of the connector chat that proposed the trigger, or else the
// connection that the owner chose in Studio.
func (r Route) ChannelBinding() string {
	if r.Binding != "" {
		return r.Binding
	}
	return r.Connection
}

// TargetOrDefault gives Target, or TargetInbox when it is empty.
func (r Route) TargetOrDefault() string {
	if r.Target == "" {
		return TargetInbox
	}
	return r.Target
}

// ModeOrDefault gives Mode, or ModeAlways when it is empty.
func (r Route) ModeOrDefault() string {
	if r.Mode == "" {
		return ModeAlways
	}
	return r.Mode
}

// Validate checks the delivery and the place of a Route.
func (r Route) Validate() error {
	switch r.Target {
	case "", TargetInbox:
	case TargetOrigin:
		if r.Binding == "" || r.Chat == "" {
			return errors.New("a run can report to the chat of the proposal only when a connector chat proposed it")
		}
	case TargetChannel:
		if r.ChannelBinding() == "" || r.Channel == "" {
			return errors.New("a run can report to a channel only when it names the connection and the channel")
		}
	default:
		return fmt.Errorf("delivery target must be %q, %q or %q", TargetInbox, TargetOrigin, TargetChannel)
	}
	switch r.Mode {
	case "", ModeAlways, ModeOnChange, ModeOnProblem:
	default:
		return fmt.Errorf("delivery mode must be %q, %q or %q", ModeAlways, ModeOnChange, ModeOnProblem)
	}
	if r.Binding != "" && r.Connection != "" {
		return errors.New("a trigger reports to the connection that proposed it or to one the owner chose, not both")
	}
	if r.Connection != "" && r.Target != TargetChannel {
		return errors.New("a connection goes with the delivery target channel")
	}
	for _, v := range []string{r.Binding, r.Chat, r.Thread, r.Code, r.Channel, r.Connection} {
		if len(v) > MaxRefBytes || hasControl(v, false) {
			return errors.New("the connector place of a trigger is too long or has control characters")
		}
	}
	return nil
}

// Expired says whether t is a proposal that waited past its time at now.
// A one-off proposal whose time has passed has expired too: confirming it
// could not start a run.
func (t Trigger) Expired(now time.Time) bool {
	if !t.Pending() {
		return false
	}
	if !t.Route.Expires.IsZero() && !now.Before(t.Route.Expires) {
		return true
	}
	at, ok := t.OnceAt()
	return ok && !at.After(now)
}

// OnceAt gives the time a one-off trigger runs, and false for a trigger that
// is not a schedule of the "once" form.
func (t Trigger) OnceAt() (time.Time, bool) {
	if t.Kind != KindSchedule {
		return time.Time{}, false
	}
	sch, err := ParseSchedule(t.Schedule)
	if err != nil {
		return time.Time{}, false
	}
	loc, err := t.Location()
	if err != nil {
		return time.Time{}, false
	}
	return sch.OnceAt(loc)
}

// OneOff says whether the trigger runs once, at one time, and no more.
func (t Trigger) OneOff() bool {
	_, ok := t.OnceAt()
	return ok
}

// Change says what a change record does to the trigger it names. While it
// waits, the record holds the definition the change would give the trigger;
// once applied, it holds the definition the trigger had before, so the change
// can be undone. The package only stores it.
type Change struct {
	// Op is ChangeUpdate, ChangeDelete, ChangePause or ChangeResume; empty on
	// a record that is not a change.
	Op string `json:",omitempty"`
	// Target is the ID of the trigger the change is for.
	Target string `json:",omitempty"`
	// Stamp is a fingerprint of the target's definition: as it was when the
	// change was asked for while the change waits, and as the change left it
	// once applied. A different fingerprint means someone changed the trigger
	// in between.
	Stamp string `json:",omitempty"`
	// On is whether the trigger is on: after the change while it waits, and
	// before the change once applied. The record itself is never enabled.
	On bool `json:",omitempty"`
	// Chat is the chat that asked for the change.
	Chat string `json:",omitempty"`
	// Binding, Place, Thread and Code are set on a change that a chat of a
	// messaging app asked for and that waits for the owner's answer there: the
	// connection, the platform chat and thread where it was written, and the
	// code that answers it ("confirm CODE"). Expires is when it lapses, in Unix
	// seconds.
	Binding string `json:",omitempty"`
	Place   string `json:",omitempty"`
	Thread  string `json:",omitempty"`
	Code    string `json:",omitempty"`
	Expires int64  `json:",omitempty"`
}

// FromConnector says whether the change waits for an answer in a chat of a
// messaging app.
func (c Change) FromConnector() bool { return c.Binding != "" && c.Code != "" }

// The kinds of change.
const (
	ChangeUpdate = "update"
	ChangeDelete = "delete"
	ChangePause  = "pause"
	ChangeResume = "resume"
	// ChangeCreate is a change that adds a reminder to a watch; only a
	// change record of kind reminder has it.
	ChangeCreate = "create"
)

// IsChange says whether t is a change record, not a trigger or a proposal.
func (t Trigger) IsChange() bool { return t.Change.Op != "" }

// The answers a proposal can have.
const (
	OutcomeAccepted = "accepted"
	OutcomeDeclined = "declined"
	OutcomeUndone   = "undone"
	// OutcomeExpired is a proposal that nobody answered in time.
	OutcomeExpired = "expired"
)

// Pending says whether t is a proposal that waits for an answer.
// A change record is never a proposal.
func (t Trigger) Pending() bool { return t.Proposed && t.Outcome == "" && !t.IsChange() }

// Answered says whether t is a proposal that was declined or undone: a record
// of the answer, not a trigger and not a waiting proposal. A change record is
// neither.
func (t Trigger) Answered() bool { return t.Proposed && t.Outcome != "" && !t.IsChange() }

// GapOrDefault gives MinGap, or DefaultFileGap when it is zero.
func (t Trigger) GapOrDefault() time.Duration {
	if t.MinGap <= 0 {
		return DefaultFileGap
	}
	return t.MinGap
}

// QuietOrDefault gives Quiet, or DefaultQuiet when it is zero.
func (t Trigger) QuietOrDefault() time.Duration {
	if t.Quiet <= 0 {
		return DefaultQuiet
	}
	return t.Quiet
}

// CapOrDefault gives DailyCap, or DefaultDailyCap when it is zero. It does not
// know the schedule: EffectiveCap does.
func (t Trigger) CapOrDefault() int {
	if t.DailyCap <= 0 {
		return DefaultDailyCap
	}
	return t.DailyCap
}

// DefaultCapFor is the daily limit of a schedule trigger that sets none: one
// run for each time the schedule can fire in a day, so a cap does not cut a
// fast schedule short, and never less than DefaultDailyCap or more than
// MaxDailyCap. gap is the shortest time between two runs (Schedule.MinGap);
// zero, a schedule that runs once, gives DefaultDailyCap.
func DefaultCapFor(gap time.Duration) int {
	if gap <= 0 {
		return DefaultDailyCap
	}
	per := int((24*time.Hour + gap - 1) / gap)
	return min(max(per, DefaultDailyCap), MaxDailyCap)
}

// EffectiveCap is the daily limit of the trigger at now, before the
// administrator's ceiling: DailyCap when it is set, else a default that grows
// with the cadence of a schedule (DefaultCapFor) and is DefaultDailyCap for
// the other kinds.
func (t Trigger) EffectiveCap(now time.Time) int {
	if t.DailyCap > 0 || t.Kind != KindSchedule {
		return t.CapOrDefault()
	}
	sch, err := ParseSchedule(t.Schedule)
	if err != nil {
		return DefaultDailyCap
	}
	loc, err := t.Location()
	if err != nil {
		return DefaultDailyCap
	}
	return DefaultCapFor(sch.MinGap(now, loc))
}

// EffectiveRunLimit is the time one run of the trigger may take: RunLimit, but
// never more than ceiling, the administrator's limit that applies now. A zero
// RunLimit gives ceiling.
func (t Trigger) EffectiveRunLimit(ceiling time.Duration) time.Duration {
	if t.RunLimit <= 0 || (ceiling > 0 && t.RunLimit > ceiling) {
		return ceiling
	}
	return t.RunLimit
}

// Location loads the time zone of a schedule trigger. An empty TZ is UTC.
func (t Trigger) Location() (*time.Location, error) {
	if t.TZ == "" {
		return time.UTC, nil
	}
	loc, err := time.LoadLocation(t.TZ)
	if err != nil {
		return nil, fmt.Errorf("time zone %q is not known", t.TZ)
	}
	return loc, nil
}

// LocationOrUTC is Location, or UTC for a zone that is not known.
func (t Trigger) LocationOrUTC() *time.Location {
	if loc, err := t.Location(); err == nil {
		return loc
	}
	return time.UTC
}

// Validate checks the fields of a trigger. The error text is meant for a
// person: it names the field.
func (t Trigger) Validate() error {
	name := strings.TrimSpace(t.Name)
	switch {
	case hasControl(t.Name, false):
		return errors.New("name cannot have control characters or a line break")
	case hasControl(t.Prompt, true):
		return errors.New("prompt cannot have control characters")
	case t.Kind == KindFile && hasControl(t.Folder, false):
		return errors.New("folder cannot have control characters or a line break")
	case t.Owner == "":
		return errors.New("owner is required")
	case name == "":
		return errors.New("name is required")
	case utf8.RuneCountInString(name) > MaxNameLen:
		return fmt.Errorf("name can have at most %d characters", MaxNameLen)
	case strings.TrimSpace(t.Prompt) == "":
		return errors.New("prompt is required")
	case len(t.Prompt) > MaxPromptBytes:
		return fmt.Errorf("prompt can have at most %d bytes", MaxPromptBytes)
	case utf8.RuneCountInString(t.AgentID) > MaxRefLen:
		return fmt.Errorf("agent can have at most %d characters", MaxRefLen)
	case utf8.RuneCountInString(t.Model) > MaxRefLen:
		return fmt.Errorf("model can have at most %d characters", MaxRefLen)
	case utf8.RuneCountInString(t.SourceChatID) > MaxRefLen:
		return fmt.Errorf("source chat can have at most %d characters", MaxRefLen)
	case t.DailyCap < 0 || t.DailyCap > MaxDailyCap:
		return fmt.Errorf("daily limit must be 0 to %d", MaxDailyCap)
	case t.RunLimit != 0 && (t.RunLimit < MinRunLimit || t.RunLimit > MaxRunLimit):
		return fmt.Errorf("time limit must be empty or %s to %s", ShortDuration(MinRunLimit), ShortDuration(MaxRunLimit))
	case t.MinGap < 0 || t.MinGap > MaxFileGap:
		return fmt.Errorf("the time between runs must be 0 to %s", MaxFileGap)
	case hasControl(t.Reads, false) || utf8.RuneCountInString(t.Reads) > MaxPlanText:
		return fmt.Errorf("reads is one line of at most %d characters", MaxPlanText)
	case hasControl(t.Writes, false) || len(t.Writes) > MaxPlanPath:
		return fmt.Errorf("writes is a path of at most %d bytes", MaxPlanPath)
	case t.Widget != "" && !widgetRE.MatchString(t.Widget):
		return errors.New("widget is the id of a Home widget: lowercase letters, digits and dashes")
	case t.EstTokens < 0 || t.EstTokens > MaxEstTokens:
		return fmt.Errorf("estimated tokens must be 0 to %d", MaxEstTokens)
	}
	if err := t.Route.Validate(); err != nil {
		return err
	}
	if len(t.Acts) > MaxActs {
		return fmt.Errorf("a trigger has at most %d acts", MaxActs)
	}
	for _, a := range t.Acts {
		if a == "" || len(a) > MaxActBytes || hasControl(a, false) || strings.Contains(a, ",") {
			return errors.New("an act is a short name such as act.files")
		}
	}
	if t.Kind != KindEvent && (len(t.Conditions) > 0 || len(t.Fields) > 0 || len(t.Setup) > 0) {
		return errors.New("conditions and fields are for a trigger that takes events")
	}
	switch t.Kind {
	case KindSchedule:
		if _, err := ParseSchedule(t.Schedule); err != nil {
			return err
		}
		if _, err := t.Location(); err != nil {
			return err
		}
	case KindFile:
		if _, err := t.Location(); err != nil {
			return err
		}
		if t.Folder == "" || t.Folder[0] != '/' || path.Clean(t.Folder) != t.Folder || t.Folder == "/" {
			return errors.New("folder must be a workspace path such as /users/1/Contracts")
		}
		if t.Quiet < 0 || t.Quiet > MaxQuiet {
			return fmt.Errorf("quiet period must be 0 to %s", MaxQuiet)
		}
	case KindEvent:
		if t.Reminder != nil {
			return errors.New("an event trigger is not a reminder")
		}
		if t.Watch != nil {
			if err := t.Watch.Validate(); err != nil {
				return err
			}
		}
		if err := t.validateStart(); err != nil {
			return err
		}
		return t.validateEvent()
	case KindReminder:
		if _, err := t.Location(); err != nil {
			return err
		}
		return t.validateReminder()
	default:
		return fmt.Errorf("kind must be %q, %q, %q or %q", KindSchedule, KindFile, KindEvent, KindReminder)
	}
	if t.Watch != nil || t.Reminder != nil {
		return errors.New("a reminder rule belongs to a watch")
	}
	if t.Source != "" || t.EventType != "" || len(t.Matches) > 0 || t.Secret != "" {
		return errors.New("source, event type, matches and secret belong to an event trigger")
	}
	return nil
}

// validateEvent checks the fields of an event trigger. It asks nothing of
// Folder, Schedule or Quiet.
func (t Trigger) validateEvent() error {
	if t.Source == "" {
		return errors.New("source is required for an event trigger")
	}
	if len(t.Source) > MaxEventField || hasControl(t.Source, false) {
		return fmt.Errorf("source is one line of at most %d bytes", MaxEventField)
	}
	if len(t.EventType) > MaxEventField || hasControl(t.EventType, false) {
		return fmt.Errorf("event type is one line of at most %d bytes", MaxEventField)
	}
	if len(t.Matches) > MaxMatches {
		return fmt.Errorf("an event trigger has at most %d matches", MaxMatches)
	}
	for _, m := range t.Matches {
		field, _, ok := strings.Cut(m, "=")
		if !ok || field == "" {
			return errors.New("a match is field=value, such as action=opened")
		}
		segs := strings.Split(field, ".")
		if slices.Contains(segs, "") || slices.Contains(segs, "__proto__") || slices.Contains(segs, "constructor") || slices.Contains(segs, "prototype") {
			return errors.New("a match field is a dot path, such as pull_request.state")
		}
		if len(m) > MaxEventField || hasControl(m, false) {
			return fmt.Errorf("a match is one line of at most %d bytes", MaxEventField)
		}
	}
	if len(t.Secret) > MaxEventSecret || hasControl(t.Secret, false) {
		return fmt.Errorf("secret is one line of at most %d bytes", MaxEventSecret)
	}
	return nil
}

// hasControl tells whether s has a control character other than a tab, or a
// newline or carriage return when newline is true (CRLF text). NUL is a control character.
func hasControl(s string, newline bool) bool {
	for _, r := range s {
		if r == '\t' || ((r == '\n' || r == '\r') && newline) {
			continue
		}
		if unicode.IsControl(r) {
			return true
		}
	}
	return false
}

// Arm returns t with Since set: now when the trigger is new, is switched on,
// or has another kind, schedule, time zone, folder, source or event type than old; otherwise the
// Since of old. A host calls it before PutTrigger, so that a changed or newly
// enabled trigger does not run for the time before the change. The host must
// store Schedule.Text() (the canonical text) as Trigger.Schedule: Arm compares
// the texts, so a saved spelling that differs only in form would re-arm.
func Arm(old *Trigger, t Trigger, now time.Time) Trigger {
	if old == nil || (!old.Enabled && t.Enabled) || old.Kind != t.Kind ||
		old.Schedule != t.Schedule || old.TZ != t.TZ || old.Folder != t.Folder ||
		old.Source != t.Source || old.EventType != t.EventType {
		t.Since = now.UTC()
		return t
	}
	t.Since = old.Since
	return t
}

// Run is one start of a trigger.
type Run struct {
	ID        string
	TriggerID string
	// DueKey makes the run unique for its trigger: the due time (RFC 3339, UTC)
	// of a schedule run, "<node ID>@<blob hash>" of a file run, and
	// "manual@<run ID>" of a run started by hand.
	DueKey string
	// Due is the due time of a schedule run, and the time the run was claimed
	// for the others.
	Due    time.Time
	Status Status
	// Reason is a short text, at most ReasonLen characters.
	Reason  string
	ChatID  string
	File    string // workspace path of the file of a file run
	Started time.Time
	Ended   time.Time
	// Tokens is what the run's model requests used, prompt and completion,
	// when the host counted it; 0 is unknown.
	Tokens int
	// Payload is the text of the event that started an event run, cut to
	// MaxPayloadBytes, or the start object of a workflow (Event.Input). It
	// is data from outside; empty on other runs.
	Payload string
	// Trace and Hops place an event run in a chain of reactions: the trace
	// of the first event and the hops of the event that started the run
	// (see Event). Empty and 0 when no reaction caused the event.
	Trace string `json:",omitempty"`
	Hops  int    `json:",omitempty"`
}

// Reasons that the Runner writes, and one that a host writes.
const (
	ReasonCaughtUp   = "caught up after a missed run"
	ReasonStillGoing = "previous run still going"
	// ReasonWaiting is the reason of a due run that is skipped while an earlier
	// run of the trigger is queued, for example one that a restart put back.
	ReasonWaiting     = "an earlier run is waiting to start"
	ReasonInterrupted = "interrupted by a restart"
	ReasonDropped     = "trigger deleted"
	ReasonNotReadable = "folder not readable"
)

// CutReason cuts s to ReasonLen characters.
func CutReason(s string) string {
	s = strings.TrimSpace(s)
	return CutText(s, ReasonLen)
}

// SkipError is an error from Options.Start that makes the run skipped, not
// failed.
type SkipError struct{ Reason string }

func (e *SkipError) Error() string { return e.Reason }

// ShortDuration writes a duration the short way: 15m, not 15m0s.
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
