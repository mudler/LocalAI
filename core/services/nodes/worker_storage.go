// SPDX-License-Identifier: MIT
package nodes

// WorkerStorage is the storage reclaim of the workers as an admin sees and
// changes it. The REST API and the assistant tools both use it. The overrides
// live on the node row, so every frontend shows and changes the same ones.

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/mudler/xlog"

	"github.com/mudler/LocalAI/core/services/reclaim"
	"github.com/mudler/LocalAI/core/services/workerctl"
)

// ErrInvalidStorageRequest reports a bad category or value.
var ErrInvalidStorageRequest = errors.New("invalid worker storage request")

// StorageBlockedError is a real run on a worker that may not delete now, for
// example because its directory is shared. Nothing was deleted.
type StorageBlockedError struct {
	Category reclaim.Category
	// Reason is a code as in NodeStorageRunView; Message says it in words.
	Reason  string
	Message string
}

func (e *StorageBlockedError) Error() string {
	return fmt.Sprintf("storage reclaim of %s is not available on this node (%s): %s; nothing was deleted", e.Category, e.Reason, e.Message)
}

// Why a node has no storage state to show.
const (
	NodeStorageOlderWorker = "older_worker"
	NodeStorageNotBackend  = "not_a_backend_node"
	NodeStoragePending     = "pending"
	NodeStorageUnreachable = "unreachable"
)

const (
	nodeStorageStatusTimeout = time.Minute
	nodeStorageRunTimeout    = 5 * time.Minute
)

// NodeStorageView is the storage reclaim of one node.
type NodeStorageView struct {
	NodeID   string `json:"node_id"`
	NodeName string `json:"node_name"`
	// Supported is false for a node that has no storage reclaim to control,
	// such as a worker of an older version. Reachable is false when a
	// supported worker did not answer. Reason is empty when both are true,
	// else older_worker, not_a_backend_node, pending or unreachable.
	Supported bool   `json:"supported"`
	Reachable bool   `json:"reachable"`
	Reason    string `json:"reason,omitempty"`
	Message   string `json:"message,omitempty"`
	// Override is what an admin set. OverrideApplied is true when the worker
	// runs this revision.
	Override        workerctl.ReclaimOverride        `json:"override"`
	OverrideApplied bool                             `json:"override_applied"`
	Categories      []workerctl.ReclaimCategoryState `json:"categories"`
	RecentEvents    []reclaim.EventView              `json:"recent_events"`
	// PromptCache is the disk prompt cache of the node, absent for a node
	// that has none to manage. It does not depend on Supported.
	PromptCache *NodePromptCache `json:"prompt_cache,omitempty"`
}

// NodeStorageRunView is the plan of a worker, and what it deleted when the run
// was not a dry run.
type NodeStorageRunView struct {
	NodeID    string `json:"node_id"`
	Supported bool   `json:"supported"`
	Reachable bool   `json:"reachable"`
	// Reason is as in NodeStorageView, or says why the category deletes
	// nothing: disabled, shared_directory, older_workers, unverified,
	// frontend_unreachable or overlapping_directories.
	Reason  string            `json:"reason,omitempty"`
	Message string            `json:"message,omitempty"`
	Plan    *reclaim.PlanView `json:"plan,omitempty"`
}

// WorkerStorage serves the storage of workers. Control may be nil, which reads
// as every worker being unreachable.
type WorkerStorage struct {
	Registry *NodeRegistry
	Control  ReclaimControl
	// PromptCache asks a worker for its disk prompt cache; nil leaves it out.
	PromptCache        PromptCacheControl
	ClusterPromptCache func() ClusterPromptCache
	// OnPromptCacheChange is called after a low mark changed, to send it to
	// the worker now.
	OnPromptCacheChange func()
}

// unsupported says why a node cannot be asked, or returns "".
func unsupported(n *BackendNode) (reason, message string) {
	switch {
	case n.NodeType != "" && n.NodeType != NodeTypeBackend:
		return NodeStorageNotBackend, "this node runs no models"
	case n.AwaitsApproval():
		return NodeStoragePending, "this node is not approved yet"
	case reclaimProtocolOf(n) < workerctl.ReclaimProtocol:
		return NodeStorageOlderWorker, "the worker runs a version without storage reclaim control: upgrade it"
	}
	return "", ""
}

