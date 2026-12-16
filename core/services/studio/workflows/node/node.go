// Package node is the contract between the workflow engine and the kinds of
// step (agent, add-on, paths, send to Inbox, ...).
//
// A kind implements Node[C] for its own config type C and is added to a
// Registry with Register, from one explicit list (workflows/nodes): a kind
// has no init() side effect. The engine sees a kind only through the
// untyped Kind and Config of the Registry, so it has no switch on kinds and
// no generics: the type parameter stops at the config boundary.
//
// A kind never imports the engine or another kind. What it needs from the
// host (the Inbox, the clock, later agents and add-ons) comes in Env as
// narrow interfaces, so each kind is tested with fakes. nodetest checks
// every kind with one conformance suite.
package node

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/mudler/LocalAI/core/schema"
	"github.com/mudler/LocalAI/core/services/studio/workflows/fields"
)

// Values are the inputs or outputs of a step, by name. A value is decoded
// JSON: string, json.Number or float64, bool, []any, map[string]any or nil.
type Values map[string]any

// Info names a kind.
type Info struct {
	// Kind is the id stored in a step, such as "paths".
	Kind string
	// Label is the UI translation key of the kind's name.
	Label string
	// Version is the version of the config format, from 1. A stored config
	// of an older version goes through the kind's Migrator.
	Version int
	// Gate: the run goes on past a step of this kind only through the
	// outputs it gives, as a Filter. Run for each item of an empty list, it
	// gives none, so the steps after it do not run, as when no item passes.
	Gate bool
}

// Problem is something wrong with a step that the editor shows and that
// keeps a workflow from being turned on.
type Problem struct {
	// Field is the config field or input it is about; empty: the whole step.
	Field string `json:"field,omitempty"`
	// Code is a stable key that the UI words in the reader's language.
	Code string `json:"code"`
	// Message is the English text, for logs and as a fallback.
	Message string `json:"message"`
}

// Effects say what running a step can do outside the run. Sends and
// Deletes make a step risky, which the editor shows when its approval is
// off; Writes, Sends and Deletes decide whether an unclear failure may be
// retried, which only an Idempotent step allows.
type Effects struct {
	Reads      bool `json:"reads,omitempty"`
	Writes     bool `json:"writes,omitempty"`
	Sends      bool `json:"sends,omitempty"`
	Deletes    bool `json:"deletes,omitempty"`
	Idempotent bool `json:"idempotent,omitempty"`
	// HoldsCalls: when its approval is on, the step asks a person before
	// each call that can send or delete, while it runs (the host holds the
	// call), so the engine does not ask before the step starts. The agent
	// step does this.
	HoldsCalls bool `json:"holds_calls,omitempty"`
}

// Changes tells whether the step writes, sends or deletes anything.
func (e Effects) Changes() bool { return e.Writes || e.Sends || e.Deletes }

// Risky tells whether the step can send or delete.
func (e Effects) Risky() bool { return e.Sends || e.Deletes }

// Wait is what a step that has not finished waits for. It is stored with
// the step run, never held by a goroutine, so it survives a restart.
type Wait struct {
	// Reason says what the step waits for, such as "approval" or "chat".
	Reason string `json:"reason"`
	// Until is the deadline; at it the engine resumes the step with a
	// SignalTimeout. Zero: no deadline.
	Until time.Time `json:"until,omitzero"`
	// Data is the kind's own state, given back to Resume.
	Data json.RawMessage `json:"data,omitempty"`
}

// Signal types the engine sends to a waiting step.
const (
	SignalTimeout = "timeout" // the Wait's deadline passed
	SignalAnswer  = "answer"  // a person answered
	SignalDone    = "done"    // the thing the step waited for finished
)

// Signal is what wakes a waiting step.
type Signal struct {
	Type string          `json:"type"`
	Data json.RawMessage `json:"data,omitempty"`
	// Out are the outputs that something outside the run gave the waiting
	// step, such as an agent that called give_result (Engine.Give). They are
	// content: the engine reads them from the step's record when it resumes
	// the step, and never writes them to the run's events.
	Out Values `json:"-"`
}

// Result is the end of one call of Run or Resume: either outputs, or a Wait.
type Result struct {
	// Out holds the outputs by the Path of the out field.
	Out Values
	// Skip names the out fields that this run did not take, such as the paths
	// of a Paths step that did not match. The engine skips the links that
	// leave from them.
	Skip []string
	// Wait, when set, says the step is not done. Out and Skip are then empty.
	Wait *Wait
}

// Clock gives the time, so tests can fix it.
type Clock interface{ Now() time.Time }

// Note is one row a step writes to its owner's Inbox.
type Note struct {
	Owner string
	// Key makes the post idempotent: a second post with the same key is the
	// same row.
	Key   string
	Title string
	Body  string
	// Attention marks a note that waits for the owner, not a plain result.
	Attention bool
}

// Inbox is the owner's Inbox.
type Inbox interface {
	Post(ctx context.Context, n Note) error
}

