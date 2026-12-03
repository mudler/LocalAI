package schema

import (
	"encoding/json"
	"time"
)

// ChatsWorkflow is an automation with steps: a graph of steps joined by
// links, started by a trigger or by hand. Durations are in seconds.
type ChatsWorkflow struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	Description string `json:"description,omitempty"`
	// Enabled says that its start trigger starts it. A run by hand works
	// while it is off.
	Enabled bool `json:"enabled"`
	// Version goes up with every save; a run keeps the version it started
	// with. Send it back with a change: a change to an older version is 409.
	Version int `json:"version"`
	// TriggerID is the trigger that starts the workflow; empty: by hand only.
	TriggerID string `json:"trigger_id,omitempty"`
	// ProjectID is one of your projects. A step whose ask.who holds
	// "project" asks everyone with write access to it.
	ProjectID string              `json:"project_id,omitempty"`
	Steps     []ChatsWorkflowStep `json:"steps"`
	Links     []ChatsWorkflowLink `json:"links"`
	Limits    ChatsWorkflowLimits `json:"limits"`
	Acts      []string            `json:"acts"`
	// KeepDetailsSeconds is how long the inputs and outputs of a run are
	// kept: 0, 86400, 604800 or 2592000.
	KeepDetailsSeconds int64                  `json:"keep_details_seconds"`
	Problems           []ChatsWorkflowProblem `json:"problems"`
	// ApprovalsOff says that an administrator turned the approvals off on
	// this server: a step whose approval is "skipped" runs without asking,
	// and its run's events say so.
	ApprovalsOff bool      `json:"approvals_off"`
	Created      time.Time `json:"created"`
	Updated      time.Time `json:"updated"`
}

// ChatsWorkflowWrite creates or replaces a workflow.
type ChatsWorkflowWrite struct {
	Name        string `json:"name"`
	Description string `json:"description,omitempty"`
	// Version is the version you read; 0 when you create.
	Version            int                 `json:"version,omitempty"`
	TriggerID          string              `json:"trigger_id,omitempty"`
	ProjectID          string              `json:"project_id,omitempty"`
	Steps              []ChatsWorkflowStep `json:"steps"`
	Links              []ChatsWorkflowLink `json:"links"`
	Limits             ChatsWorkflowLimits `json:"limits"`
	Acts               []string            `json:"acts,omitempty"`
	KeepDetailsSeconds *int64              `json:"keep_details_seconds,omitempty"`
}

// ChatsWorkflowCheck is a workflow to check without saving it. ID names the
// saved workflow it changes, if any.
type ChatsWorkflowCheck struct {
	ID string `json:"id,omitempty"`
	ChatsWorkflowWrite
}

// ChatsWorkflowStep is one step. Config is the config of its kind
// (start, agent, addon, paths, inbox, send).
type ChatsWorkflowStep struct {
	ID               string              `json:"id"`
	Kind             string              `json:"kind" enums:"start,agent,addon,paths,inbox,send"`
	Title            string              `json:"title,omitempty"`
	X                float64             `json:"x"`
	Y                float64             `json:"y"`
	ConfigVersion    int                 `json:"config_version"`
	Config           json.RawMessage     `json:"config,omitempty" swaggertype:"object"`
	TimeLimitSeconds int64               `json:"time_limit_seconds,omitempty"`
	Retry            *ChatsWorkflowRetry `json:"retry,omitempty"`
	Each             *ChatsWorkflowEach  `json:"each,omitempty"`
	Ask              *ChatsWorkflowAsk   `json:"ask,omitempty"`
	// Approval is read only: asks (the owner turned the approval of the
	// step on: it asks a person before it runs; an agent step, before each
	// call that does not only read), skipped (its approval is on, but the
	// approvals are off on this server) or none. Approvals are opt-in.
	Approval string `json:"approval,omitempty" enums:"asks,skipped,none"`
	// Risky is read only: the step can send or delete. It does not ask
	// unless its approval is on; the editor warns when it also reads
	// outside content.
	Risky bool `json:"risky,omitempty"`
}

// ChatsWorkflowRetry says how often a failed step is tried again.
type ChatsWorkflowRetry struct {
	Attempts       int   `json:"attempts,omitempty"`
	BackoffSeconds int64 `json:"backoff_seconds,omitempty"`
}

// ChatsWorkflowEach runs a step once for each item of a list input.
type ChatsWorkflowEach struct {
	Field    string `json:"field"`
	Cap      int    `json:"cap,omitempty"`
	Parallel int    `json:"parallel,omitempty"`
	OnFail   string `json:"on_fail,omitempty" enums:"continue,stop"`
}

// ChatsWorkflowAsk asks a person before the step runs. Who holds "owner"
// (you, the default) and "project" (everyone with write access to the
// project of the workflow); the first answer counts.
type ChatsWorkflowAsk struct {
	Who            []string `json:"who,omitempty" enums:"owner,project"`
	WaitSeconds    int64    `json:"wait_seconds,omitempty"`
	IfNoAnswer     string   `json:"if_no_answer,omitempty" enums:"skip,stop"`
	Message        string   `json:"message,omitempty"`
	CanEdit        bool     `json:"can_edit,omitempty"`
	OnRejectOutput string   `json:"on_reject_output,omitempty"`
}

