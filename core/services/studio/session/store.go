package session

import (
	"context"
	"time"

	"github.com/mudler/LocalAI/core/services/studio/bgjob"
	"github.com/mudler/LocalAI/core/services/studio/connsets"
	"github.com/mudler/LocalAI/core/services/studio/egress"
	"github.com/mudler/LocalAI/core/services/studio/sandbox"
)

// OutputPageBytes is the byte budget of a read_file page from a chat output.
const OutputPageBytes = 1536

// Store keeps chat records and transcripts. A chat belongs to one principal.
// sessiontest.RunStoreSuite checks every implementation.
type Store interface {
	// CreateChat stores c. It returns ErrExists when any principal has a chat
	// with this ID.
	CreateChat(ctx context.Context, c ChatRecord) error
	// GetChat returns ErrNotFound for a missing chat and for another
	// principal's chat.
	GetChat(ctx context.Context, principal, chatID string) (ChatRecord, error)
	// ListChats returns the principal's chats in the order Updated
	// descending, then ID descending. It returns the chats strictly after
	// the cursor in that order. The zero ChatCursor starts from the newest.
	ListChats(ctx context.Context, principal string, before ChatCursor, limit int) ([]ChatRecord, error)
	// UpdateChat replaces Title, Folder, Snapshot, HarnessState, Turns and
	// Updated. ID, Principal and Created never change.
	UpdateChat(ctx context.Context, c ChatRecord) error
	// DeleteChat removes the chat and its entries.
	DeleteChat(ctx context.Context, principal, chatID string) error
	// AppendEntry adds e at the end of the chat's transcript. The store sets
	// Seq (1, 2, 3 ...) and, when e.At is zero, At. It does not change
	// ChatRecord.Updated; the caller updates the chat with UpdateChat. It
	// returns the Seq it set (0 with an error).
	AppendEntry(ctx context.Context, chatID string, e Entry) (int64, error)
	// AppendEntries adds entries in order as one write: all or none. It is the
	// way to store a long transcript, one write for a batch instead of one per
	// entry. An empty list does nothing.
	AppendEntries(ctx context.Context, chatID string, entries []Entry) error
	// Entries returns up to limit entries with Seq greater than after, in order.
	Entries(ctx context.Context, chatID string, after int64, limit int) ([]Entry, error)
}

// PartialStore is implemented by a Store that keeps the text of the assistant
// message that is being written, so that a process that dies in the middle of
// a long answer does not lose it. A Store without it loses that text, as it
// always has. The text is cleared when the message is stored as a line.
type PartialStore interface {
	// SavePartial replaces the saved text of the chat. Empty text clears it. turn
	// is the turn that writes it.
	SavePartial(ctx context.Context, chatID string, turn int, text string) error
	// TakePartial returns the saved text and its turn and clears them in one
	// step, so two callers never both get it. It returns empty text when there
	// is none.
	TakePartial(ctx context.Context, chatID string) (turn int, text string, err error)
}

// MaxPartialBytes bounds the saved text of one message. Longer text is cut at
// the end; the part that was saved is still a valid start of the answer.
const MaxPartialBytes = 128 << 10

