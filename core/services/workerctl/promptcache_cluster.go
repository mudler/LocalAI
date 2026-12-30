package workerctl

import "net/http"

// The cluster copy of the disk prompt cache: a worker copies finished entries
// to a central store and pulls the ones a frontend asks for. Times cross the
// wire as ages in milliseconds, so the clocks of the machines do not matter.

// PromptCacheCluster is the block of PromptCacheSettings that turns the
// cluster copy on. A nil block is off.
type PromptCacheCluster struct {
	// UploadMbps limits the uploads of the worker; 0 is no limit.
	UploadMbps int `json:"upload_mbps,omitempty"`
	// OptOut are the models (model16), sorted, whose entries stay local.
	OptOut []string `json:"opt_out,omitempty"`
}

// PromptCacheEntryRef names one cache entry and says what a node needs to
// decide about it and fetch it.
type PromptCacheEntryRef struct {
	Backend  string `json:"backend"`
	ModelDir string `json:"model_dir"`
	Name     string `json:"name"`
	Size     int64  `json:"size,omitempty"`
	NTokens  int64  `json:"n_tokens,omitempty"`
	// AgeMs is how long ago the entry was last used.
	AgeMs  int64  `json:"age_ms"`
	SHA256 string `json:"sha256,omitempty"`
	// PrefillTPS is the prompt processing speed of the node that wrote the
	// entry, in tokens per second; 0 is unknown.
	PrefillTPS float64 `json:"prefill_tps,omitempty"`
	// URL is where to fetch the entry: absolute (presigned) or a path on the
	// frontend.
	URL string `json:"url,omitempty"`
}

// PromptCachePullRequest asks a worker to fetch entries from the central
// store before a request runs on it.
type PromptCachePullRequest struct {
	// Entries are the candidates, newest first, at most 16.
	Entries []PromptCacheEntryRef `json:"entries"`
	// PromptTokens is an estimate of the prompt; 0 is unknown, and then the
	// request never waits for the pull.
	PromptTokens int64 `json:"prompt_tokens"`
	// MaxWaitMs is the longest the request may wait.
	MaxWaitMs int64 `json:"max_wait_ms"`
	// PurgeSeq is the last purge the frontend knows of. A worker that has
	// not applied it refuses the pull.
	PurgeSeq int64 `json:"purge_seq"`
}

// PromptCachePullReply is the answer of promptcache.pull.
type PromptCachePullReply struct {
	// Outcome is pulled, background, have, no_match, slower, refused or
	// error.
	Outcome string `json:"outcome"`
	Reason  string `json:"reason,omitempty"`
	Files   int    `json:"files,omitempty"`
	Bytes   int64  `json:"bytes,omitempty"`
}

// PromptCacheClusterUsage are the counters of the cluster copy of one worker.
type PromptCacheClusterUsage struct {
	BacklogFiles  int   `json:"backlog_files,omitempty"`
	BacklogBytes  int64 `json:"backlog_bytes,omitempty"`
	Uploaded      int64 `json:"uploaded,omitempty"`
	UploadedBytes int64 `json:"uploaded_bytes,omitempty"`
	Pulled        int64 `json:"pulled,omitempty"`
	PulledBytes   int64 `json:"pulled_bytes,omitempty"`
	PullHits      int64 `json:"pull_hits,omitempty"`
	PullMisses    int64 `json:"pull_misses,omitempty"`
	// Skipped counts the entries not uploaded, by reason: too_large,
	// superseded, opt_out or purged.
	Skipped        map[string]int64 `json:"skipped,omitempty"`
	LastError      string           `json:"last_error,omitempty"`
	LastErrorAgeMs int64            `json:"last_error_age_ms,omitempty"`
}

// PromptCacheUsesRequest tells the store which entries of a node are in use.
// Only the key and AgeMs of an entry count.
type PromptCacheUsesRequest struct {
	Entries []PromptCacheEntryRef `json:"entries"`
}

// PromptCacheTicketRequest asks the frontend for permission to upload one
// entry. Without its SHA256 it only asks whether the store would take it. Entry.AgeMs is the age of its last use.
type PromptCacheTicketRequest struct {
	Incarnation string              `json:"incarnation"`
	Entry       PromptCacheEntryRef `json:"entry"`
}

// PromptCacheTicketReply says where to upload an entry.
type PromptCacheTicketReply struct {
	ID int64 `json:"id"`
	// Have says the store holds the entry already, so there is no upload.
	Have   bool        `json:"have,omitempty"`
	URL    string      `json:"url,omitempty"`
	Header http.Header `json:"header,omitempty"`
	// Older are entries of the same namespace, model directory and compat id
	// with fewer tokens, at most 32. The upload may supersede them.
	Older []PromptCacheOlder `json:"older,omitempty"`
}

// PromptCacheOlder is an entry that a longer one may replace.
type PromptCacheOlder struct {
	Name    string `json:"name"`
	NTokens int64  `json:"n_tokens"`
}
