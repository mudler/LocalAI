// Package workflows holds the data of automations with more than one step:
// a Workflow (its steps and the links between them) and the records of its
// runs (Run, StepRun, RunEvent, Approval).
//
// The package holds data only and imports no other workflows package, so
// every part can use it: the stores (workflows/store), the engine
// (workflows/engine) and the API. The kinds of step do not: they see their
// own config and Values only (workflows/node).
package workflows

import (
	"encoding/json"
	"time"
)

// Status is the state of a run or of a step run.
type Status string

const (
	StatusQueued  Status = "queued"
	StatusRunning Status = "running"
	StatusWaiting Status = "waiting"
	StatusDone    Status = "done"
	StatusFailed  Status = "failed"
	StatusSkipped Status = "skipped"
	StatusStopped Status = "stopped"
)

// Finished tells whether the status is final.
func (s Status) Finished() bool {
	switch s {
	case StatusDone, StatusFailed, StatusSkipped, StatusStopped:
		return true
	}
	return false
}

// Workflow is an automation with more than one step. Its start is a
// trigger: the trigger keeps its guards and hands its events to the
// workflow.
type Workflow struct {
	ID          string `json:"id"`
	Owner       string `json:"owner"`
	Name        string `json:"name"`
	Description string `json:"description,omitempty"`
	ProjectID   string `json:"project_id,omitempty"`
	Enabled     bool   `json:"enabled"`
	// Version is raised by every save; a run keeps the version it started
	// with.
	Version int    `json:"version"`
	Start   Start  `json:"start"`
	Steps   []Step `json:"steps"`
	Links   []Link `json:"links"`
	Limits  Limits `json:"limits"`
	// Acts are the action grants of the workflow's runs, such as act.send.
	Acts []string `json:"acts,omitempty"`
	// KeepDetails is how long the inputs, outputs and payloads of a run are
	// kept. Zero keeps none; the metadata of a run is always kept.
	KeepDetails time.Duration `json:"keep_details"`
	Created     time.Time     `json:"created"`
	Updated     time.Time     `json:"updated"`
}

// Start names the trigger that starts the workflow.
type Start struct {
	TriggerID string `json:"trigger_id,omitempty"`
}

// Limits bound one run.
type Limits struct {
	RunTimeout     time.Duration `json:"run_timeout,omitempty"`
	MaxStepsPerRun int           `json:"max_steps_per_run,omitempty"`
	MaxParallel    int           `json:"max_parallel,omitempty"`
}

// Step is one node of the graph.
type Step struct {
	ID    string `json:"id"`
	Kind  string `json:"kind"`
	Title string `json:"title,omitempty"`
	Pos   Pos    `json:"pos"`
	// ConfigVersion is the version of the kind's config format that Config
	// is written in.
	ConfigVersion int             `json:"config_version"`
	Config        json.RawMessage `json:"config,omitempty"`
	TimeLimit     time.Duration   `json:"time_limit,omitempty"`
	Retry         Retry           `json:"retry"`
	// Each runs the step once for each item of a list input.
	Each *Each `json:"each,omitempty"`
	// Ask asks a person before the step runs.
	Ask *Ask `json:"ask,omitempty"`
}

// Pos is the place of a step on the canvas.
type Pos struct {
	X float64 `json:"x"`
	Y float64 `json:"y"`
}

// Retry says how often a failed step is tried again.
type Retry struct {
	Attempts int           `json:"attempts,omitempty"`
	Backoff  time.Duration `json:"backoff,omitempty"`
}

// What happens to the other items of a for-each step when one fails.
const (
	OnFailContinue = "continue"
	OnFailStop     = "stop"
)

// Each runs a step once for each item of a list.
type Each struct {
	// Field is the input that holds the list.
	Field    string `json:"field"`
	Cap      int    `json:"cap,omitempty"`
	Parallel int    `json:"parallel,omitempty"`
	OnFail   string `json:"on_fail,omitempty"`
}

// What happens to a step that nobody approves in time.
const (
	IfNoAnswerSkip = "skip"
	IfNoAnswerStop = "stop"
)

// Ask is the approval of a step: who is asked, how long the run waits and
// what happens without an answer.
type Ask struct {
	Who        []string      `json:"who,omitempty"`
	Wait       time.Duration `json:"wait,omitempty"`
	IfNoAnswer string        `json:"if_no_answer,omitempty"`
	Message    string        `json:"message,omitempty"`
	CanEdit    bool          `json:"can_edit,omitempty"`
	// OnRejectOutput is the out field that a rejection takes; empty: a
	// rejection ends the step.
	OnRejectOutput string `json:"on_reject_output,omitempty"`
}

// Link is a line from an out field of one step to an input of another. A
// link with no Field carries no data: it only orders the steps ("then").
type Link struct {
	From  string `json:"from"`
	Field string `json:"field,omitempty"`
	To    string `json:"to"`
	Input string `json:"input,omitempty"`
}

