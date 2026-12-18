// SPDX-License-Identifier: MIT
package contract

import (
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"
)

// The delegated host operations let an add-on act for one person with no
// request of that person in progress: send them a message on the connector
// binding they chose, read the answers to its buttons, and run the model they
// chose. The authority is the person's delegation, a record that only the
// person makes in their own browser session. The add-on names it by an opaque
// ID and never names the person, the binding or the owner.
const (
	// DelegationGetOp returns the delegation of the person of a live request.
	DelegationGetOp = "delegation.get"
	// ConnectorNotifyOp sends a message to the delegated binding.
	ConnectorNotifyOp = "connector.notify"
	// ConnectorActionsOp returns the taps and reply words on the actions of
	// the add-on's messages.
	ConnectorActionsOp = "connector.actions"
	// ModelChatOp runs one chat completion with the delegated model.
	ModelChatOp = "model.chat"
	// AgentRunOp starts a run of a delegated saved agent.
	AgentRunOp = "agent.run"
	// AgentResultOp reads the state and the reply of a run that AgentRunOp
	// started.
	AgentResultOp = "agent.result"
	// ToolCallOp runs one tool that only reads, of a delegated saved agent,
	// with no model.
	ToolCallOp = "tool.call"
	// ConversationGetOp returns the handle of the conversation in which the
	// person is using the add-on now.
	ConversationGetOp = "conversation.get"
	// ConversationPostOp posts a message into such a conversation later.
	ConversationPostOp = "conversation.post"
)

// DelegatedOps are the operations whose authority is a delegation. The owner
// of a delegation is asked to choose a binding for the messages, a model for
// model.chat, and saved agents with their tools for the agent runs.
var DelegatedOps = []string{DelegationGetOp, ConnectorNotifyOp, ConnectorActionsOp, ModelChatOp, AgentRunOp, AgentResultOp, ToolCallOp, ConversationGetOp, ConversationPostOp, InboxPostOp}

// DelegatedAgentsFeatureLevel is the feature level of several delegated
// agents: DelegationView.Agents, with the tools of each, and
// AgentRunRequest.AgentID. It adds no manifest field. A person may give more
// than one agent only to an add-on that declares the level: an add-on built
// before it sends no AgentID, and a run without one is refused once there are
// two. An older host refuses to install an add-on that declares it. An add-on
// that does not declare it gets at most one agent; if it sends AgentID, it
// asks DelegationView.ListsAgents and sends it only to a host that does.
const DelegatedAgentsFeatureLevel uint64 = 24

// AgentRunWaitFeatureLevel is the feature level of an agent run that waits.
// When the agent of a run, or the server, already has as many runs going at
// once as it may, a host of this level keeps the run in line: agent.run and
// agent.result answer with Status AgentRunWaiting and a Place, and the run
// starts by itself when a place is free. It adds no manifest field. An add-on
// that does not declare the level never sees the state: the host refuses its
// run at once, with a text that names the agent, as before. An add-on that
// works with both declares the level and treats "waiting" like "running".
const AgentRunWaitFeatureLevel uint64 = 28

// ViaUI is the ActionEvent.Via of an action that the person clicked in the
// web chat.
const ViaUI = "ui"

// ConversationToolsFeatureLevel is the feature level of ToolCallOp,
// ConversationGetOp and ConversationPostOp, with DelegationView.ToolCalls,
// DelegationView.Conversations and DelegationTool.ReadOnly. It adds no
// manifest field. An add-on that cannot work without them declares the level,
// so an older host refuses to install it. An add-on that works with both asks
// DelegationView.SupportsToolCalls or SupportsConversations.
const ConversationToolsFeatureLevel uint64 = 25

// Limits of the delegated operations.
const (
	MaxNotifyText          = 4000
	MaxNotifyActionID      = 32
	DefaultNotifyExpiry    = 86400
	MinNotifyExpiry        = 60
	MaxNotifyExpiry        = 7 * 86400
	MaxActionsWait         = 20
	MaxActionsLimit        = 50
	DefaultActionsLimit    = 20
	MaxChatMessages        = 256
	MaxChatTools           = 64
	MaxChatTokens          = 32768
	MaxAgentInputBytes     = 8000
	MaxAgentWait           = 20
	MaxDelegatedAgents     = 16
	MaxToolArgumentsBytes  = 16 << 10
	MaxToolResultBytes     = 64 << 10
	maxToolName            = 128
	DelegatedActionsPrefix = "addon:"
)

var (
	notifyActionID = regexp.MustCompile(`^[A-Za-z0-9_.-]+$`)
	delegationID   = regexp.MustCompile(`^dlg_[a-z2-7]{20}$`)
)

