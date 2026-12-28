package schema

// RollBackResponse is the answer of a queued roll back: the operation that
// runs it, in /api/operations.
type RollBackResponse struct {
	JobID string `json:"jobID"`
	Kind  string `json:"kind"`
	Name  string `json:"name"`
}

// DeletePreviousVersionsResponse says how many kept versions were deleted.
type DeletePreviousVersionsResponse struct {
	Deleted int    `json:"deleted"`
	Error   string `json:"error,omitempty"`
}

// ReleaseBackendHoldResponse names the backend whose hold ended.
type ReleaseBackendHoldResponse struct {
	Name string `json:"name"`
}
