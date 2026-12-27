// Package store keeps what the studio loop needs between requests: chat
// records and transcripts (the session.Store contract) plus the messages a user
// sent while a turn ran, and the claim that lets one turn run per chat.
//
// Two implementations exist: NewJSON (files under a data path, or memory when
// the path is empty) and NewGORM (SQLite or PostgreSQL). storetest.Run checks
// both.
package store

import (
	"context"
	"errors"
	"slices"
	"time"

	"github.com/mudler/LocalAI/core/services/studio/connsets"
	"github.com/mudler/LocalAI/core/services/studio/egress"
	"github.com/mudler/LocalAI/core/services/studio/session"
)

// Errors. A chat that does not exist, or belongs to another principal, is
// session.ErrNotFound for every method.
var (
	// ErrDelivered means the pending message was already taken for delivery.
	ErrDelivered = errors.New("studio store: the message was already delivered")
	// ErrHeld means another editor holds the pending message (see HoldPending).
	ErrHeld = errors.New("studio store: the message is held by another editor")
	// ErrTurnRunning means another turn holds the chat.
	ErrTurnRunning = errors.New("studio store: a turn is already running")
	// ErrAgentBusy means a claim passed a limit of runs at once: the agent's
	// own or the server's. Nothing was claimed.
	ErrAgentBusy = errors.New("studio store: the agent runs as many turns as it may")
	// ErrWaitLineFull means the line of runs that wait for the agent has as
	// many as it may have.
	ErrWaitLineFull = errors.New("studio store: too many runs wait for the agent")
	// ErrNotClaimed means the run ID does not hold the chat.
	ErrNotClaimed = errors.New("studio store: the run does not hold the chat")
	// ErrNotResumable means the chat is not at an interrupted turn that may
	// still resume by itself: it ran a turn since, its tries are used, or its
	// window passed.
	ErrNotResumable = errors.New("studio store: the chat has no turn to resume")
)

// The limits of an automatic resume. A turn that a restart interrupted may
// resume at most MaxResumeAttempts times, and only for ResumeWindow after the
// interruption: later, a person decides.
const (
	MaxResumeAttempts = 3
	ResumeWindow      = 30 * time.Minute
)

// resumeBackoff is the wait before automatic resume number n+1 (index n).
var resumeBackoff = [MaxResumeAttempts]time.Duration{15 * time.Second, time.Minute, 5 * time.Minute}

// ResumeBackoff is how long a turn that was interrupted after attempts
// automatic resumes waits before the next one.
func ResumeBackoff(attempts int) time.Duration {
	return resumeBackoff[min(max(attempts, 0), len(resumeBackoff)-1)]
}

// resumeOpen reports whether a chat with these resume fields may resume by
// itself at now: it has a resume scheduled, tries left, and is inside the
// window. due says that the wait is over as well.
func resumeOpen(attempts int, interruptedAt, notBefore, now time.Time) (open, due bool) {
	if notBefore.IsZero() || attempts >= MaxResumeAttempts || now.Sub(interruptedAt) > ResumeWindow {
		return false, false
	}
	return true, !notBefore.After(now)
}

// Pending is a message the user sent while a turn ran.
type Pending struct {
	ID        string
	Text      string
	Seq       int64 // send order within the chat
	Delivered bool
	// Unconfirmed is true from the moment a request took the message until the
	// host confirms the model has it recorded. A turn that is reaped gives such
	// a message back.
	Unconfirmed bool
	At          time.Time
	// Sender says who wrote the message when a messaging connection delivered
	// it, so the line the turn records can name them (session.Entry.Sender).
	Sender *session.Sender
	// To is where the answer goes to, for a message with no sender that a
	// turn of a messaging chat caused, such as the report of a sub-agent.
	To *session.Destination
	// Typed says the owner of the chat typed the message at the web UI. It is
	// kept with the message so that whichever process takes it can tell, and
	// only AddPendingTyped sets it.
	Typed bool
	// SetBy is kept with the report of a sub-agent that waits, so that
	// whichever process takes it can tell what its turn may use (see
	// session.SetBy). An edit of the words removes it.
	SetBy *session.SetBy
	// Held says that a person edits the message now (see HoldPending): neither
	// it nor what was sent after it is taken. Only a read sets it.
	Held bool `json:"-"`
	// HeldBy names the hold and HeldUntil is when it lapses, on the clock of
	// the store. A hold that lapsed keeps both until HoldsEnded was dealt with.
	HeldBy    string
	HeldUntil time.Time
	// StartOwed says that a turn would have started from this message had no
	// hold stopped it: the end of the hold starts it (see OweStart).
	StartOwed bool
}