// ValidDelegationID reports whether id has the shape of a delegation ID.
func ValidDelegationID(id string) bool { return delegationID.MatchString(id) }

// DelegationView is the result of DelegationGetOp. Delegation is empty when
// the person chose nothing for the add-on.
type DelegationView struct {
	// NotificationDestinations indicates support for destination selectors
	// (NotificationDestinationsFeatureLevel).
	NotificationDestinations bool               `json:"notificationDestinations,omitempty"`
	Delegation               string             `json:"delegation"`
	Binding                  *DelegationBinding `json:"binding"`
	Model                    string             `json:"model"`
	// Agent names the first delegated saved agent, nil when none is chosen.
	Agent *DelegationAgent `json:"agent,omitempty"`
	// Agents lists every delegated agent that still exists. An add-on that
	// was given several names one by its ID in AgentRunOp. A host of
	// DelegatedAgentsFeatureLevel always sends it, empty when there is none;
	// an older host does not, so nil says the host is older.
	Agents []DelegationAgentRef `json:"agents"`
	// ToolCalls says that the person allowed ToolCallOp. A host of
	// ConversationToolsFeatureLevel always sends it; nil says the host is
	// older.
	ToolCalls *bool `json:"toolCalls"`
	// Conversations says that the person allowed ConversationPostOp. Sent as
	// ToolCalls is.
	Conversations *bool `json:"conversations"`
	// Inbox says that the person allowed InboxPostOp. A host of
	// InboxFeatureLevel always sends it; nil says the host is older.
	Inbox *bool `json:"inbox"`
	// ChatExport says that the host has WorkspaceExportChatOp and that this
	// add-on is granted it. A host of FileHandoffFeatureLevel always sends
	// it; nil says the host is older.
	ChatExport *bool `json:"chatExport"`
	// MessageFiles says that the host takes NotifyRequest.Files and
	// ConversationPostRequest.Files. Sent as ChatExport is.
	MessageFiles *bool `json:"messageFiles"`
	// Connections are the connections the person chose for the add-on's
	// messages, each with the purposes it carries; an empty list of purposes
	// carries every purpose (a choice made before purposes existed). A host
	// of AgentSetupFeatureLevel always sends it, empty when there is none;
	// nil says the host is older.
	Connections []DelegationConnection `json:"connections"`
	// RunsPerHour and RunsAtOnce are the limits the host applies to the
	// agent runs of this delegation now (the person sets them in the
	// settings). Zero says the host is older and does not tell.
	RunsPerHour int `json:"runsPerHour,omitempty"`
	RunsAtOnce  int `json:"runsAtOnce,omitempty"`
}

// NotificationDestination identifies one approved channel within a connection.
// Store the opaque ID. Names can change and need not be unique.
type NotificationDestination struct {
	DestinationID string `json:"destinationId"`
	Name          string `json:"name"`
}

// DelegationConnection is one connection of a delegation as an add-on may
// see it.
type DelegationConnection struct {
	// A place that the person granted is an entry of its own; it is a default
	// when the person added it themselves.
	//
	// Default says the connection participates in automatic routing. Older
	// hosts omit it and use every connection.
	Default *bool `json:"default,omitempty"`
	// DefaultDestinationID pins the current notification chat, when available.
	DefaultDestinationID   string `json:"defaultDestinationId,omitempty"`
	DefaultDestinationName string `json:"defaultDestinationName,omitempty"`
	// DefaultResources lists explicit resource matches for automatic routing.
	DefaultResources []string `json:"defaultResources,omitempty"`

	Destinations []NotificationDestination `json:"destinations,omitempty"`
	// ConnectionID identifies this connection within this delegation at
	// NotifyConnectionFeatureLevel. It stays the same when the list changes.
	ConnectionID string   `json:"connectionId,omitempty"`
	Kind         string   `json:"kind"`
	Name         string   `json:"name"`
	Buttons      bool     `json:"buttons,omitempty"`
	Purposes     []string `json:"purposes"`
}

// SupportsPurposes reports whether the host routes connector.notify by
// NotifyRequest.Purpose and takes AgentRunRequest.AgentRole
// (AgentSetupFeatureLevel).
func (v DelegationView) SupportsPurposes() bool { return v.Connections != nil }

// SupportsChatExport reports whether the add-on may call
// WorkspaceExportChatOp: the host has it and granted it.
func (v DelegationView) SupportsChatExport() bool { return v.ChatExport != nil && *v.ChatExport }

// SupportsMessageFiles reports whether the host takes the files of a message
// (FileHandoffFeatureLevel).
func (v DelegationView) SupportsMessageFiles() bool {
	return v.MessageFiles != nil && *v.MessageFiles
}

// SupportsInbox reports whether the host has InboxPostOp.
func (v DelegationView) SupportsInbox() bool { return v.Inbox != nil }

