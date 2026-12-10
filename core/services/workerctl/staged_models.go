// SPDX-License-Identifier: MIT
package workerctl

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
)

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
	SharedModels bool                         `json:"shared_models,omitempty"`
	Models       map[string]StagedModelStatus `json:"models,omitempty"`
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