// heldAt says whether the hold of the message is live at now.
func (p Pending) heldAt(now time.Time) bool { return p.HeldBy != "" && p.HeldUntil.After(now) }

// markHeld sets Held of each message, as it is at now.
func markHeld(ps []Pending, now time.Time) []Pending {
	for i := range ps {
		ps[i].Held = ps[i].heldAt(now)
	}
	return ps
}

// takenOf is the message as TakePending returns it.
func takenOf(p Pending) Pending {
	p.Delivered, p.Unconfirmed = true, true
	p.HeldBy, p.HeldUntil, p.StartOwed = "", time.Time{}, false
	return p
}

// Takeable returns the waiting messages, in send order, that a turn may take:
// those before the first held one. What was sent after a held message was
// written with it in mind, so it does not overtake it.
func Takeable(waiting []Pending) []Pending {
	if i := slices.IndexFunc(waiting, func(p Pending) bool { return p.Held }); i >= 0 {
		return waiting[:i]
	}
	return waiting
}

// TurnStatus is how a turn ended.
type TurnStatus string

// Turn outcomes.
const (
	TurnDone        TurnStatus = "done"
	TurnStopped     TurnStatus = "stopped"
	TurnFailed      TurnStatus = "failed"
	TurnInterrupted TurnStatus = "interrupted"
	// TurnPaused is a turn that reached the step limit of the tool loop
	// (chats_max_iterations): the model wrote an answer from what it had, and
	// the work may go on with another message.
	TurnPaused TurnStatus = "paused"
)

// Finished reports whether the turn ended by itself: done, or paused at the
// step limit. What follows a finished turn (the waiting messages, a parent
// that waits for a sub-agent) goes on as after a done one.
func (t TurnStatus) Finished() bool { return t == TurnDone || t == TurnPaused }

// RunLimits are the limits a claim of a turn of an agent is checked against.
// A limit of zero or less is none. Turns of sub-agents never count and are
// never refused: a parent waits for its children, so a limit on them could
// leave both waiting for each other.
type RunLimits struct {
	// Agent is the agent of the chat.
	Agent string
	// AgentAtOnce is the most claimed turns of that agent at once.
	AgentAtOnce int
	// ServerAtOnce is the most claimed turns of all saved agents at once.
	ServerAtOnce int
}

// Waiter is a chat in the line of an agent: its message waits for a free run.
type Waiter struct {
	Principal, ChatID, Agent string
	// Since is when it joined the line, on the clock of the store.
	Since time.Time
}

// RunCount is how many turns of an agent, and of all saved agents, hold a
// claim now.
type RunCount struct {
	Agent, Server int
}

// ReapedTurn is a turn that ReapTurns ended.
type ReapedTurn struct {
	Principal, ChatID, RunID string
}

// TurnInfo is the turn state of a chat.
type TurnInfo struct {
	Running bool
	RunID   string
	Since   time.Time  // when the running turn was claimed
	Beat    time.Time  // the last sign of life of the running turn
	Last    TurnStatus // outcome of the last finished turn; empty before the first

	// ResumeAttempts counts the automatic resumes of the current interrupted
	// turn. A new turn starts the count again.
	ResumeAttempts int
	// InterruptedAt is when the last turn was interrupted; zero otherwise.
	InterruptedAt time.Time
	// ResumeNotBefore is the earliest time of the next automatic resume; zero
	// when none is scheduled.
	ResumeNotBefore time.Time
	// WillResume is true when the chat is idle at an interrupted turn and the
	// server will resume it by itself: a resume is scheduled, tries are left
	// and the window has not passed. It is read on the clock of the store.
	WillResume bool
	// Owner is the instance of the process that runs, or last ran, a turn of
	// the chat, as SetTurnOwner recorded it. It stays after the turn ends, so
	// another frontend can still ask that process for the last events, and
	// until the next turn records its own. A claim does not clear it: a claim
	// that runs no turn (a command, a check) leaves it to the last turn, and
	// a process asked about a run it does not hold answers with a resync.
	// Empty when unknown.
	Owner string
}

