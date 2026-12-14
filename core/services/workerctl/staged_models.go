// SPDX-License-Identifier: MIT
package workerctl

import "time"

// The storage reclaim of the staged models of a worker. The worker holds the
// files, and the frontend knows what the worker cannot: which models are
// pinned, when one last served a request, whether the frontend can send a file
// again, and whether the worker reads the models directory of the frontend.
// The worker asks with POST /api/node/{id}/staged-models.

const (
	// HeaderStagingModel names, on a file transfer request, the model the
	// file is staged for. The value is path-escaped.
	HeaderStagingModel = "X-LocalAI-Staging-Model"

	// StagedStorageLimitText is in the error of a transfer that a worker
	// refuses because it does not fit the limits of its staged models. The
	// frontend recognizes the refusal by it on both carriers.
	StagedStorageLimitText = "worker storage limit for staged models"

	// SharedProbePrefix starts the name of the files a worker writes to find
	// out whether the frontend sees its directories.
	SharedProbePrefix = ".localai-probe-"
	// MarkerSuffix ends the name of the probe and presence files of a worker.
	// The model listing of every frontend version skips it.
	MarkerSuffix = ".keep"

	// HeaderStagingModelBytes is, on a file transfer request, the size of all
	// the files the frontend stages for the model, so that a worker admits the
	// model as a whole before its first file.
	HeaderStagingModelBytes = "X-LocalAI-Staging-Model-Bytes"

	// ReclaimProtocol is what a worker reports at registration and in its
	// heartbeat when it writes presence files and serves the reclaim verbs. A
	// worker that reports none is older.
	ReclaimProtocol = 1
)

// Why the storage reclaim of a worker deletes nothing, although it is on.
const (
	// BlockedShared: the directory is shared with the frontend or a worker.
	BlockedShared = "shared_directory"
	// BlockedOlderWorkers: a backend node of an older version could share it.
	BlockedOlderWorkers = "older_workers"
	// BlockedUnverified: it could not be checked whether it is shared.
	BlockedUnverified = "unverified"
)

// Why a staged model is not deleted now.
const (
	ProtectedTransferring = "transferring"
	ProtectedRecent       = "recent"
	ProtectedInUse        = "in_use"
	ProtectedUnknown      = "unknown"
	ProtectedPinned       = "pinned"
	ProtectedReplica      = "replica"
	ProtectedBlocked      = "blocked"
	// ProtectedNoResend: the frontend cannot send any of its files again, or
	// another model uses them.
	ProtectedNoResend = "cannot_resend"
)

// StagedModelInfo is one staged model on a worker.
type StagedModelInfo struct {
	ID string `json:"id"`
	// SizeBytes is what the model holds on disk, ReclaimableBytes what a
	// delete would free.
	SizeBytes        int64     `json:"size_bytes"`
	ReclaimableBytes int64     `json:"reclaimable_bytes"`
	LastUsed         time.Time `json:"last_used"`
	// Protected says why the model is kept now. Empty: it may be deleted.
	Protected string `json:"protected_reason,omitempty"`
}

// StagedModelsQuery is what a worker asks about its staged models.
type StagedModelsQuery struct {
	// Probe lists names of files the worker has just written into its
	// directories. A frontend that finds one shares the directory.
	Probe  []string            `json:"probe,omitempty"`
	Models []StagedModelsEntry `json:"models,omitempty"`
}

// StagedModelsEntry is one staged model and its files.
type StagedModelsEntry struct {
	Model string `json:"model"`
	// Files are the paths below the staging directory of the model, which are
	// also the paths below the models directory of the frontend.
	Files []string `json:"files,omitempty"`
}

// StagedModelsAnswer is what the frontend knows about the models of a query.
type StagedModelsAnswer struct {
	// SharedModels: the worker reads the models directory of the frontend, so
	// it must delete nothing.
	SharedModels bool `json:"shared_models,omitempty"`
	// SharedByConfig: shared-models mode of the cluster, so no worker
	// reclaims and presence files are not needed.
	SharedByConfig bool `json:"shared_by_config,omitempty"`
	// OlderWorkers: another backend node of the cluster writes no presence
	// file, so a shared directory could go unnoticed. Delete nothing.
	OlderWorkers bool `json:"older_workers,omitempty"`
	// ProbeIncomplete: the frontend could not look through its whole models
	// directory. Delete nothing.
	ProbeIncomplete bool `json:"probe_incomplete,omitempty"`
	// Override is what an admin set for this worker; nil when unknown.
	Override *ReclaimOverride             `json:"override,omitempty"`
	Models   map[string]StagedModelStatus `json:"models,omitempty"`
}

// StagedModelStatus is what the frontend knows about one model on one worker.
type StagedModelStatus struct {
	Pinned bool `json:"pinned,omitempty"`
	// Active: the model has a replica on this worker, in any state.
	Active bool `json:"active,omitempty"`
	// Restageable lists the files of the query that the frontend has and can
	// send again.
	Restageable []string `json:"restageable,omitempty"`
	// IdleSeconds is the time since a replica of the model on this worker was
	// last picked for a request. Nil when there is no replica. It is a
	// duration, so a clock difference between the machines does not matter.
	IdleSeconds *int64 `json:"idle_seconds,omitempty"`
}