// SupportsConversations reports whether the host has ConversationGetOp and
// ConversationPostOp.
func (v DelegationView) SupportsConversations() bool { return v.Conversations != nil }

// SupportsToolCalls reports whether the host has ToolCallOp.
func (v DelegationView) SupportsToolCalls() bool { return v.ToolCalls != nil }

// ListsAgents reports whether the host lists the delegated agents and takes
// AgentRunRequest.AgentID (DelegatedAgentsFeatureLevel). An older host
// refuses a run that carries an agent ID.
func (v DelegationView) ListsAgents() bool { return v.Agents != nil }

// DelegationAgentRef is one delegated agent as an add-on may see it: the ID
// that AgentRunOp takes, the name the person gave it and the tools its runs
// have now.
type DelegationAgentRef struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	// Tools are the tools that a run would have now, as the person chose:
	// those they ticked, or every tool of the agent but those they switched
	// off (capabilities.delegation.runTools). Nil (null or absent) means the host does not say: it is older,
	// the person has not saved their choice since they were told that the
	// add-on sees the names, or the tools could not be read. An empty list
	// means a run has no tool.
	Tools []DelegationTool `json:"tools"`
	// Roles are the declared roles (capabilities.delegation.agentRoles) that
	// the person gave this agent.
	Roles []string `json:"roles,omitempty"`
	// RunsAtOnce is the limit of runs of this agent at once that its owner set
	// on the agent (AgentRunWaitFeatureLevel), omitted when the agent has none.
	// The host applies it to every run of the agent, whoever starts it; the
	// server's own limit may be lower.
	RunsAtOnce int `json:"runsAtOnce,omitempty"`
	// Limit is the resources of the calling add-on that this agent may use
	// (AgentScopeFeatureLevel). Nil means the agent has no limit for it. The
	// limit of another add-on is never shown.
	Limit *AgentLimit `json:"limit,omitempty"`
}

// ToolsKnown reports whether the host says which tools the agent has.
func (a DelegationAgentRef) ToolsKnown() bool { return a.Tools != nil }

// The kinds of source of a DelegationTool.
const (
	// ToolSourceMCP is an MCP server of the agent's model configuration.
	ToolSourceMCP = "mcp"
	// ToolSourceConnector is an MCP connector of the person.
	ToolSourceConnector = "connector"
	// ToolSourceAddon is an installed add-on.
	ToolSourceAddon = "addon"
	// ToolSourceHost is LocalAI itself.
	ToolSourceHost = "host"
)

// DelegationTool is the name of a tool and where it comes from. It carries no
// description, schema, address or credential.
type DelegationTool struct {
	Name   string `json:"name"`
	Source string `json:"source"`
	// Server is the configured name of the MCP server, for ToolSourceMCP.
	Server string `json:"server,omitempty"`
	// ReadOnly says that the tool is known to only read, so ToolCallOp runs
	// it.
	ReadOnly bool `json:"readOnly,omitempty"`
}

// DelegationAgent names the delegated agent as an add-on may see it. Tools
// is how many of its tools the person allowed for the add-on's runs.
type DelegationAgent struct {
	Name  string `json:"name"`
	Tools int    `json:"tools"`
}

// DelegationBinding names a binding as an add-on may see it. Buttons tells
// whether the kind shows actions as buttons; otherwise the message carries
// the words to reply with.
type DelegationBinding struct {
	ID      string `json:"id,omitempty"`
	Kind    string `json:"kind"`
	Name    string `json:"name"`
	Buttons bool   `json:"buttons,omitempty"`
}

// NotifyRequest is the argument object of ConnectorNotifyOp. Purpose is one
// of the declared notifyPurposes (AgentSetupFeatureLevel). By default the
// host sends to every default connection for the purpose, or the
// first default connection if no purpose is given. If none can take it, the host
// uses the inbox when the person allowed it.
type NotifyRequest struct {
	// DefaultDestinationIDs limits automatic routing to the captured default
	// chats. An explicit empty list requests inbox fallback only.
	DefaultDestinationIDs *[]string `json:"defaultDestinationIds,omitempty"`
	// DestinationID selects a destination on ConnectionID. Only use it when
	// DelegationView.NotificationDestinations is true.
	DestinationID string `json:"destinationId,omitempty"`
	// ConnectionID selects exactly one DelegationConnection. The host
	// refuses an unavailable target, even when the inbox is enabled.
	ConnectionID     string          `json:"connectionId,omitempty"`
	Delegation       string          `json:"delegation,omitempty"`
	Purpose          string          `json:"purpose,omitempty"`
	Text             string          `json:"text"`
	Actions          []MessageAction `json:"actions,omitempty"`
	ExpiresInSeconds int             `json:"expiresInSeconds,omitempty"`
	// Files are sent after the text (FileHandoffFeatureLevel).
	Files []MessageFile `json:"files,omitempty"`
	// ResourceID narrows the choice of connections to the ones whose agent
	// lists this resource (AgentScopeFeatureLevel). If none lists it,
	// automatic routing ignores the resource. With ConnectionID the agent
	// of that connection must have access to the resource.
	ResourceID string `json:"resourceId,omitempty"`
}

