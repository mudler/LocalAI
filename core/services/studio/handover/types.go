// Package handover keeps the handover jobs: long work that an agent in a chat
// hands to another saved agent, which does it in a chat of its own while the
// server drives it and reports back to the conversation.
//
// The package stores jobs; it does not run them. The Store contract is checked
// by handovertest.RunStoreSuite; NewJSON and NewGORM implement it.
//
// A handover job is not an agent job (package jobs) and not a command job of
// the sandbox (package bgjob).
package handover

import (
	"encoding/json"
	"errors"
	"slices"
	"time"
)

// Errors of a Store.
var (
	// ErrNotFound is returned for a job that does not exist.
	ErrNotFound = errors.New("handover: not found")
	// ErrLimit means the conversation has as many unfinished jobs as it may.
	ErrLimit = errors.New("handover: this conversation has as many jobs as it may")
	// ErrCodeTaken means an unfinished job of the owner has the code.
	ErrCodeTaken = errors.New("handover: the code is taken")
	// ErrOver means a change would bring a job that is over back to life.
	ErrOver = errors.New("handover: the job is over")
)

// Request statuses.
const (
	RequestOpen      = "open"
	RequestAnswering = "answering"
	RequestAnswered  = "answered"
	// RequestGiven is an answer that the worker has been given.
	RequestGiven = "given"
)

// Pending reports whether the request still waits for a person.
func (r Request) Pending() bool { return r.Status == RequestOpen || r.Status == RequestAnswering }

// State is where a job is in its life.
type State string

// Job states.
const (
	StateRunning         State = "running"
	StateWaitingAnswer   State = "waiting_answer"
	StateWaitingApproval State = "waiting_approval"
	StateDone            State = "done"
	StateFailed          State = "failed"
	StateStopped         State = "stopped"
	StateExpired         State = "expired"
)

var finalStates = []State{StateDone, StateFailed, StateStopped, StateExpired}

// Final reports whether a job in state s is over: it does not count against
// the limit of its conversation and its code is free again.
func (s State) Final() bool { return slices.Contains(finalStates, s) }

// Route is the conversation a connector job belongs to. Zero for a web job.
type Route struct {
	Binding string `json:"binding,omitempty"`
	Chat    string `json:"chat,omitempty"`
	Thread  string `json:"thread,omitempty"`
}

// Sender is the person of the connector turn that started the job.
type Sender struct {
	ID       string   `json:"id,omitempty"`
	Username string   `json:"username,omitempty"`
	Roles    []string `json:"roles,omitempty"`
	// Direct says the chat is one-to-one.
	Direct bool `json:"direct,omitempty"`
}

// Request is something the job asked a person and waits for.
type Request struct {
	Code string `json:"code"`
	// Kind is "question", "approval" or "web".
	Kind string `json:"kind"`
	Text string `json:"text,omitempty"`
	// Proposal and Digest name the held change of an add-on.
	Proposal string `json:"proposal,omitempty"`
	Digest   string `json:"digest,omitempty"`
	// Connection is the name of the connection that a held change runs on.
	Connection string `json:"connection,omitempty"`
	// Status is "open", "answering", "answered" or "given" (the answer went
	// to the worker).
	Status string `json:"status"`
	Answer string `json:"answer,omitempty"`
	// By is the account that answered.
	By      string    `json:"by,omitempty"`
	Asked   time.Time `json:"asked"`
	Expires time.Time `json:"expires"`
	Claimed time.Time `json:"claimed"`
}

// Notice is a message the job owes to its conversation.
type Notice struct {
	ID string `json:"id"`
	// Kind is "done", "failed", "stopped", "expired", "question", "approval",
	// "web" or "files".
	Kind    string    `json:"kind"`
	Request string    `json:"request,omitempty"`
	Claimed time.Time `json:"claimed"`
	Sent    time.Time `json:"sent"`
	// After is the last transcript row of the parent chat when the notice was
	// first claimed: a pass that sends it again looks for it from there.
	After int64 `json:"after,omitempty"`
}

// Posted is a platform message of the job; Request is the code it asked about,
// if any.
type Posted struct {
	ID      string `json:"id"`
	Request string `json:"request,omitempty"`
}

// Job is one handover job.
type Job struct {
	ID         string `json:"id"`
	Owner      string `json:"owner"`
	ParentChat string `json:"parent_chat"`
	WorkerChat string `json:"worker_chat"`
	BotAgentID string `json:"bot_agent_id,omitempty"`
	AgentID    string `json:"agent_id"`
	AgentName  string `json:"agent_name"`
	Task       string `json:"task"`
	Code       string `json:"code,omitempty"`
	Route      Route  `json:"route"`
	Sender     Sender `json:"sender"`
	// Grant is the workerctl.ChatGrant of the starting turn.
	Grant json.RawMessage `json:"grant,omitempty"`
	State State           `json:"state"`
	// Input is the text that must start the worker's next turn, and InputAfter
	// the last transcript sequence of the worker when Input was set.
	Input      string    `json:"input,omitempty"`
	InputAfter int64     `json:"input_after,omitempty"`
	Resumes    int       `json:"resumes,omitempty"`
	Requests   []Request `json:"requests,omitempty"`
	Notices    []Notice  `json:"notices,omitempty"`
	// Messages are the messages posted for the job.
	Messages []Posted `json:"messages,omitempty"`
	// Files are workspace paths to send with the result.
	Files   []string  `json:"files,omitempty"`
	Result  string    `json:"result,omitempty"`
	Reason  string    `json:"reason,omitempty"`
	Created time.Time `json:"created"`
	Updated time.Time `json:"updated"`
	Ended   time.Time `json:"ended"`
}