// ChatRecord is the stored state of one chat.
type ChatRecord struct {
	ID, Principal, Title string
	Folder               string // name of the chat folder under Chats; empty until the first upload
	Created, Updated     time.Time
	Snapshot             *sandbox.SnapshotRef // set while the sandbox is suspended
	HarnessState         []byte
	Turns                int
	// Kind is KindChat (empty counts as a chat) or KindSubAgent. ParentID is the
	// chat that started a sub-agent run. Neither changes after CreateChat.
	Kind     string
	ParentID string
	// ParentTurn is the turn of the parent that started the sub-agent run; 0
	// when it is not known. It does not change after CreateChat either.
	ParentTurn int `json:",omitempty"`
	// Model is the model the chat talks to. It does not change after CreateChat.
	Model string
	// Status is the last turn outcome ("", "done", "stopped", "failed",
	// "interrupted"). UpdateChat replaces it. The text of a compaction is not
	// kept here: nib reports only the sizes, and keeps the summary in the
	// harness state.
	Status string
	// SkillsOff holds the names of the skills this chat has switched off. It is
	// read by GetChat and set by the store's SetSkillsOff; UpdateChat leaves it
	// alone.
	SkillsOff []string
	// AddonsOff holds the IDs of the add-ons whose tools this chat has switched
	// off. It is kept the way SkillsOff is: SetAddonsOff sets it, UpdateChat
	// leaves it alone.
	AddonsOff []string
	// McpOff holds what this chat has switched off among its MCP tools: the
	// name of a server of the model, or "connector:<id>" for a connector of the
	// user. It is kept the way AddonsOff is.
	McpOff []string
	// PluginsOff holds the install IDs of the plugins this chat has switched
	// off. A chat keeps what is off, so a plugin enabled later is on in it.
	// It is kept the way AddonsOff is.
	PluginsOff []string
	// BuiltinsOff holds the groups of built-in tools this chat has switched
	// off, such as "web". It is kept the way AddonsOff is.
	BuiltinsOff []string
	// BuiltinsOn holds the opt-in groups of built-in tools this chat has
	// switched on, such as "saved_agents". It is kept the way AddonsOff is.
	BuiltinsOn []string
	// Connections is the set of connections (connector binding IDs) this chat
	// enabled for each add-on whose tools run with a credential, by add-on ID. It is
	// kept the way AddonsOff is: SetConnections sets it, UpdateChat leaves it
	// alone. A connection the agent of the chat names wins over it.
	Connections connsets.Sets
	// AgentID is the saved agent this chat runs with; empty for a plain chat.
	// Origin says what started the chat ("" for a person, OriginTrigger,
	// OriginConnector) and OriginID names the trigger or the connector binding.
	// None of the three changes after CreateChat.
	AgentID  string
	Origin   string
	OriginID string
	// Assistant marks a chat that has the LocalAI management tools. It is set
	// by CreateChat and does not change.
	Assistant bool
	// ScopedAgent marks a chat whose saved agent had a folder when the chat
	// last resolved its access. A chat with it whose agent is gone has no
	// folder to read and must be refused, never given the whole home. It is
	// set by CreateChat and by the store's SetScopedAgent; UpdateChat leaves
	// it alone, like the switches, so a stale copy of the record cannot clear
	// it. Chats stored before the field read as false.
	ScopedAgent bool
	// ProjectID is the project this chat belongs to ("" for none). It can
	// name a project that was deleted since; readers treat that as no
	// project. CreateChat writes it and the store's SetProject changes it;
	// UpdateChat leaves it alone, like the switches, so a stale copy of the
	// record cannot clear it. Chats stored before the field read as "".
	ProjectID string
	// PulledProjects are the other projects whose files the chat reads, set
	// by the store's SetPulledProjects and kept the way ProjectID is.
	PulledProjects []string
	// Collections restricts the collection tools of the chat: empty means all
	// of the user's collections, non-empty means only those names. CreateChat
	// writes it and the store's SetCollections changes it; UpdateChat leaves
	// it alone, like the switches. Chats stored before the field read as nil.
	Collections []string
	// AllowedTools holds the names of the tools the parent gave a sub-agent
	// that is not a saved agent. It is set by CreateChat and does not change.
	// The tools are rebuilt from the names at each turn, limited to what the
	// parent may use then, so the list survives a restart and works on
	// every frontend. It is empty for any other chat.
	AllowedTools []string
	// SetBy says who set up a sub-agent of a messaging chat. It is set by
	// CreateChat, does not change, and is nil for any other chat.
	SetBy *SetBy
	// Settings are the per-chat model settings. SetChatMeta sets them;
	// UpdateChat leaves them alone, like the switches above.
	Settings ChatSettings
	// HostConsent is the command of the built-in bash that waits for a person's
	// yes right now, or nil. It lives with the chat so that a reload, or another
	// frontend, shows the card again. SetHostConsent sets it; UpdateChat leaves
	// it alone.
	HostConsent *HostConsent
	// Egress is the network of the chat's Sandbox commands: its preset, the
	// rules the person stored and the cards that asked. It lives with the
	// chat, never in the workspace, so the code it confines cannot change it.
	// UpdateEgress changes it; UpdateChat leaves it alone, like the switches.
	Egress egress.ChatState
	// Goal is the chat's persistent objective, or nil. The store's UpdateGoal
	// changes it; UpdateChat leaves it alone, like the switches.
	Goal *Goal
	// Dock is the side panel of pages the chat shows in the interface, or
	// nil. The store's UpdateDock changes it; UpdateChat leaves it alone,
	// like the switches.
	Dock *Dock
	// Jobs is the index of the chat's background jobs: where each runs and
	// how it stands. The process that runs a job writes its stub at the start
	// and at the end (the store's UpdateJobs); UpdateChat leaves it alone,
	// like the switches. The command never goes in it.
	Jobs []JobStub
}