// ResumableTurn is a chat whose interrupted turn is due to resume.
type ResumableTurn struct {
	Principal, ChatID string
	Attempts          int
	InterruptedAt     time.Time
}

// SlimChatLister is a Store that can list chats without the snapshot and the
// harness state of each row. A store that does not have it is listed in full.
type SlimChatLister interface {
	ListChatsSlim(ctx context.Context, principal string, before session.ChatCursor, limit int) ([]session.ChatRecord, error)
}

// Store is the studio loop's storage.
type Store interface {
	PutOutput(ctx context.Context, user, id, key string, data []byte, quota int64) error
	ReadOutput(ctx context.Context, user, id, key string) ([]byte, error)
	// ReadOutputPage returns at most one page and the full byte size under the same authorization.
	ReadOutputPage(ctx context.Context, user, id, key string, offset int64) ([]byte, int64, error)
	AppendOutputOnce(ctx context.Context, user, id, op, text string) error
	// HeldOutputResult returns the most recent confirmed add-on tool entry if no later user turn consumed it.
	HeldOutputResult(ctx context.Context, principal, chatID string) (string, error)
	session.Store
	// PartialStore keeps the text of the answer being written.
	session.PartialStore

	// AddPending queues text as the next message, after the pending ones.
	AddPending(ctx context.Context, principal, chatID, text string) (Pending, error)
	// AddPendingFrom is AddPending for a message with a known sender (nil:
	// the same as AddPending).
	AddPendingFrom(ctx context.Context, principal, chatID, text string, sender *session.Sender) (Pending, error)
	// Stranded lists the chats whose turn was interrupted and that hold
	// messages not yet delivered. RunID is empty. A chat in the line of its
	// agent is listed only with lined: the line starts what it holds.
	Stranded(ctx context.Context, lined bool) ([]ReapedTurn, error)
	// AddPendingTyped is AddPending for a message that the owner typed at the
	// web UI (see Pending.Typed).
	AddPendingTyped(ctx context.Context, principal, chatID, text string) (Pending, error)
	// AddPendingTo is AddPending for a message with a destination and no
	// sender.
	AddPendingTo(ctx context.Context, principal, chatID, text string, to *session.Destination) (Pending, error)
	// AddPendingSetBy is AddPendingTo for a message that carries the record of
	// who set up the work that sends it (see Pending.SetBy).
	AddPendingSetBy(ctx context.Context, principal, chatID, text string, to *session.Destination, by *session.SetBy) (Pending, error)
	// Pending returns the messages not yet delivered, in send order.
	Pending(ctx context.Context, principal, chatID string) ([]Pending, error)
	// EditPending changes the text of an undelivered message. With typed false
	// the message is no longer Typed; an edit never makes one Typed. An edit
	// removes SetBy: the new words are not what was set up.
	//
	// hold names the hold of the editor (see HoldPending), empty for none. The
	// change and the end of that hold are one step. ErrHeld means that another
	// editor holds the message. A hold that lapsed does not refuse the change
	// while the message still waits.
	EditPending(ctx context.Context, principal, chatID, pendingID, text string, typed bool, hold string) error
	// HoldPending keeps an undelivered message, and those sent after it, from
	// TakePending for d, on the clock of the store. The same hold again renews
	// it. It returns the message, ErrHeld when another hold is live, and
	// ErrDelivered when the message was taken.
	HoldPending(ctx context.Context, principal, chatID, pendingID, hold string, d time.Duration) (Pending, error)
	// ReleasePending ends the hold. It does nothing when the message has
	// another hold or none, or is gone.
	ReleasePending(ctx context.Context, principal, chatID, pendingID, hold string) error
	// OweStart sets StartOwed on the undelivered messages, only when one of
	// them is held, and reports whether it did. With false the hold ended
	// meanwhile and the caller starts the turn itself.
	OweStart(ctx context.Context, principal, chatID string) (bool, error)
	// ForgetStart clears StartOwed: the messages wait for the person.
	ForgetStart(ctx context.Context, principal, chatID string) error
	// HoldsEnded lists the chats with no running turn that have an undelivered
	// message whose hold lapsed. RunID is empty.
	HoldsEnded(ctx context.Context) ([]ReapedTurn, error)
	// DropEndedHolds removes the lapsed holds of the chat, so that HoldsEnded
	// no longer lists it.
	DropEndedHolds(ctx context.Context, principal, chatID string) error
	// CancelPending removes an undelivered message.
	CancelPending(ctx context.Context, principal, chatID, pendingID string) error
	// TakePending marks the undelivered messages before the first held one (all
	// of them when none is held, see Takeable) delivered and returns them in
	// send order. A message is returned by one call only, however many callers
	// race.
	TakePending(ctx context.Context, principal, chatID string) ([]Pending, error)
	// ConfirmPending says the named messages are recorded in the transcript, so
	// a reaped turn no longer gives them back.
	ConfirmPending(ctx context.Context, principal, chatID string, ids []string) error
	// RestorePending makes the named messages undelivered again, in their
	// original positions. The loop calls it when a model request failed.
	RestorePending(ctx context.Context, principal, chatID string, ids []string) error

	// SetSkillsOff sets the skills this chat has switched off. It is not part
	// of UpdateChat: the loop saves its own copy of the record, which has no
	// switches in it. ChatRecord.SkillsOff reads them back.
	SetSkillsOff(ctx context.Context, principal, chatID string, off []string) error

	// SetAddonsOff sets the add-ons this chat has switched off, the way
	// SetSkillsOff does for skills.
	SetAddonsOff(ctx context.Context, principal, chatID string, off []string) error

	// SetMcpOff sets the MCP servers and connectors this chat has switched off,
	// the way SetAddonsOff does for add-ons.
	SetMcpOff(ctx context.Context, principal, chatID string, off []string) error

	// SetPluginsOff sets the plugin installs this chat has switched off, the
	// way SetAddonsOff does for add-ons.
	SetPluginsOff(ctx context.Context, principal, chatID string, off []string) error

	// SetBuiltinsOff sets the groups of built-in tools this chat has switched
	// off, the way SetAddonsOff does for add-ons.
	SetBuiltinsOff(ctx context.Context, principal, chatID string, off []string) error

	// SetBuiltinsOn sets the opt-in groups of built-in tools this chat has
	// switched on, the way SetAddonsOff does for add-ons.
	SetBuiltinsOn(ctx context.Context, principal, chatID string, on []string) error

	// SetConnections sets the connections this chat enabled for each add-on with
	// a credential (add-on ID to binding IDs), replacing the earlier map. It is
	// kept the way SetAddonsOff keeps its list.
	SetConnections(ctx context.Context, principal, chatID string, connections connsets.Sets) error

	// SetScopedAgent sets ChatRecord.ScopedAgent. UpdateChat leaves it alone,
	// like the switches above.
	SetScopedAgent(ctx context.Context, principal, chatID string, scoped bool) error

	// SetProject sets ChatRecord.ProjectID; "" clears it. UpdateChat leaves it
	// alone, like the switches above.
	SetProject(ctx context.Context, principal, chatID, projectID string) error
	// SetPulledProjects sets ChatRecord.PulledProjects, replacing the earlier
	// list. UpdateChat leaves it alone.
	SetPulledProjects(ctx context.Context, principal, chatID string, ids []string) error
	// SetCollections sets ChatRecord.Collections, replacing the earlier list;
	// nil or empty lifts the restriction. UpdateChat leaves it alone.
	SetCollections(ctx context.Context, principal, chatID string, names []string) error
	// ListChatsInProject returns the chats of principal whose ProjectID is
	// projectID, newest update first. A limit of 0 or less means no limit.
	ListChatsInProject(ctx context.Context, principal, projectID string, limit int) ([]session.ChatRecord, error)

	// SetHostConsent sets the consent card of the built-in bash that waits for
	// an answer, or clears it with nil. UpdateChat leaves it alone, like the
	// switches above.
	SetHostConsent(ctx context.Context, principal, chatID string, c *session.HostConsent) error
	// UpdateHostConsent changes the consent card in one atomic step: change
	// gets the card in the record (nil when none) and returns the card to keep
	// (nil clears it); an error from change leaves the chat as it was and is
	// returned. Two frontends that answer or clear the same card at once see
	// each other's change.
	UpdateHostConsent(ctx context.Context, principal, chatID string, change func(cur *session.HostConsent) (*session.HostConsent, error)) error

	// UpdateJobs changes the index of the chat's background jobs in one atomic
	// step: change gets a copy of the stubs and returns the list to keep; an
	// error from change leaves the chat as it was and is returned. Two nodes
	// that write the stubs of one chat at once do not lose either change.
	// UpdateChat leaves the list alone.
	UpdateJobs(ctx context.Context, principal, chatID string, change func(cur []session.JobStub) ([]session.JobStub, error)) error

	// UpdateEgress changes the network state of a chat (preset, rules, cards,
	// grants) in one atomic step: change gets the current state and edits it;
	// an error from change leaves the chat as it was and is returned. Two
	// frontends that change the same chat at once do not lose either change.
	// UpdateChat leaves the state alone.
	UpdateEgress(ctx context.Context, principal, chatID string, change func(*egress.ChatState) error) error

	// UpdateGoal changes the goal of a chat in one atomic step: change gets a
	// copy of the current goal (nil when the chat has none) and returns the
	// goal to keep (nil clears it). An error from change leaves the chat as it
	// was and is returned. Two frontends that change the same goal at once do
	// not lose either change. UpdateChat leaves the goal alone.
	UpdateGoal(ctx context.Context, principal, chatID string, change func(cur *session.Goal) (*session.Goal, error)) error

	// UpdateDock changes the dock of a chat in one atomic step, as UpdateGoal
	// does the goal: change gets a copy of the current dock (nil when the
	// chat has none) and returns the dock to keep (nil clears it). The
	// assistant and the person can dock a page at once without losing either.
	// UpdateChat leaves the dock alone.
	UpdateDock(ctx context.Context, principal, chatID string, change func(cur *session.Dock) (*session.Dock, error)) error

	// ListChildren returns the sub-agent chats of a parent chat, oldest first.
	ListChildren(ctx context.Context, principal, parentID string) ([]session.ChatRecord, error)

	// SetChatMeta changes the title, the model and the settings of a chat. It
	// does not touch Updated or the transcript. The caller makes sure no turn
	// runs when it changes Title or Model, because the loop saves its own copy
	// of the record at the end of a turn.
	SetChatMeta(ctx context.Context, principal, chatID string, m session.ChatMeta) error

	// TruncateEntries removes the transcript entries after seq keep, so the
	// next entry gets Seq keep+1. It is for regenerate and edit-and-resend;
	// the caller holds the turn claim. It also removes the traces from the
	// first turn that loses an entry, or all of them when no entry is left,
	// and keeps the highest turn among the removed entries as the floor of the
	// chat's traces. The floor never goes down, and the chat's turn count is
	// raised to it, so that no later turn takes the number of a removed one.
	TruncateEntries(ctx context.Context, principal, chatID string, keep int64) error

	// PutTrace keeps what a turn sent to the model, replacing the record of
	// that turn. A turn at or below the floor of TruncateEntries is not kept,
	// with no error: a report that arrives late, also from another process,
	// does not bring a removed turn back.
	PutTrace(ctx context.Context, principal, chatID string, t session.TurnTrace) error
	// TurnTrace returns the record of one turn, and false when there is none
	// that can be read.
	TurnTrace(ctx context.Context, principal, chatID string, turn int) (session.TurnTrace, bool, error)
	// DropTraces removes all the records of the chat and keeps none that
	// PutTrace is given afterwards. It is for a sub-agent whose parent chat,
	// or the parent's turn that started it, is removed.
	DropTraces(ctx context.Context, principal, chatID string) error
	// TraceTurns lists the turns that have a record, in order, so that a caller
	// can read a large trace one turn at a time.
	TraceTurns(ctx context.Context, principal, chatID string) ([]int, error)

	// ClaimTurn gives runID the right to run a turn on the chat.
	ClaimTurn(ctx context.Context, principal, chatID, runID string) error
	// ClaimTurnFor is ClaimTurn with the limits of runs at once of an agent. The
	// count of the claims that hold and the new claim are one step, also
	// between frontends, so two chats that race for the last place do not both
	// get it. It returns ErrAgentBusy when a limit is passed and ErrTurnRunning
	// when the chat is claimed. A claim that succeeds leaves the line of the
	// agent, if the chat was in it.
	ClaimTurnFor(ctx context.Context, principal, chatID, runID string, l RunLimits) error
	// RunsOf counts the turns that hold a claim: of the agent, and of every
	// saved agent. Turns of sub-agents are not counted.
	RunsOf(ctx context.Context, agent string) (RunCount, error)
	// JoinWaitLine puts the chat in the line of the agent, at the end; a chat
	// that is in it keeps its place. A place older than timeout (when it is
	// positive) is lapsed: it does not count against max, and a chat that
	// joins again with one starts a new place. It returns ErrWaitLineFull, and
	// puts nothing, when max others already wait for the agent.
	JoinWaitLine(ctx context.Context, principal, chatID, agent string, max int, timeout time.Duration) (Waiter, error)
	// LeaveWaitLine takes the chat out of the line. It does nothing for a chat
	// that is not in it.
	LeaveWaitLine(ctx context.Context, principal, chatID string) error
	// WaitLine lists the chats that wait for the agent, the oldest first; an
	// empty agent lists the lines of all agents, the oldest first.
	WaitLine(ctx context.Context, agent string) ([]Waiter, error)
	// ReleaseTurn ends the claim and records how the turn ended. An interrupted
	// turn is recorded as MarkInterrupted does with the default wait; any other
	// outcome cancels a resume that was scheduled.
	ReleaseTurn(ctx context.Context, principal, chatID, runID string, status TurnStatus) error
	// TouchTurn records that the run holding the chat is still alive. The
	// frontend that runs a turn calls it on a timer.
	TouchTurn(ctx context.Context, principal, chatID, runID string) error
	// SetTurnOwner records the instance of the process that runs the turn
	// runID, so another frontend can ask it for the events a client missed.
	// It changes nothing (and returns ErrNotClaimed) when runID no longer
	// holds the chat.
	SetTurnOwner(ctx context.Context, principal, chatID, runID, instance string) error
	// ReapTurns ends every running turn that has not beaten for idle, measured
	// on the clock of the store, so that frontends with different clocks agree:
	// the chat is free again, its last outcome is interrupted, a resume
	// is scheduled after ResumeBackoff of the attempts so far, and
	// the messages a request took but nobody confirmed are undelivered again. A
	// frontend that died leaves such turns behind. It returns the turns it ended.
	ReapTurns(ctx context.Context, idle time.Duration) ([]ReapedTurn, error)
	// MarkInterrupted ends the claim of runID as interrupted and schedules an
	// automatic resume after delay, on the clock of the store, in the same
	// step. A negative delay schedules none: the turn is interrupted and waits
	// for a person. The number of resumes already made is kept. It returns
	// ErrNotClaimed when runID does not hold the chat.
	MarkInterrupted(ctx context.Context, principal, chatID, runID string, delay time.Duration) error
	// ClaimResume gives runID the right to run the resume of an interrupted
	// turn and counts it as one attempt. It is ClaimTurn for the sweeper: it
	// returns ErrTurnRunning when a turn holds the chat and ErrNotResumable
	// when no resume is due. Of several callers one wins.
	ClaimResume(ctx context.Context, principal, chatID, runID string) error
	// ListResumable returns the chats whose interrupted turn is due to resume:
	// the wait is over, tries are left and the window has not passed.
	ListResumable(ctx context.Context) ([]ResumableTurn, error)
	// CancelResume drops the scheduled resume of an interrupted turn, which then
	// waits for a person. It does nothing when none is scheduled.
	CancelResume(ctx context.Context, principal, chatID string) error
	// Turn returns the turn state of the chat.
	Turn(ctx context.Context, principal, chatID string) (TurnInfo, error)
}