// NotifyResult is the result of ConnectorNotifyOp. Queued says that the
// binding was at its limit and the message waits to be sent. Connections is
// how many connections took the message (AgentSetupFeatureLevel); Inbox says
// that it went to the person's LocalAI inbox instead, without its actions.
type NotifyResult struct {
	Delegation   string `json:"delegation"`
	Notification string `json:"notification"`
	Queued       bool   `json:"queued"`
	Buttons      bool   `json:"buttons"`
	Connections  int    `json:"connections,omitempty"`
	Inbox        bool   `json:"inbox,omitempty"`
	// ActionsDropped says that the message went to the inbox, which cannot
	// take an answer, so its actions were left out.
	ActionsDropped bool `json:"actionsDropped,omitempty"`
	// Files is one result per file of the request, in the same order.
	Files []MessageFileResult `json:"files,omitempty"`
}

var notifyConnectionID = regexp.MustCompile(`^[a-f0-9]{32}$`)

// MaxDefaultDestinations bounds NotifyRequest.DefaultDestinationIDs: eight
// connections and the places a person added.
const MaxDefaultDestinations = 40

// Validate checks a notify request and fills the default expiry.
func (r *NotifyRequest) Validate() error {
	if r.DefaultDestinationIDs != nil {
		if r.ConnectionID != "" || *r.DefaultDestinationIDs == nil || len(*r.DefaultDestinationIDs) > MaxDefaultDestinations {
			return errors.New("defaultDestinationIds requires automatic routing and at most 40 destinations")
		}
		for _, id := range *r.DefaultDestinationIDs {
			if !notifyConnectionID.MatchString(id) {
				return errors.New("invalid default destination")
			}
		}
	}
	if r.DestinationID != "" && (r.ConnectionID == "" || !notifyConnectionID.MatchString(r.DestinationID)) {
		return errors.New("destinationId must identify a destination on connectionId")
	}
	if r.ConnectionID != "" && !notifyConnectionID.MatchString(r.ConnectionID) {
		return errors.New("connectionId must identify a delegated connection")
	}
	if r.Delegation != "" && !ValidDelegationID(r.Delegation) {
		return errors.New("delegation")
	}
	if r.Purpose != "" && !ValidDelegationKey(r.Purpose) {
		return errors.New("purpose must be the id of one of the add-on's notifyPurposes")
	}
	if r.ResourceID != "" && !namespace.MatchString(r.ResourceID) {
		return errors.New("resourceId must be a resource id")
	}
	if !notifyText(r.Text) {
		return fmt.Errorf("text must be 1 to %d characters without control characters", MaxNotifyText)
	}
	if err := validateMessageFiles(r.Files); err != nil {
		return err
	}
	if len(r.Actions) > MaxMessageActions {
		return fmt.Errorf("actions: at most %d", MaxMessageActions)
	}
	seen := map[string]bool{}
	labels := map[string]bool{}
	for _, a := range r.Actions {
		if len(a.ID) == 0 || len(a.ID) > MaxNotifyActionID || !notifyActionID.MatchString(a.ID) || seen[a.ID] {
			return errors.New("actions: each needs a unique id of letters, digits, '.', '_' or '-', at most 32")
		}
		seen[a.ID] = true
		if !plainText(a.Label, MaxActionLabel) {
			return fmt.Errorf("actions: each needs a label of at most %d characters", MaxActionLabel)
		}
		w := ReplyWord(a.Label)
		if w == "" || labels[w] {
			return errors.New("actions: the labels must differ")
		}
		labels[w] = true
	}
	switch {
	case r.ExpiresInSeconds == 0:
		r.ExpiresInSeconds = DefaultNotifyExpiry
	case r.ExpiresInSeconds < MinNotifyExpiry || r.ExpiresInSeconds > MaxNotifyExpiry:
		return fmt.Errorf("expiresInSeconds must be %d to %d", MinNotifyExpiry, MaxNotifyExpiry)
	}
	return nil
}

// ReplyWord is the form of a label, or of a reply, that the host compares: it
// lower-cases the text, trims spaces and end punctuation, and joins the inner
// spaces. A reply matches an action when both give the same word.
func ReplyWord(s string) string {
	s = strings.ToLower(strings.TrimSpace(s))
	s = strings.TrimRight(s, ".!?")
	return strings.Join(strings.Fields(s), " ")
}