// JobStub is the line of the shared index of the background jobs of a chat.
// It tells the list, the interface and the routing which jobs a chat has and
// which node runs each; the output and the process are on that node only.
type JobStub struct {
	ID string `json:"id"`
	// Instance is the node that runs the job, or "addon:<id>@<incarnation>"
	// for a job of the Sandbox add-on.
	Instance string `json:"instance"`
	// Provider is "builtin" or the id of the add-on.
	Provider string          `json:"provider"`
	Label    string          `json:"label,omitempty"`
	State    bgjob.State     `json:"state"`
	End      bgjob.EndReason `json:"end,omitempty"`
	Exit     int             `json:"exit,omitempty"`
	Started  time.Time       `json:"started"`
	Ended    time.Time       `json:"ended,omitzero"`
}

// HostConsent is a consent card that waits for an answer: ID is what the
// answer carries and Command is what would run.
type HostConsent struct {
	ID      string `json:"id"`
	Command string `json:"command"`
	// Job is set when the command starts a background job: the yes also
	// covers the input the model writes to the job later.
	Job bool `json:"job,omitempty"`
	// Turn is the turn that asked and AskedAt when. The card waits only while
	// that turn holds the chat; one left by a frontend that died is expired.
	Turn    string    `json:"turn,omitempty"`
	AskedAt time.Time `json:"asked_at,omitzero"`
	// Decision is the answer (once or deny), written before it is sent on
	// the chat bus, so the waiting call finds it by reading the record when
	// the bus message is lost. Empty while the card waits.
	Decision   string    `json:"decision,omitempty"`
	AnsweredAt time.Time `json:"answered_at,omitzero"`
}

// ChatSettings are the model settings of one chat. A nil pointer or a zero
// value means "the model's own default". They apply from the next turn.
type ChatSettings struct {
	// SystemPrompt is added to the instructions of the chat, before any agent
	// instructions.
	SystemPrompt    string   `json:"system_prompt,omitempty"`
	Temperature     *float64 `json:"temperature,omitempty"`
	TopP            *float64 `json:"top_p,omitempty"`
	TopK            *int     `json:"top_k,omitempty"`
	ReasoningEffort string   `json:"reasoning_effort,omitempty"`
	// ContextSize is the context window, in tokens, that the harness plans
	// with (when it compacts the conversation). 0: the model's own size.
	ContextSize int `json:"context_size,omitempty"`
}

// ChatMeta is a change to the parts of a chat that a person edits. A nil field
// is left alone.
type ChatMeta struct {
	Title    *string
	Model    *string
	Settings *ChatSettings
}

// Chat origins.
const (
	OriginTrigger   = "trigger"
	OriginConnector = "connector"
	// OriginJob marks a chat that an agent job runs in; OriginID is the task.
	OriginJob = "job"
	// OriginPage marks the chat that a page of the workspace sends its messages
	// to; OriginID is the page's name. Like the other origins, the chat gets no
	// tool that acts at once and cannot create triggers: its first message was
	// written by a page, not typed by the person.
	OriginPage = "page"
	// OriginPageSDK marks the chat that a page talks to through the page SDK
	// (localai.agents.send and the chat kind of localai.call); OriginID is
	// "sdk/<page id>/<kind>/<agent>". Its messages are written by the page's
	// code, and for an author's agent by any viewer of the page, so the chat
	// gets no tool at all: no file, command, loop, add-on, trigger or memory
	// tool, and no change it could propose. The agent's own model and
	// instructions still apply.
	OriginPageSDK = "page_sdk"
	// OriginWorkflow marks the chat of an agent step of a workflow run;
	// OriginID is "<run>/<step>/<item>". Like a trigger run it is unattended:
	// it acts only within the grants of the workflow and of the agent.
	OriginWorkflow = "workflow"
	// OriginAddon marks the chat of a run of a saved agent that an add-on
	// started for the person who delegated the agent to it (agent.run);
	// OriginID is the delegation. Its first message is data from the
	// add-on, and it gets only the tools the person allowed for such runs.
	OriginAddon = "addon"
)

// Chat kinds.
const (
	KindChat     = "chat"
	KindSubAgent = "subagent"
)

// ChatCursor marks a position in the ListChats order. It is the (Updated, ID)
// of the last record of the previous page. Chats that share an Updated value
// are told apart by ID, so paging never skips or repeats one.
type ChatCursor struct {
	Updated time.Time
	ID      string
}

