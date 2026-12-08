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

// RunAgent starts a run of a delegated agent. With several delegated agents
// req.AgentID names one of DelegationView.Agents; set it only when
// DelegationView.ListsAgents is true, because an older host refuses it. No
// request of the person need be in progress: operationID is then a fresh one.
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