// Grants of a workflow's runs that the kinds check. They are the act.*
// names of the unattended runs of triggers: a workflow holds them in its
// Acts.
const (
	// GrantSend lets a run write to a messaging connection.
	GrantSend = "act.send"
	// GrantAddons lets a run call the action tools of every add-on;
	// GrantAddons + ":" + id those of one add-on.
	GrantAddons = "act.addons"
	// GrantFiles lets a run write files in its folders and, with
	// GrantSpend, run commands; GrantSpend lets it use paid or external
	// tools (MCP servers, the LocalAI client tools, the network).
	GrantFiles = "act.files"
	GrantSpend = "act.spend"
)

// Env is what a step gets from the host. Kinds add the narrow interfaces
// they need here; a nil interface means the host has none, and a kind that
// needs it fails with a clear error.
type Env struct {
	// Owner is the user the workflow runs for, and Workflow its id.
	Owner    string
	Workflow string
	// Run, Step and Item name the step run; Key is its idempotency key
	// (wf:<run>:<step>:<item>), the same on every attempt.
	Run, Step string
	Item      int
	Key       string

	// Event is the object that the start of the run delivered. A kind that
	// gives the received data (the start step) reads it; the engine never
	// passes it as inputs.
	Event Values

	// Grants are the act.* grants of the workflow (Workflow.Acts), and
	// StartTrigger the trigger that starts it (Workflow.Start.TriggerID),
	// both of the version of the step.
	Grants       []string
	StartTrigger string

	Clock    Clock
	Inbox    Inbox
	Start    Start
	Agents   Agents
	Addons   Addons
	Messages Messages
	// Extractor runs the schema-constrained model call of the JSON Extractor
	// step; Decider runs the native decision call of the Decision step.
	Extractor Extractor
	Decider   Decider
}

// Holds tells whether the workflow holds a grant. GrantAddons covers the
// grant of each add-on.
func (e Env) Holds(grant string) bool {
	for _, g := range e.Grants {
		if g == grant {
			return true
		}
		if g == GrantAddons && len(grant) > len(GrantAddons) && grant[:len(GrantAddons)+1] == GrantAddons+":" {
			return true
		}
	}
	return false
}

// Start tells what the start of a workflow delivers.
type Start interface {
	// Fields are the fields of the object that the start trigger of a
	// workflow delivers, from the catalog or from the person's own
	// declaration; none for a workflow without a trigger. ok is false when
	// the host cannot tell now (an add-on that is not installed).
	Fields(owner, triggerID string) (fs []fields.Field, ok bool)
}

// AgentInfo is a saved agent as a step sees it.
type AgentInfo struct {
	ID, Name string
	// Takes and Gives are the inputs and outputs the agent declares. An
	// agent that declares no outputs gives one text, "answer".
	Takes, Gives []fields.Field
	// Addons are the add-ons the agent may use.
	Addons []string
}

// AgentTurn starts the work of an agent for a step.
type AgentTurn struct {
	Owner, Agent string
	// Run, Step and Item name the step run; the chat of the turn is bound to
	// them, so give_result finds the step.
	Run, Step string
	Item      int
	// Message is the first message of the chat.
	Message string
	// Send lets the agent write to the owner's approved channels.
	Send bool
}

// AgentState is where the chat of an agent step is.
type AgentState struct {
	// Running is true while the turn goes on (or will resume by itself).
	Running bool
	// Failed holds the error of a turn that failed or was stopped.
	Failed string
	// Answer is the last text the agent wrote.
	Answer string
	// Given are the outputs of give_result in a chat that is bound to no
	// run (a test of the step); a run gets them through Engine.Give.
	Given Values
	// Held is true while a call of the agent waits for a person's approval,
	// until HeldUntil at the latest. The step waits and its time limit
	// does not run out meanwhile.
	Held      bool
	HeldUntil time.Time
	// Refused is the answer that ended a held call: rejected or timed_out.
	// The step then ends without its outputs; StopRun asks it to stop the
	// run instead (the step's ask says so for a call nobody answered).
	Refused string
	StopRun bool
}

// Agents runs saved agents for agent steps.
type Agents interface {
	// Agent reads a saved agent of the owner.
	Agent(owner, id string) (AgentInfo, error)
	// Start starts the agent in a new chat and returns its id. The turn goes
	// on in the background.
	Start(ctx context.Context, t AgentTurn) (chatID string, err error)
	// State reads the chat of an agent step.
	State(ctx context.Context, owner, chatID string) (AgentState, error)
	// Stop stops the turn of the chat.
	Stop(ctx context.Context, owner, chatID string)
}