// notifyText allows line breaks and tabs, and no other control or format
// character, so a message cannot hide text from the person who reads it.
func notifyText(s string) bool {
	n := utf8.RuneCountInString(s)
	if !utf8.ValidString(s) || n == 0 || n > MaxNotifyText || strings.TrimSpace(s) == "" {
		return false
	}
	for _, r := range s {
		if r == '\n' || r == '\t' {
			continue
		}
		if unicode.IsControl(r) || unicode.Is(unicode.Cf, r) {
			return false
		}
	}
	return true
}

// ActionsRequest is the argument object of ConnectorActionsOp. Ack names
// the messages (their notification IDs) whose answers the add-on has handled:
// those answers are not returned again. An answer that is not acknowledged is
// returned by every call until it is.
type ActionsRequest struct {
	WaitSeconds int      `json:"waitSeconds,omitempty"`
	Limit       int      `json:"limit,omitempty"`
	Ack         []string `json:"ack,omitempty"`
}

// Validate checks the request and fills the default limit.
func (r *ActionsRequest) Validate() error {
	if r.WaitSeconds < 0 || r.WaitSeconds > MaxActionsWait {
		return fmt.Errorf("waitSeconds must be 0 to %d", MaxActionsWait)
	}
	switch {
	case r.Limit == 0:
		r.Limit = DefaultActionsLimit
	case r.Limit < 1 || r.Limit > MaxActionsLimit:
		return fmt.Errorf("limit must be 1 to %d", MaxActionsLimit)
	}
	if len(r.Ack) > MaxActionsLimit {
		return fmt.Errorf("ack: at most %d", MaxActionsLimit)
	}
	for _, n := range r.Ack {
		if n == "" || len(n) > 40 || !notifyActionID.MatchString(n) {
			return errors.New("ack: each must be a notification ID")
		}
	}
	return nil
}

// ActionEvent is one answer to an action of a message the add-on sent. Via
// is "button" for a tap, "reply" for a reply word and "ui" for a click in a
// chat of the web UI.
type ActionEvent struct {
	Notification string            `json:"notification"`
	Action       string            `json:"action"`
	Delegation   string            `json:"delegation"`
	Binding      DelegationBinding `json:"binding"`
	Sender       ActionSender      `json:"sender"`
	Via          string            `json:"via"`
	At           string            `json:"at"`
	// Conversation is the handle, for a message that was posted into a
	// conversation. In a chat of the web UI Via is "ui", and Binding and
	// Sender are empty.
	Conversation string `json:"conversation,omitempty"`
}

// ActionSender is who answered, as the platform names them.
type ActionSender struct {
	ID       string `json:"id"`
	Name     string `json:"name,omitempty"`
	Username string `json:"username,omitempty"`
	// Owner says whether the answer is from the person the delegation belongs
	// to. An add-on records an answer with false under the name of the sender
	// and never as that person's own choice. An older host leaves it out.
	Owner *bool `json:"owner,omitempty"`
}

// ActionsResult is the result of ConnectorActionsOp.
type ActionsResult struct {
	Actions []ActionEvent `json:"actions"`
}

// ChatRequest is the argument object of ModelChatOp. Messages, Tools,
// ToolChoice and ResponseFormat have the shapes of the OpenAI chat
// completion API; the host checks their outer shape and the model route
// checks the rest. Model, when given, must be the delegated model.
type ChatRequest struct {
	Delegation     string            `json:"delegation,omitempty"`
	Model          string            `json:"model,omitempty"`
	Messages       []json.RawMessage `json:"messages"`
	Tools          []json.RawMessage `json:"tools,omitempty"`
	ToolChoice     json.RawMessage   `json:"tool_choice,omitempty"`
	ResponseFormat json.RawMessage   `json:"response_format,omitempty"`
	MaxTokens      int               `json:"max_tokens,omitempty"`
	Temperature    *float64          `json:"temperature,omitempty"`
	TopP           *float64          `json:"top_p,omitempty"`
	Stop           json.RawMessage   `json:"stop,omitempty"`
	Seed           *int64            `json:"seed,omitempty"`
}