// ChatsWorkflowLink joins an output of a step to an input of another. A
// link without field only orders the two steps.
type ChatsWorkflowLink struct {
	From  string `json:"from"`
	Field string `json:"field,omitempty"`
	To    string `json:"to"`
	Input string `json:"input,omitempty"`
}

// ChatsWorkflowLimits bound one run.
type ChatsWorkflowLimits struct {
	RunTimeoutSeconds int64 `json:"run_timeout_seconds,omitempty"`
	MaxStepsPerRun    int   `json:"max_steps_per_run,omitempty"`
	MaxParallel       int   `json:"max_parallel,omitempty"`
}

// ChatsWorkflowProblem is something that keeps a workflow from being turned
// on. Code is a stable key; message is English.
type ChatsWorkflowProblem struct {
	Step    string `json:"step,omitempty"`
	Link    *int   `json:"link,omitempty"`
	Field   string `json:"field,omitempty"`
	Fatal   bool   `json:"fatal,omitempty"`
	Code    string `json:"code"`
	Message string `json:"message"`
}

// ChatsWorkflowSaved is a saved workflow.
type ChatsWorkflowSaved struct {
	Workflow ChatsWorkflow `json:"workflow"`
}

// ChatsWorkflowList lists your workflows.
type ChatsWorkflowList struct {
	Workflows []ChatsWorkflow `json:"workflows"`
	// ApprovalsOff says that the approvals are off on this server.
	ApprovalsOff bool `json:"approvals_off"`
}

// ChatsWorkflowProblems is the answer to a workflow that cannot be saved or
// turned on.
type ChatsWorkflowProblems struct {
	Error    *APIError              `json:"error"`
	Problems []ChatsWorkflowProblem `json:"problems"`
}

// ChatsWorkflowRunRequest starts a run by hand.
type ChatsWorkflowRunRequest struct {
	// Input is the received data of the run: a JSON object.
	Input map[string]any `json:"input,omitempty"`
}

// ChatsWorkflowStepTestRequest tests one step.
type ChatsWorkflowStepTestRequest struct {
	// Inputs are the inputs of the step by name. Without them the step gets
	// the inputs of its last run, or the examples of its fields.
	Inputs map[string]any `json:"inputs,omitempty"`
}

// ChatsWorkflowStepTest is the result of a test of a step. Nothing of it is
// kept, and a step that would change something only says what it would do.
type ChatsWorkflowStepTest struct {
	Outputs map[string]any `json:"outputs"`
	Skip    []string       `json:"skip,omitempty"`
}

// ChatsWorkflowRun is one run of a workflow.
type ChatsWorkflowRun struct {
	ID           string `json:"id"`
	WorkflowID   string `json:"workflow_id"`
	Version      int    `json:"version"`
	Status       string `json:"status" enums:"queued,running,waiting,done,failed,skipped,stopped"`
	Error        string `json:"error,omitempty"`
	TriggerRunID string `json:"trigger_run_id,omitempty"`
	// ByHand is true for a run that a person started.
	ByHand bool `json:"by_hand"`
	// Input is the received data, while the run keeps its details.
	Input   json.RawMessage `json:"input,omitempty" swaggertype:"object"`
	Created time.Time       `json:"created"`
	Started *time.Time      `json:"started,omitempty"`
	Ended   *time.Time      `json:"ended,omitempty"`
}

// ChatsWorkflowRunList lists the runs of a workflow, newest first.
type ChatsWorkflowRunList struct {
	Runs []ChatsWorkflowRun `json:"runs"`
}

// ChatsWorkflowStepRun is one attempt of a step, or the record of a whole
// step (item -1). Input and output are there while the run keeps its
// details.
type ChatsWorkflowStepRun struct {
	StepID  string          `json:"step_id"`
	Item    int             `json:"item"`
	Attempt int             `json:"attempt"`
	Status  string          `json:"status"`
	Error   string          `json:"error,omitempty"`
	Input   json.RawMessage `json:"input,omitempty" swaggertype:"object"`
	Output  json.RawMessage `json:"output,omitempty" swaggertype:"object"`
	Skip    []string        `json:"skip,omitempty"`
	Items   int             `json:"items,omitempty"`
	// ChatID is the chat of an agent step.
	ChatID  string     `json:"chat_id,omitempty"`
	Started *time.Time `json:"started,omitempty"`
	Ended   *time.Time `json:"ended,omitempty"`
}

// ChatsWorkflowRunDetail is a run with its steps.
type ChatsWorkflowRunDetail struct {
	Run   ChatsWorkflowRun       `json:"run"`
	Steps []ChatsWorkflowStepRun `json:"steps"`
}