// Status asks the worker for its storage state, and gives it the override.
func (s *WorkerStorage) Status(ctx context.Context, nodeID string) (*NodeStorageView, error) {
	node, err := s.Registry.Get(ctx, nodeID)
	if err != nil {
		return nil, err
	}
	out := &NodeStorageView{NodeID: node.ID, NodeName: node.Name, Override: *ReclaimOverrideOf(node),
		Categories: []workerctl.ReclaimCategoryState{}, RecentEvents: []reclaim.EventView{}}
	out.PromptCache = s.promptCache(ctx, node)
	if out.Reason, out.Message = unsupported(node); out.Reason != "" {
		return out, nil
	}
	out.Supported = true
	reply, err := s.ask(node, func() (*workerctl.ReclaimStatusReply, error) {
		return s.Control.ReclaimStatus(ctx, nodeID, workerctl.ReclaimStatusRequest{Override: &out.Override}, nodeStorageStatusTimeout)
	})
	if err == nil && reply.Error != "" {
		err = errors.New(reply.Error)
	}
	if err != nil {
		xlog.Debug("A worker did not report its storage", "node", node.Name, "error", err)
		out.Reason, out.Message = NodeStorageUnreachable, err.Error()
		return out, nil
	}
	out.Reachable = true
	out.OverrideApplied = reply.OverrideRevision == out.Override.Revision
	out.Categories = append(out.Categories, reply.Categories...)
	out.RecentEvents = append(out.RecentEvents, reply.RecentEvents...)
	return out, nil
}

func (s *WorkerStorage) ask(node *BackendNode, call func() (*workerctl.ReclaimStatusReply, error)) (*workerctl.ReclaimStatusReply, error) {
	if err := s.reachable(node); err != nil {
		return nil, err
	}
	return call()
}

func (s *WorkerStorage) reachable(node *BackendNode) error {
	if node.Status == StatusOffline {
		return errors.New("the node is offline")
	}
	if s.Control == nil {
		return errors.New("this frontend has no control link to the workers")
	}
	return nil
}

func storageCategory(category string) (reclaim.Category, error) {
	switch c := reclaim.Category(strings.TrimSpace(category)); c {
	case reclaim.CategoryModels, reclaim.CategoryStaging:
		return c, nil
	}
	return "", fmt.Errorf("%w: a worker has no storage category %q: use models or staging", ErrInvalidStorageRequest, category)
}

// SetSettings merges the fields given into the override of each category and
// of the disk prompt cache. A nil category, and an absent field of one, keep
// what they had; a field in Clear is removed. Only ClearSettings removes a whole category at once. A
// worker that cannot be reached gets it when it is back.
func (s *WorkerStorage) SetSettings(ctx context.Context, nodeID string, models, staging *workerctl.ReclaimLimitsPatch, cache *workerctl.PromptCacheOverridePatch) (*NodeStorageView, error) {
	if models == nil && staging == nil && cache == nil {
		return nil, fmt.Errorf("%w: give models, staging or prompt_cache settings", ErrInvalidStorageRequest)
	}
	if cache != nil {
		if err := cache.Validate(); err != nil {
			return nil, fmt.Errorf("%w: %w", ErrInvalidStorageRequest, err)
		}
	}
	for cat, p := range map[reclaim.Category]*workerctl.ReclaimLimitsPatch{reclaim.CategoryModels: models, reclaim.CategoryStaging: staging} {
		if p == nil {
			continue
		}
		if p.IsEmpty() {
			return nil, fmt.Errorf("%w: the %s settings name no field; clearing an override is a DELETE", ErrInvalidStorageRequest, cat)
		}
		if err := p.Apply(reclaim.Settings{}).Validate(cat); err != nil {
			return nil, fmt.Errorf("%w: %w", ErrInvalidStorageRequest, err)
		}
	}
	if _, err := s.Registry.UpdateReclaimOverride(ctx, nodeID, func(o *workerctl.ReclaimOverride) {
		if models != nil {
			o.Models = models.Merge(o.Models)
		}
		if staging != nil {
			o.Staging = staging.Merge(o.Staging)
		}
		if cache != nil {
			o.PromptCache = cache.Merge(o.PromptCache)
		}
	}); err != nil {
		return nil, err
	}
	if cache != nil {
		s.promptCacheChanged()
	}
	return s.Status(ctx, nodeID)
}