// AddonTool is a tool of an add-on as a step sees it.
type AddonTool struct {
	Addon, Name string
	// Kind is the kind of the tool: read, write, schema, create or action.
	Kind string
	// Approval is "always" for a tool whose changes a person confirms.
	Approval string
	// Inputs are the top-level fields of its arguments, Required the names
	// that must be given.
	Inputs   []fields.Field
	Required []string
	// Effects are what the tool declares it does: "sends", "deletes",
	// "changes" (and "reads_outside" or "reads_own"). A tool that acts and
	// declares none may send or delete.
	Effects []string
	// Idempotent says that a call with the same key acts once, so a call
	// whose outcome is unknown may be made again.
	Idempotent bool
	// Output are the fields of the object a call returns, when the tool
	// declares them.
	Output []fields.Field
}

// Addons calls the tools of the add-ons, outside any chat.
type Addons interface {
	// Tool finds a tool of an installed add-on.
	Tool(owner, addon, name string) (AddonTool, bool)
	// Call runs the tool as the owner and returns its result as JSON. key is
	// the idempotency key of the step.
	Call(ctx context.Context, owner, addon, name string, args json.RawMessage, key string) (json.RawMessage, error)
}

// Messages writes to the owner's messaging connections: the talk-back of
// the chats, with its approved channels, limits and server switch.
type Messages interface {
	// Send writes text to a channel of a connection of the owner. limit is
	// the key of the send limit (one per workflow).
	Send(ctx context.Context, owner, connection, channel, text, limit string) (where string, err error)
}

// ExtractRequest is one model call of the JSON Extractor: the text to read,
// the JSON schema of the result and whether the call is constrained to it.
type ExtractRequest struct {
	Owner, Model string
	// System is the instruction of the call. Text is the data to read from;
	// it is never an instruction.
	System, Text string
	// Schema is the JSON schema of the result. With Force the host
	// constrains the generation to it (a grammar or a response format).
	Schema json.RawMessage
	Force  bool
}

// Extractor sends one chat request to a model and returns its raw answer.
// It resolves the model on each call.
type Extractor interface {
	Extract(ctx context.Context, r ExtractRequest) (string, error)
}

// Decider runs one native decision call (core/backend.DecisionRunner) on the
// named model. The host binds the model by name on each call.
type Decider interface {
	Decide(ctx context.Context, model string, req *schema.SystemOneRequest) (*schema.SystemOneResponse, error)
}

// Now gives the time of the Clock, or the wall clock without one.
func (e Env) Now() time.Time {
	if e.Clock == nil {
		return time.Now()
	}
	return e.Clock.Now()
}

// Errors a kind wraps (fmt.Errorf("%w: ...", node.ErrUnavailable)) so the
// engine knows whether a failed step may be tried again. Any other error
// is final: a refusal, a block or invalid output is never retried.
var (
	// ErrUnavailable: the step did nothing, because what it needs is not
	// there now (an add-on that is not running, a model that is not
	// loaded). A retry is always safe.
	ErrUnavailable = errors.New("workflows: not available now")
	// ErrUnclear: the step may or may not have done its work (a transport
	// error after the request was sent). A step that changes things is
	// retried only when its Effects say Idempotent. A time limit counts as
	// unclear too.
	ErrUnclear = errors.New("workflows: the step may or may not have happened")
)

// Node is a kind of step with the config type C. C must encode to and from
// JSON; a stored config is decoded strictly (an unknown field is an error).
type Node[C any] interface {
	Info() Info
	// Validate lists what is wrong with a config. An empty list means the
	// step can run.
	Validate(c C, env Env) []Problem
	// Ports are the fields the step takes (in) and gives (out). They depend
	// on the config only, never on a run, so the editor can draw them.
	Ports(c C, env Env) (in, out []fields.Field)
	// Effects say what Run can do outside the run.
	Effects(c C, env Env) Effects
	// Run runs the step once on its inputs.
	Run(ctx context.Context, env Env, c C, in Values) (Result, error)
}

// Resumer is a kind whose Run can return a Wait.
type Resumer[C any] interface {
	Resume(ctx context.Context, env Env, c C, w Wait, s Signal) (Result, error)
}

// Tester is a kind with a test run that has no effect outside the run, for
// "Test a step". A kind whose Effects change anything must be a Tester.
type Tester[C any] interface {
	Test(ctx context.Context, env Env, c C, in Values) (Result, error)
}

// Migrator is a kind that reads configs of older versions. Migrate turns a
// config of version from into one of the current version.
type Migrator interface {
	Migrate(old json.RawMessage, from int) (json.RawMessage, error)
}

// Porting is what the host gives a kind that shares its config in a file.
type Porting struct {
	// Agent maps the agent of a step: to its name for an export, to an id
	// for an import.
	Agent func(ref string) string
	// Scrub removes secrets and connection ids from a free value.
	Scrub func(v any) any
	// NeedAddon records an add-on that the step needs.
	NeedAddon func(id string)
}

// Porter is a kind whose config holds something that belongs to one account
// or that the reader of a file must have. Port edits the decoded JSON object
// in place, not the typed config, so a file keeps the fields it was given.
type Porter interface {
	Port(cfg map[string]any, p Porting)
}