// Run is one run of a workflow.
type Run struct {
	ID         string `json:"id"`
	WorkflowID string `json:"workflow_id"`
	Version    int    `json:"version"`
	Owner      string `json:"owner"`
	// TriggerRunID is the run of the start trigger that started it.
	TriggerRunID string `json:"trigger_run_id,omitempty"`
	Status       Status `json:"status"`
	// StartedBy is the user who started it by hand; empty for an event.
	StartedBy string `json:"started_by,omitempty"`
	// Trace and Hops follow a chain of events across automations.
	Trace string `json:"trace,omitempty"`
	Hops  int    `json:"hops,omitempty"`
	Error string `json:"error,omitempty"`
	// Input is the object the start delivered. It is run content: it is
	// kept only when the privacy level of the run allows it, and cleared
	// with the other details of the run (Workflow.KeepDetails).
	Input json.RawMessage `json:"input,omitempty"`
	// Privacy is the incognito level the run started with (a level name of
	// core/privacy; empty is normal). The engine asks it before it writes
	// any content of the run.
	Privacy string    `json:"privacy,omitempty"`
	Created time.Time `json:"created"`
	Started time.Time `json:"started,omitzero"`
	Ended   time.Time `json:"ended,omitzero"`
}

// StepRecord is the Item of the record of a whole step: the record that holds
// its approval, its inputs, its outputs and its final status. The attempts
// of the step run as items 0 (one step) or 0 to Items-1 (a for-each step).
const StepRecord = -1

// StepRun is one attempt of one step (and one item of a for-each step) in a
// run, or the record of a whole step (Item is StepRecord, Attempt is 0). A
// store holds at most one per (RunID, StepID, Item, Attempt).
type StepRun struct {
	RunID   string `json:"run_id"`
	StepID  string `json:"step_id"`
	Item    int    `json:"item"`
	Attempt int    `json:"attempt"`
	Status  Status `json:"status"`
	// Wait is the node.Wait of a waiting step, as JSON; Deadline repeats its
	// deadline so a store can find the waits that are due.
	Wait     json.RawMessage `json:"wait,omitempty"`
	Deadline time.Time       `json:"deadline,omitzero"`
	Input    json.RawMessage `json:"input,omitempty"`
	Output   json.RawMessage `json:"output,omitempty"`
	// Skip names the out fields that the step did not take. It is metadata,
	// kept at every privacy level, since the steps after it depend on it.
	Skip []string `json:"skip,omitempty"`
	// Items is the number of items of a for-each step, on its record.
	Items   int       `json:"items,omitempty"`
	Error   string    `json:"error,omitempty"`
	ChatID  string    `json:"chat_id,omitempty"`
	Tokens  int       `json:"tokens,omitempty"`
	IdemKey string    `json:"idem_key,omitempty"`
	Started time.Time `json:"started,omitzero"`
	Ended   time.Time `json:"ended,omitzero"`
}

// RunEvent is one entry of the live record of a run. Seq grows with every
// event of a store, so a client replays a run from the last Seq it saw.
type RunEvent struct {
	RunID  string          `json:"run_id"`
	Seq    int64           `json:"seq"`
	TS     time.Time       `json:"ts"`
	Type   string          `json:"type"`
	StepID string          `json:"step_id,omitempty"`
	Data   json.RawMessage `json:"data,omitempty"`
}

// Kinds of approval.
const (
	ApprovalStep      = "step"       // before a step runs
	ApprovalAgentCall = "agent_call" // a call an agent made that sends or deletes
)

// Answers to an approval.
const (
	AnswerApproved = "approved"
	AnswerRejected = "rejected"
	AnswerTimedOut = "timed_out"
	// AnswerCancelled closes an approval whose run ended before anyone
	// answered.
	AnswerCancelled = "cancelled"
)

// Approval is a request that waits for a person.
type Approval struct {
	ID      string          `json:"id"`
	Owner   string          `json:"owner"`
	RunID   string          `json:"run_id"`
	StepID  string          `json:"step_id"`
	Item    int             `json:"item"`
	Kind    string          `json:"kind"`
	Payload json.RawMessage `json:"payload,omitempty"`
	Expires time.Time       `json:"expires,omitzero"`
	// Answer is empty while nobody answered.
	Answer     string `json:"answer,omitempty"`
	AnsweredBy string `json:"answered_by,omitempty"`
	// Edited is the payload as the person changed it; empty: not edited.
	Edited     json.RawMessage `json:"edited,omitempty"`
	Created    time.Time       `json:"created"`
	AnsweredAt time.Time       `json:"answered_at,omitzero"`
	// Stage is what happened after the answer, for an agent_call: the host
	// moves it with Store.AdvanceApproval (empty, then resumed, then used).
	Stage string `json:"stage,omitempty"`
}