// Entry is one line of a transcript.
type Entry struct {
	Seq  int64
	Turn int
	// Role is user, assistant, tool, checkpoint or reasoning. A reasoning
	// entry is for display: it is not replayed to the model.
	Role string
	Text string // tool entries hold the summary and the capped output
	Rev  int64  // checkpoint entries; the goal turn of a goal continue line
	// Dur is how long the model thought, for reasoning entries (0 when
	// unknown). It is 0 for every other role. Stores keep it to the
	// millisecond.
	Dur time.Duration
	// Card is the card of a tool result, for tool entries. It is nil for
	// every other role and for entries written before cards existed. It is
	// for the interface: it is never replayed to the model.
	Card *ToolCard
	// Attachments are the files of a user message and Note the text read
	// from them (a voice note's transcript, a document's text). Text holds
	// only the words the user wrote; ModelText puts the three together for
	// the model. A user message stored before they were kept apart has the
	// list in Text and neither field: DisplayEntry splits it.
	Attachments []Attachment `json:",omitempty"`
	Note        string       `json:",omitempty"`
	// Loop is set on a user message that a loop of the chat sent by itself,
	// not the person. The interface labels the message with it.
	Loop *LoopMark `json:",omitempty"`
	// Invoked is the command of a user message: the skill or the saved agent
	// the person asked for with a slash command. The interface shows it as a
	// chip; the instructions it gave the model are not stored.
	Invoked *Invocation `json:",omitempty"`
	// WebOnly marks the lines of a turn of a messaging chat that answers on
	// the web page alone (see Destination.WebOnly). The messaging app never
	// gets their text, and a turn that does that work again, such as a
	// resume, stays on the web page too.
	WebOnly bool `json:",omitempty"`
	// Sender says who wrote a user message that a messaging connection
	// delivered. It is nil for every other line and for lines stored before
	// it existed. It is for display: the model never reads it.
	Sender *Sender `json:",omitempty"`
	// Addon is set on a RoleAddon entry.
	Addon *AddonMessage `json:",omitempty"`
	At    time.Time
}

// Sender is the person behind a user message that came from a messaging
// connection, as the connection told it. It holds what the connector sender
// log holds already: the platform id, the names the platform gave and how the
// host classified the sender when the message came in. A token is never part
// of it.
type Sender struct {
	ID       string `json:"id,omitempty"`
	Name     string `json:"name,omitempty"`
	Username string `json:"username,omitempty"`
	// Standing is one of the Standing* constants.
	Standing string `json:"standing,omitempty"`
	// To is where the answer to the message goes. It stays with a message that
	// waits, so that no turn carries messages of two destinations. It is not
	// part of the transcript (see Shown).
	To *Destination `json:"to,omitempty"`
}

// Destination is where a turn's answer goes: a place in a messaging app, or
// the web page alone.
type Destination struct {
	// WebOnly says that nothing of the turn goes to the messaging app, neither
	// the answer nor a preview or a file of it: the turn does work that the
	// owner typed at the web UI. Chat and Thread are then empty.
	WebOnly bool   `json:"web_only,omitempty"`
	Chat    string `json:"chat"`
	Thread  string `json:"thread,omitempty"`
	Direct  bool   `json:"direct,omitempty"`
	// Sender is who asked, for the language of the host's sentences.
	Sender string `json:"sender,omitempty"`
}

// SamePlace reports whether a and b are the same chat and thread.
func (d Destination) SamePlace(o Destination) bool {
	return d.WebOnly == o.WebOnly && d.Chat == o.Chat && d.Thread == o.Thread
}

// IsWebOnly reports whether d keeps a turn on the web page. A nil d does not.
func (d *Destination) IsWebOnly() bool { return d != nil && d.WebOnly }

// Shown is the sender as a transcript keeps it.
func (s *Sender) Shown() *Sender {
	if s == nil || s.To == nil {
		return s
	}
	out := *s
	out.To = nil
	return &out
}

// How the host saw the sender of a connector message. The values are stable:
// the interface labels them.
const (
	// StandingOwner: the sender proved with a pairing code that the owner
	// controls the account.
	StandingOwner = "owner"
	// StandingVerified: not paired, but holds a role the owner granted
	// something to.
	StandingVerified = "verified"
	// StandingListed: the sender itself is on the allowlist.
	StandingListed = "listed"
	// StandingChannel: let in because its channel or group is on the allowlist.
	StandingChannel = "channel"
	// StandingAnyone: let in because the connection accepts anyone.
	StandingAnyone = "anyone"
)

// LoopMark names the loop run that sent a user message.
type LoopMark struct {
	ID  string `json:"id"`
	Run int    `json:"run"`
	// SelfPaced is true when the model decides when the loop runs again.
	SelfPaced bool `json:"self_paced,omitempty"`
	// Wait is set on the message that ends a wait. A line stored before it
	// existed has none. It is for display: the model never reads it.
	Wait *WaitMark `json:"wait,omitempty"`
}