// Validate checks the outer shape of a chat request.
func (r ChatRequest) Validate() error {
	if r.Delegation != "" && !ValidDelegationID(r.Delegation) {
		return errors.New("delegation")
	}
	if len(r.Messages) == 0 || len(r.Messages) > MaxChatMessages {
		return fmt.Errorf("messages: 1 to %d", MaxChatMessages)
	}
	for _, m := range r.Messages {
		var probe struct {
			Role string `json:"role"`
		}
		if json.Unmarshal(m, &probe) != nil {
			return errors.New("messages: each must be an object with a role")
		}
		switch probe.Role {
		case "system", "user", "assistant", "tool":
		default:
			return errors.New("messages: role must be system, user, assistant or tool")
		}
		if err := inlineMedia(m); err != nil {
			return err
		}
	}
	if len(r.Tools) > MaxChatTools {
		return fmt.Errorf("tools: at most %d", MaxChatTools)
	}
	for _, t := range r.Tools {
		var probe struct {
			Type string `json:"type"`
		}
		if json.Unmarshal(t, &probe) != nil || probe.Type != "function" {
			return errors.New("tools: each must be an object of type function")
		}
	}
	if r.MaxTokens < 0 || r.MaxTokens > MaxChatTokens {
		return fmt.Errorf("max_tokens: 0 to %d", MaxChatTokens)
	}
	if len(r.ResponseFormat) > 0 {
		var probe struct {
			Type string `json:"type"`
		}
		if json.Unmarshal(r.ResponseFormat, &probe) != nil || (probe.Type != "text" && probe.Type != "json_object" && probe.Type != "json_schema") {
			return errors.New("response_format: type must be text, json_object or json_schema")
		}
	}
	return nil
}

// AgentRunRequest is the argument object of AgentRunOp. Input is text and
// Data a JSON object; either or both may be given, at most
// MaxAgentInputBytes together. The run reads them as data from the add-on,
// never as instructions of the person. Post asks the host to send the final
// reply to the delegated connection. WaitSeconds waits that long for the end
// before the call answers. AgentID is one of the delegated agents
// (DelegationView.Agents); it may be left out when there is only one.
// AgentRole, in place of AgentID, names a declared role
// (AgentSetupFeatureLevel): the run is of the agent the person gave that role.
// The name is not "role", which the host refuses in any call as a name of
// authority.
type AgentRunRequest struct {
	Delegation  string          `json:"delegation,omitempty"`
	AgentID     string          `json:"agentId,omitempty"`
	AgentRole   string          `json:"agentRole,omitempty"`
	Input       string          `json:"input,omitempty"`
	Data        json.RawMessage `json:"data,omitempty" swaggertype:"object"`
	Post        bool            `json:"post,omitempty"`
	WaitSeconds int             `json:"waitSeconds,omitempty"`
}

// Validate checks an agent run request.
func (r AgentRunRequest) Validate() error {
	if r.Delegation != "" && !ValidDelegationID(r.Delegation) {
		return errors.New("delegation")
	}
	if r.AgentID != "" && (len(r.AgentID) > 64 || !notifyActionID.MatchString(r.AgentID)) {
		return errors.New("agentId must be an ID that delegation.get lists")
	}
	if r.AgentRole != "" && (r.AgentID != "" || !ValidDelegationKey(r.AgentRole)) {
		return errors.New("agentRole must be the id of one of the add-on's agentRoles, without agentId")
	}
	if strings.TrimSpace(r.Input) == "" && len(r.Data) == 0 {
		return errors.New("input or data is required")
	}
	if len(r.Input)+len(r.Data) > MaxAgentInputBytes {
		return fmt.Errorf("input and data: at most %d bytes together", MaxAgentInputBytes)
	}
	if !utf8.ValidString(r.Input) {
		return errors.New("input must be UTF-8 text")
	}
	if len(r.Data) > 0 {
		var obj map[string]json.RawMessage
		if json.Unmarshal(r.Data, &obj) != nil || obj == nil {
			return errors.New("data must be a JSON object")
		}
	}
	if r.WaitSeconds < 0 || r.WaitSeconds > MaxAgentWait {
		return fmt.Errorf("waitSeconds must be 0 to %d", MaxAgentWait)
	}
	return nil
}

// AgentResultRequest is the argument object of AgentResultOp. Delegation
// is required in a background call, as for the other operations.
type AgentResultRequest struct {
	Delegation  string `json:"delegation,omitempty"`
	Run         string `json:"run"`
	WaitSeconds int    `json:"waitSeconds,omitempty"`
}

// Validate checks an agent result request.
func (r AgentResultRequest) Validate() error {
	if r.Delegation != "" && !ValidDelegationID(r.Delegation) {
		return errors.New("delegation")
	}
	if r.Run == "" || len(r.Run) > 64 || !notifyActionID.MatchString(r.Run) {
		return errors.New("run must be the ID that agent.run returned")
	}
	if r.WaitSeconds < 0 || r.WaitSeconds > MaxAgentWait {
		return fmt.Errorf("waitSeconds must be 0 to %d", MaxAgentWait)
	}
	return nil
}