// ClearSettings removes the override of one category (models, staging or
// prompt_cache), or of all when category is empty, so the flags of the worker
// and the cluster settings apply again.
func (s *WorkerStorage) ClearSettings(ctx context.Context, nodeID, category string) (*NodeStorageView, error) {
	var cat reclaim.Category
	if category != "" && category != PromptCacheCategory {
		var err error
		if cat, err = storageCategory(category); err != nil {
			return nil, err
		}
	}
	if _, err := s.Registry.UpdateReclaimOverride(ctx, nodeID, func(o *workerctl.ReclaimOverride) {
		if category == "" || cat == reclaim.CategoryModels {
			o.Models = nil
		}
		if category == "" || cat == reclaim.CategoryStaging {
			o.Staging = nil
		}
		if category == "" || category == PromptCacheCategory {
			o.PromptCache = nil
		}
	}); err != nil {
		return nil, err
	}
	if category == "" || category == PromptCacheCategory {
		s.promptCacheChanged()
	}
	return s.Status(ctx, nodeID)
}

func (s *WorkerStorage) promptCacheChanged() {
	if s.OnPromptCacheChange != nil {
		s.OnPromptCacheChange()
	}
}

// Run asks the worker for the plan of a category, and with dryRun false to
// carry it out. A real run on a worker that may not delete returns
// *StorageBlockedError. Like reclaim.Run it returns *reclaim.StorageLimitError when
// the limits cannot be met and reclaim.ErrCategoryDisabled for a real run of a
// category that is off. A node that cannot be asked is reported in the view.
func (s *WorkerStorage) Run(ctx context.Context, nodeID, category string, dryRun bool) (*NodeStorageRunView, error) {
	cat, err := storageCategory(category)
	if err != nil {
		return nil, err
	}
	node, err := s.Registry.Get(ctx, nodeID)
	if err != nil {
		return nil, err
	}
	out := &NodeStorageRunView{NodeID: node.ID}
	if out.Reason, out.Message = unsupported(node); out.Reason != "" {
		return out, nil
	}
	out.Supported = true
	var reply *workerctl.ReclaimRunReply
	if err = s.reachable(node); err == nil {
		reply, err = s.Control.ReclaimRun(ctx, nodeID, workerctl.ReclaimRunRequest{
			Override: ReclaimOverrideOf(node), Category: string(cat), DryRun: dryRun}, nodeStorageRunTimeout)
	}
	if err == nil && reply.Error != "" {
		err = errors.New(reply.Error)
	}
	if err != nil {
		out.Reason, out.Message = NodeStorageUnreachable, err.Error()
		return out, nil
	}
	out.Reachable = true
	out.Reason, out.Message, out.Plan = reply.Reason, reply.Message, reply.Plan
	// A blocked worker protects everything, so its plan also reports a limit
	// that cannot be met. The block is the cause, and what the admin can act
	// on.
	if !dryRun && reply.Reason != "" && reply.Reason != workerctl.ReasonDisabled && (reply.Plan == nil || reply.Plan.DeletedTotal == 0) {
		return nil, &StorageBlockedError{Category: cat, Reason: reply.Reason, Message: reply.Message}
	}
	if l := reply.Limit; l != nil {
		return nil, &reclaim.StorageLimitError{Category: cat, Needed: l.Needed, Limit: l.Limit, LimitKind: l.LimitKind, Shortfall: l.Shortfall}
	}
	if !dryRun && reply.Reason == workerctl.ReasonDisabled {
		return nil, reclaim.ErrCategoryDisabled
	}
	return out, nil
}