// WaitMark says how the wait ended that sent a user message.
type WaitMark struct {
	// End is how it ended: one of the End constants of package loops.
	End string `json:"end"`
	// Checks is how many checks the wait made.
	Checks int `json:"checks"`
	// Reason is the line the model gave for the wait.
	Reason string `json:"reason,omitempty"`
}

// Invocation is the command a user message carried.
type Invocation struct {
	// Kind is InvokeSkill, InvokeCommand or InvokeAgent.
	Kind string `json:"kind"`
	// Name is the skill's name, the plugin command's name
	// ("<plugin>:<command>"), or the saved agent's name.
	Name string `json:"name"`
	// ID is the saved agent's id; empty for a skill.
	ID string `json:"id,omitempty"`
}

// Invocation kinds.
const (
	InvokeSkill = "skill"
	// InvokeCommand is a command of a plugin.
	InvokeCommand = "command"
	InvokeAgent   = "agent"
)

// Entry roles.
const (
	RoleUser       = "user"
	RoleAssistant  = "assistant"
	RoleTool       = "tool"
	RoleCheckpoint = "checkpoint"
	// RoleReasoning is the reasoning of one step, at most MaxReasoningBytes.
	RoleReasoning = "reasoning"
	// RoleCompacted marks where the person compacted the model's context.
	// Text says the sizes (CompactedText). It is for display: the model never
	// sees it.
	RoleCompacted = "compacted"
	// RoleCleared marks where the person cleared the model's context: the
	// model sees nothing of the transcript before the last such entry.
	RoleCleared = "cleared"
	// RoleGoal marks a change of the chat's goal, or the message the server
	// sent by itself to go on with it. Note holds the kind (GoalLine*), Rev
	// the turn of the goal for a GoalLineContinue line. It is for display:
	// the model got only the text of a GoalLineContinue line, with its turn.
	RoleGoal = "goal"
	// RoleFailure marks where a turn ended on an error. Text is the plain
	// reason and Note the cause (see Failure.Encode). It is for display: the
	// model never sees it, and a retry that goes on from the transcript keeps
	// it.
	RoleFailure = "failure"
	// RoleThread holds, for a chat that a messaging thread started, the
	// earlier messages of that thread exactly as the model's first turn got
	// them (Text, size-capped by the connector). Rev is the number
	// of lines and Note is ThreadCut when older messages were left out. It is
	// for display: the model never gets it as a message, and a compaction
	// leaves it out, so nothing counts twice.
	RoleThread = "thread"
	// RoleHostNote marks something the host did on its own about a message of
	// a messaging connection: a refusal, a message held back. Note is the
	// code (HostNote*) and Text is the plain sentence the sender was told, if
	// any. It is for display: the model never sees it.
	RoleHostNote = "hostnote"
	// RoleToolIntent marks that a tool that may change something was about to
	// run: Text is the tool's name and Note the start of its arguments. The
	// result line of the call comes after it. A turn that dies in between leaves
	// the intent without a result, and the turn that resumes it tells the model
	// that the outcome of that call is not known (see UnresolvedIntents). It is
	// internal: the interface never gets it, and the model never reads it as a
	// message.
	RoleToolIntent = "tool_intent"
)

// ThreadCut is the Note of a RoleThread entry whose block left out older
// messages of the thread.
const ThreadCut = "cut"

// Codes of a RoleHostNote entry.
const (
	HostNotePairing     = "paired"
	HostNoteUnsupported = "unsupported"
	HostNoteTooLong     = "too_long"
	HostNoteNoUpload    = "no_upload"
	HostNoteRate        = "rate"
	HostNoteHeldBack    = "held_back"
	HostNoteNewChat     = "new_chat"
	HostNoteRefused     = "refused"
	// The life of a write of an add-on that waits for a paired sender to
	// confirm it in the chat.
	HostNoteHoldWaiting   = "hold_waiting"
	NoteHeldOutput        = "confirmed_addon_output"
	HostNoteHoldConfirmed = "hold_confirmed"
	HostNoteHoldCancelled = "hold_cancelled"
	HostNoteHoldExpired   = "hold_expired"
	HostNoteHoldFailed    = "hold_failed"
	// HostNoteHandover is the end of a handover job, written in the chat that
	// started it.
	HostNoteHandover = "handover"
)

// MaxReasoningBytes is the size limit of a stored reasoning entry, including
// the final "…" of a cut one.
const MaxReasoningBytes = 64 << 10