// The states of an agent run.
const (
	AgentRunRunning = "running"
	// AgentRunWaiting is a run that waits for a free place of its agent
	// (AgentRunWaitFeatureLevel). It is not over: it goes on as AgentRunRunning
	// once a place is free.
	AgentRunWaiting = "waiting"
	AgentRunDone    = "done"
	AgentRunFailed  = "failed"
	AgentRunStopped = "stopped"
)

// AgentRunResult is the result of AgentRunOp and AgentResultOp. Reply is the
// final answer of the agent once the run is done. Reason says why a run
// failed or stopped. Posted says that the reply was sent to the connection.
type AgentRunResult struct {
	Delegation string `json:"delegation"`
	Run        string `json:"run"`
	Agent      string `json:"agent"`
	Status     string `json:"status"`
	Reply      string `json:"reply,omitempty"`
	Reason     string `json:"reason,omitempty"`
	// Place is the place of a waiting run in line: 1 starts next. Only with
	// Status AgentRunWaiting.
	Place int `json:"place,omitempty"`
}

// ChatResult is the result of ModelChatOp: the first choice of the answer.
type ChatResult struct {
	Delegation   string          `json:"delegation"`
	Model        string          `json:"model"`
	Message      json.RawMessage `json:"message" swaggertype:"object"`
	FinishReason string          `json:"finish_reason"`
	Usage        json.RawMessage `json:"usage,omitempty" swaggertype:"object"`
}

// mediaURL and mediaPart have the JSON shape of the content part that the
// chat route decodes (schema.Content), so the parts are read here exactly as
// the route reads them.
type mediaURL struct {
	URL string `json:"url"`
}

type mediaPart struct {
	Type     string   `json:"type"`
	ImageURL mediaURL `json:"image_url"`
	AudioURL mediaURL `json:"audio_url"`
	VideoURL mediaURL `json:"video_url"`
}

// inlineMedia checks that the media of a message are in the request: the chat
// route downloads an http(s) URL of an image, an audio or a video, and an
// add-on must not make the host fetch anything. A data: URL is the only form.
//
// It decodes the message the way the route does, with the same rules for
// key case and repeated keys: the content into an untyped value, and a list
// of parts encoded again and decoded into the shape of a part. Whatever URL
// the route would fetch is the URL checked here, for every part, whatever
// its type says.
func inlineMedia(m json.RawMessage) error {
	if err := plainKeys(rawObject(m)); err != nil {
		return err
	}
	var msg struct {
		Content any `json:"content"`
	}
	if err := json.Unmarshal(m, &msg); err != nil {
		return fmt.Errorf("messages: %w", err)
	}
	list, ok := msg.Content.([]any)
	if !ok {
		return nil // text: the route fetches nothing for it
	}
	// A key in another case, such as "Image_Url" beside "image_url", means
	// the same field to the route, and which one wins depends on the order
	// of the keys. Such a part is refused, so there is one reading only.
	for _, p := range list {
		if err := plainKeys(p); err != nil {
			return err
		}
	}
	dat, err := json.Marshal(list)
	if err != nil {
		return fmt.Errorf("messages: content: %w", err)
	}
	var parts []mediaPart
	if err := json.Unmarshal(dat, &parts); err != nil {
		return fmt.Errorf("messages: content: %w", err)
	}
	for _, p := range parts {
		for key, u := range map[string]string{"image_url": p.ImageURL.URL, "audio_url": p.AudioURL.URL, "video_url": p.VideoURL.URL} {
			if u != "" && !strings.HasPrefix(strings.ToLower(u), "data:") {
				return fmt.Errorf("messages: %s must be a data: URL; the host fetches nothing for an add-on", key)
			}
		}
	}
	return nil
}

// mediaKeys are the keys of a message and of its parts that the route reads
// for media, in the only case taken.
var mediaKeys = map[string]bool{"content": true, "type": true, "image_url": true, "audio_url": true, "video_url": true, "url": true}

func rawObject(m json.RawMessage) any {
	var v any
	_ = json.Unmarshal(m, &v)
	return v
}

// plainKeys refuses, in an object and the objects in it, a key that is one of
// mediaKeys in another case.
func plainKeys(v any) error {
	obj, ok := v.(map[string]any)
	if !ok {
		return nil
	}
	for k, val := range obj {
		if l := strings.ToLower(k); mediaKeys[l] && k != l {
			return fmt.Errorf("messages: the key %q must be written %q", k, l)
		}
		if err := plainKeys(val); err != nil {
			return err
		}
	}
	return nil
}

