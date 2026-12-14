// SPDX-License-Identifier: MIT

package hostclient

import (
	"context"

	"github.com/mudler/LocalAI/pkg/addons/contract"
)

// Doer calls one host operation. *Client is one; a test can use its own.
type Doer interface {
	Do(ctx context.Context, operationID, op string, args, out any) error
}

// Delegation asks what the person of a live request delegated to the add-on.
// operationID is the one of that request. Keep the delegation ID for the calls
// that are made later; View.Delegation is empty when the person chose nothing.
func Delegation(ctx context.Context, h Doer, operationID string) (contract.DelegationView, error) {
	var v contract.DelegationView
	err := h.Do(ctx, operationID, contract.DelegationGetOp, nil, &v)
	return v, err
}

// Notify sends a message to the person through the connections they chose
// (connector.notify). req.Purpose names one of the add-on's notifyPurposes:
// the host sends it to every default connection for that purpose, or
// to their LocalAI inbox when none can take it and they allowed it
// (NotifyResult.Inbox). Set it only when DelegationView.SupportsPurposes is
// true, because an older host refuses it. To send to one connection, copy
// its nonempty ConnectionID from the delegation into req.ConnectionID.
// If it cannot take the message, the call fails without an inbox copy.
// When DelegationView.NotificationDestinations is true, use DestinationID
// with ConnectionID to pin a chat, or use DefaultDestinationIDs alone to
// restrict automatic delivery. Never retry by dropping a selector.
func Notify(ctx context.Context, h Doer, operationID string, req contract.NotifyRequest) (contract.NotifyResult, error) {
	var r contract.NotifyResult
	err := h.Do(ctx, operationID, contract.ConnectorNotifyOp, req, &r)
	return r, err
}

// RunAgent starts a run of a delegated agent. With several delegated agents
// req.AgentID names one of DelegationView.Agents; set it only when
// DelegationView.ListsAgents is true, because an older host refuses it.
// req.AgentRole, in place of AgentID, names one of the add-on's agentRoles:
// the run is of the agent the person gave that role; set it only when
// DelegationView.SupportsPurposes is true. No request of the person need be in
// progress: operationID is then a fresh one.
func RunAgent(ctx context.Context, h Doer, operationID string, req contract.AgentRunRequest) (contract.AgentRunResult, error) {
	var r contract.AgentRunResult
	err := h.Do(ctx, operationID, contract.AgentRunOp, req, &r)
	return r, err
}

// AgentResult reads the state of a run that the delegation started.
func AgentResult(ctx context.Context, h Doer, operationID string, req contract.AgentResultRequest) (contract.AgentRunResult, error) {
	var r contract.AgentRunResult
	err := h.Do(ctx, operationID, contract.AgentResultOp, req, &r)
	return r, err
}

// CallTool runs one reading tool of a delegated agent, with no model. Use it
// only when DelegationView.SupportsToolCalls is true. A tool that the person
// did not tick, that changed since, or that is not known to only read is
// refused. No request of the person need be in progress.
func CallTool(ctx context.Context, h Doer, operationID string, req contract.ToolCallRequest) (contract.ToolCallResult, error) {
	var r contract.ToolCallResult
	err := h.Do(ctx, operationID, contract.ToolCallOp, req, &r)
	return r, err
}

// Conversation asks for the handle of the conversation of the tool call that is
// in progress; operationID is its operation ID. Keep the handle with the work
// that will report later. An empty handle says in Reason why the add-on cannot
// post there. Use it only when DelegationView.SupportsConversations is true.
func Conversation(ctx context.Context, h Doer, operationID string) (contract.ConversationView, error) {
	var v contract.ConversationView
	err := h.Do(ctx, operationID, contract.ConversationGetOp, contract.ConversationGetRequest{}, &v)
	return v, err
}

// PostToConversation posts a message into a conversation. No request of the
// person need be in progress. A "conflict" error can pass, such as while the
// assistant is answering: try again later.
func PostToConversation(ctx context.Context, h Doer, operationID string, req contract.ConversationPostRequest) (contract.ConversationPostResult, error) {
	var r contract.ConversationPostResult
	err := h.Do(ctx, operationID, contract.ConversationPostOp, req, &r)
	return r, err
}

// PostToInbox adds, updates or withdraws a notification in the delegating
// person's inbox. Use it only when DelegationView.SupportsInbox is true. No
// request of the person need be in progress.
func PostToInbox(ctx context.Context, h Doer, operationID string, req contract.InboxPostRequest) (contract.InboxPostResult, error) {
	var r contract.InboxPostResult
	err := h.Do(ctx, operationID, contract.InboxPostOp, req, &r)
	return r, err
}

// RegisterResource makes the host know a resource that the add-on keeps
// itself, for the person of the request that operationID names. key is the
// add-on's own stable name for it. The returned ID is the one the person can
// give to a saved agent and that the add-on then sees in Request.AgentLimit; a
// repeat with the same key returns the same ID and created is false. It needs
// a host of feature level 33 and a live request of a person.
func RegisterResource(ctx context.Context, h Doer, operationID, key string) (id string, created bool, err error) {
	var r contract.RegisterResourceResult
	err = h.Do(ctx, operationID, contract.ResourceRegisterOp, contract.RegisterResourceRequest{Key: key}, &r)
	return r.ResourceID, r.Created, err
}

// ReleaseResource removes the resource that RegisterResource returned for the
// person of the request. released is false when the host has no such resource
// of that person, so a retry is safe.
func ReleaseResource(ctx context.Context, h Doer, operationID, resourceID string) (bool, error) {
	var r contract.ReleaseResourceResult
	err := h.Do(ctx, operationID, contract.ResourceReleaseOp, contract.ReleaseResourceRequest{ResourceID: resourceID}, &r)
	return r.Released, err
}
