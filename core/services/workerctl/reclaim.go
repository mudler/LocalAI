// SPDX-License-Identifier: MIT
package workerctl

import "github.com/mudler/LocalAI/core/services/reclaim"

// Storage reclaim of one worker, seen and changed from a frontend. The worker
// holds the files and its flags; the frontends store the overrides of an admin
// once, in the database. A worker learns its override from every
// staged-models answer and from the two verbs below, and keeps the last one on
// disk, so it applies it after a restart before a frontend answers.

// ReclaimLimits overrides settings of one category. A nil field is not
// overridden: the flag of the worker, or the default, applies.
type ReclaimLimits struct {
	Enabled *bool   `json:"enabled,omitempty"`
	MaxSize *string `json:"max_size,omitempty"`
	MinFree *string `json:"min_free,omitempty"`
	TTL     *string `json:"ttl,omitempty"`
}

// Apply returns s with the overridden fields replaced.
func (l *ReclaimLimits) Apply(s reclaim.Settings) reclaim.Settings {
	if l == nil {
		return s
	}
	if l.Enabled != nil {
		s.Enabled = *l.Enabled
	}
	if l.MaxSize != nil {
		s.MaxSize = *l.MaxSize
	}
	if l.MinFree != nil {
		s.MinFree = *l.MinFree
	}
	if l.TTL != nil {
		s.TTL = *l.TTL
	}
	return s
}

// ReclaimOverride is what an admin set for one worker.
type ReclaimOverride struct {
	// Revision grows with every change, also with a clear. A worker ignores a
	// revision older than the one it runs.
	Revision int64          `json:"revision"`
	Models   *ReclaimLimits `json:"models,omitempty"`
	Staging  *ReclaimLimits `json:"staging,omitempty"`
	// PromptCache is applied by the frontends, which send it to the worker
	// with the prompt cache settings. The storage reclaim of the worker does
	// not read it.
	PromptCache *PromptCacheOverride `json:"prompt_cache,omitempty"`
}

// PromptCacheOverride is what an admin set for the disk prompt cache of one
// worker. A nil field is not overridden: the cluster setting applies.
type PromptCacheOverride struct {
	LowFreeMiB *int `json:"low_free_mib,omitempty"`
}

// PromptCacheLowFreeMiB is the low mark set for the worker, 0 when none.
func (o *ReclaimOverride) PromptCacheLowFreeMiB() int {
	if o == nil || o.PromptCache == nil || o.PromptCache.LowFreeMiB == nil {
		return 0
	}
	return *o.PromptCache.LowFreeMiB
}

// Where a setting of a worker comes from.
const (
	SourceDefault  = "default"
	SourceFlag     = "flag"
	SourceOverride = "override"
)

// ReclaimBool and ReclaimValue are a setting in force and its source.
type ReclaimBool struct {
	Value  bool   `json:"value"`
	Source string `json:"source"`
}

// ReclaimValue is a text setting in force. An empty value is no limit.
type ReclaimValue struct {
	Value  string `json:"value"`
	Source string `json:"source"`
}

// ReclaimSettingsView is the effective settings of one category.
type ReclaimSettingsView struct {
	Enabled ReclaimBool  `json:"enabled"`
	MaxSize ReclaimValue `json:"max_size"`
	MinFree ReclaimValue `json:"min_free"`
	TTL     ReclaimValue `json:"ttl"`
}

// Why a category of a worker deletes nothing, besides the Blocked codes.
const (
	ReasonDisabled           = "disabled"
	ReasonFrontendUnanswered = "frontend_unreachable"
	ReasonOverlap            = "overlapping_directories"
)

// ReclaimCategoryState is one category of one worker.
type ReclaimCategoryState struct {
	Category string `json:"category"`
	// Available: the category is on and may delete now.
	Available bool `json:"available"`
	// Reason is empty when available, else disabled, shared_directory,
	// older_workers, unverified, frontend_unreachable or
	// overlapping_directories. Message says it in words.
	Reason         string              `json:"unavailable_reason,omitempty"`
	Message        string              `json:"message,omitempty"`
	Settings       ReclaimSettingsView `json:"settings"`
	Limits         reclaim.LimitsView  `json:"limits"`
	UsedBytes      int64               `json:"used_bytes"`
	ItemCount      int                 `json:"item_count"`
	ProtectedCount int                 `json:"protected_count"`
	DiskFreeBytes  int64               `json:"disk_free_bytes"`
	DiskTotalBytes int64               `json:"disk_total_bytes"`
	// Models lists the staged models, least recently used first, up to
	// reclaim.MaxListedItems. Only the models category has them.
	Models      []StagedModelInfo `json:"models,omitempty"`
	ModelsTotal int               `json:"models_total,omitempty"`
	Error       string            `json:"error,omitempty"`
}

// ReclaimStatusRequest asks a worker for its storage reclaim state.
type ReclaimStatusRequest struct {
	Override *ReclaimOverride `json:"override,omitempty"`
}

// ReclaimStatusReply is the answer of reclaim.status.
type ReclaimStatusReply struct {
	// OverrideRevision is the revision the worker runs now.
	OverrideRevision int64                  `json:"override_revision"`
	Categories       []ReclaimCategoryState `json:"categories,omitempty"`
	RecentEvents     []reclaim.EventView    `json:"recent_events,omitempty"`
	Error            string                 `json:"error,omitempty"`
}

// ReclaimRunRequest asks a worker for the plan of a category, and with DryRun
// false to carry it out.
type ReclaimRunRequest struct {
	Override *ReclaimOverride `json:"override,omitempty"`
	Category string           `json:"category"`
	DryRun   bool             `json:"dry_run"`
}

// ReclaimRunReply is the answer of reclaim.run.
type ReclaimRunReply struct {
	OverrideRevision int64             `json:"override_revision"`
	Plan             *reclaim.PlanView `json:"plan,omitempty"`
	// Reason says why the category deletes nothing, as in
	// ReclaimCategoryState.
	Reason  string `json:"reason,omitempty"`
	Message string `json:"message,omitempty"`
	// Limit is set when a real run cannot meet the limits; nothing was deleted.
	Limit *ReclaimLimitError `json:"limit,omitempty"`
	Error string             `json:"error,omitempty"`
}

// ReclaimLimitError is a limit that cannot be met.
type ReclaimLimitError struct {
	Category  string `json:"category"`
	Needed    int64  `json:"needed"`
	Limit     int64  `json:"limit"`
	LimitKind string `json:"limit_kind"`
	Shortfall int64  `json:"shortfall_bytes"`
	Message   string `json:"message"`
}