// ToolCallRequest is the argument object of ToolCallOp. AgentID names the
// delegated agent whose ticked tool is meant; it may be left out when there is
// one. Name is the tool, as DelegationTool names it. Arguments is the JSON
// object the tool takes.
type ToolCallRequest struct {
	Delegation string          `json:"delegation,omitempty"`
	AgentID    string          `json:"agentId,omitempty"`
	Name       string          `json:"name"`
	Arguments  json.RawMessage `json:"arguments,omitempty"`
}

// ToolCallResult is the result of ToolCallOp. OK is false when the tool ran
// and failed. Truncated says that Output was cut at MaxToolResultBytes.
type ToolCallResult struct {
	Delegation string `json:"delegation"`
	Name       string `json:"name"`
	OK         bool   `json:"ok"`
	Output     string `json:"output"`
	Truncated  bool   `json:"truncated,omitempty"`
}

// Validate checks the shape of a tool call and fills empty arguments.
func (r *ToolCallRequest) Validate() error {
	if r.Delegation != "" && !ValidDelegationID(r.Delegation) {
		return errors.New("delegation")
	}
	if r.AgentID != "" && (len(r.AgentID) > 64 || !notifyActionID.MatchString(r.AgentID)) {
		return errors.New("agentId must be an ID that delegation.get lists")
	}
	if len(r.Name) > maxToolName || !plainText(r.Name, maxToolName) {
		return errors.New("name")
	}
	if len(r.Arguments) == 0 {
		r.Arguments = json.RawMessage(`{}`)
	}
	if len(r.Arguments) > MaxToolArgumentsBytes {
		return fmt.Errorf("arguments: at most %d bytes", MaxToolArgumentsBytes)
	}
	var obj map[string]any
	if json.Unmarshal(r.Arguments, &obj) != nil || obj == nil {
		return errors.New("arguments must be a JSON object")
	}
	return nil
}

// Reasons why ConversationGetOp gives no handle.
const (
	// ConversationNotAllowed: the person made no delegation for the add-on,
	// or did not allow it to post into conversations.
	ConversationNotAllowed = "not_allowed"
	// ConversationUnattended: nobody is in this conversation, such as the run
	// of an event, a job or an add-on, or a tool call with no chat.
	ConversationUnattended = "unattended"
	// ConversationPrivate: the conversation keeps nothing (incognito).
	ConversationPrivate = "private"
	// ConversationShared: other people can read the conversation, such as a
	// group chat of a connection.
	ConversationShared = "shared"
)

var conversationHandle = regexp.MustCompile(`^cnv_[a-z2-7]{20}$`)

// ValidConversationHandle reports whether s has the form of a handle.
func ValidConversationHandle(s string) bool { return conversationHandle.MatchString(s) }

// ConversationGetRequest is the argument object of ConversationGetOp. It is
// empty: the host takes the conversation from the request in progress.
type ConversationGetRequest struct{}

// ConversationView is the result of ConversationGetOp. Conversation is "" when
// the add-on cannot post here, and Reason then says why.
type ConversationView struct {
	Delegation   string `json:"delegation"`
	Conversation string `json:"conversation"`
	Reason       string `json:"reason,omitempty"`
	// Connection is the connection of a conversation that is on one.
	Connection *DelegationBinding `json:"connection,omitempty"`
}

// ConversationPostRequest is the argument object of ConversationPostOp. Text,
// Actions, ExpiresInSeconds and Files are those of NotifyRequest. Delegation may be
// left out during a request of the person.
type ConversationPostRequest struct {
	Delegation       string          `json:"delegation,omitempty"`
	Conversation     string          `json:"conversation"`
	Text             string          `json:"text"`
	Actions          []MessageAction `json:"actions,omitempty"`
	ExpiresInSeconds int             `json:"expiresInSeconds,omitempty"`
	Files            []MessageFile   `json:"files,omitempty"`
}

// Validate checks the request and fills the default expiry.
func (r *ConversationPostRequest) Validate() error {
	if !ValidConversationHandle(r.Conversation) {
		return errors.New("conversation must be a handle that conversation.get returned")
	}
	n := NotifyRequest{Delegation: r.Delegation, Text: r.Text, Actions: r.Actions, ExpiresInSeconds: r.ExpiresInSeconds, Files: r.Files}
	if err := n.Validate(); err != nil {
		return err
	}
	r.ExpiresInSeconds = n.ExpiresInSeconds
	return nil
}

// ConversationPostResult is the result of ConversationPostOp. The message is
// in the conversation. Queued says that the connection was at its limit and
// the copy for it waits to be sent. Buttons says that the actions show as
// buttons.
type ConversationPostResult struct {
	Delegation   string `json:"delegation"`
	Notification string `json:"notification"`
	Queued       bool   `json:"queued"`
	Buttons      bool   `json:"buttons"`
	// Files is one result per file of the request, in the same order.
	Files []MessageFileResult `json:"files,omitempty"`
}