// ChatsWorkflowRunEvent is one event of the live record of a run. It holds
// no content of the run.
type ChatsWorkflowRunEvent struct {
	Seq    int64           `json:"seq"`
	TS     time.Time       `json:"ts"`
	Type   string          `json:"type"`
	StepID string          `json:"step_id,omitempty"`
	Data   json.RawMessage `json:"data,omitempty" swaggertype:"object"`
}

// ChatsApproval is a request of a run that waits for a person: before a step
// that sends or deletes (kind step), or before such a call of an agent (kind
// agent_call).
type ChatsApproval struct {
	ID           string `json:"id"`
	Kind         string `json:"kind" enums:"step,agent_call"`
	WorkflowID   string `json:"workflow_id"`
	WorkflowName string `json:"workflow_name"`
	RunID        string `json:"run_id"`
	StepID       string `json:"step_id"`
	StepTitle    string `json:"step_title,omitempty"`
	Item         int    `json:"item"`
	// Message is the message of the step's ask settings.
	Message string `json:"message,omitempty"`
	// Who is who the step asks: owner, project.
	Who []string `json:"who"`
	// CanEdit lets the approver change the inputs (or the arguments of the
	// call) before approving.
	CanEdit bool `json:"can_edit"`
	// CanAnswer is false for a person who sees the project read-only.
	CanAnswer bool `json:"can_answer"`
	// OwnerName is the name of the owner, for a request of a project that is
	// shared with you.
	OwnerName string `json:"owner_name,omitempty"`
	// Tool is the tool an agent wants to call (kind agent_call).
	Tool string `json:"tool,omitempty"`
	// Inputs are the inputs of the step, or the arguments of the call. They
	// are absent when the run keeps no details.
	Inputs  json.RawMessage `json:"inputs,omitempty" swaggertype:"object"`
	Expires *time.Time      `json:"expires,omitempty"`
	Created time.Time       `json:"created"`
	// Answer is set in the answer to approve or reject: approved, rejected.
	Answer string `json:"answer,omitempty"`
}

// ChatsApprovalList lists the requests that wait for you, oldest first.
type ChatsApprovalList struct {
	Approvals []ChatsApproval `json:"approvals"`
	// ApprovalsOff says that the approvals are off on this server, so new
	// runs ask nobody.
	ApprovalsOff bool `json:"approvals_off"`
}

// ChatsApprovalAnswer approves a request. Edited replaces the inputs of the
// step, or the arguments of the call, when the step lets you edit.
type ChatsApprovalAnswer struct {
	Edited map[string]any `json:"edited,omitempty"`
}

// ChatsAutomationFileFormat names the version of an exported automation.
const ChatsAutomationFileFormat = "localai.automation/1"

// ChatsAutomationFile is an automation as a file: its start and its steps,
// with no secret, sample, run, permission or connection of the person who
// wrote it. Agents are named, not identified.
type ChatsAutomationFile struct {
	Format string                   `json:"format" enums:"localai.automation/1"`
	Name   string                   `json:"name"`
	Needs  ChatsAutomationFileNeeds `json:"needs"`
	// Start is the trigger of the automation; absent for a workflow that
	// only runs by hand. Its agent_id is the name of an agent.
	Start *ChatsTriggerWrite `json:"start,omitempty"`
	// Workflow is the steps of an automation with more than one; the agent of
	// an agent step is the name of an agent.
	Workflow *ChatsWorkflowWrite `json:"workflow,omitempty"`
}

// ChatsAutomationFileNeeds is what a server needs to run the automation.
type ChatsAutomationFileNeeds struct {
	Agents []string `json:"agents"`
	Addons []string `json:"addons"`
}

// ChatsAutomationImport imports an exported automation.
type ChatsAutomationImport struct {
	File ChatsAutomationFile `json:"file"`
	// Setup are the choices the start of a watched add-on event needs on this
	// server, such as one of your connections: the file has none.
	Setup map[string]string `json:"setup,omitempty"`
}

// ChatsAutomationImported is what an import made. It is turned off.
type ChatsAutomationImported struct {
	TriggerID  string `json:"trigger_id,omitempty"`
	WorkflowID string `json:"workflow_id,omitempty"`
	// MissingAgents and MissingAddons are what the file needs and this
	// account does not have.
	MissingAgents []string               `json:"missing_agents"`
	MissingAddons []string               `json:"missing_addons"`
	Problems      []ChatsWorkflowProblem `json:"problems"`
}

// ChatsAdminWorkflow is a workflow of any user as an administrator sees it:
// no instructions, arguments or received data.
type ChatsAdminWorkflow struct {
	ID        string    `json:"id"`
	Owner     string    `json:"owner"`
	Name      string    `json:"name"`
	Enabled   bool      `json:"enabled"`
	TriggerID string    `json:"trigger_id,omitempty"`
	Steps     []string  `json:"steps"`
	Updated   time.Time `json:"updated"`
}

// ChatsAdminWorkflowList is the response of the administrator's workflows
// listing.
type ChatsAdminWorkflowList struct {
	Workflows []ChatsAdminWorkflow `json:"workflows"`
}
