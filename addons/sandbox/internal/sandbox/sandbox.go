package sandbox

import (
	"context"

	coresandbox "github.com/mudler/LocalAI/core/services/studio/sandbox"
)

// The interfaces and types of a sandbox are the ones of the chats
// (core/services/studio/sandbox): the add-on's backends implement them, and
// the Host backend and the runner that keeps the sandboxes of the chats live
// there, shared by the add-on and by the chats' built-in bash.
type (
	Backend      = coresandbox.Backend
	Discarder    = coresandbox.Discarder
	Env          = coresandbox.Env
	Spec         = coresandbox.Spec
	PortHandler  = coresandbox.PortHandler
	Sandbox      = coresandbox.Sandbox
	Cmd          = coresandbox.Cmd
	TTY          = coresandbox.TTY
	Process      = coresandbox.Process
	SnapshotRef  = coresandbox.SnapshotRef
	IndexedEntry = coresandbox.IndexedEntry
	IndexRecord  = coresandbox.IndexRecord
	UpperIndex   = coresandbox.UpperIndex
)

// Defaults for the zero fields of a Spec and a Cmd.
const (
	DefaultCPUs   = coresandbox.DefaultCPUs
	DefaultMemory = coresandbox.DefaultMemory
	DefaultDisk   = coresandbox.DefaultDisk
	DefaultDir    = coresandbox.DefaultDir
	AgentPort     = coresandbox.AgentPort
)

// The sync of a tree by path is the one of the chats.
type (
	SyncResult = coresandbox.SyncResult
	Syncer     = coresandbox.Syncer
)

var (
	// ErrFullSync means the changes cannot be applied by path; read the whole
	// view.
	ErrFullSync = coresandbox.ErrFullSync
	// SyncLower brings a materialized tree up to date from the change sets
	// after its base revision.
	SyncLower = coresandbox.SyncLower
	// SyncLowerBudget is SyncLower under the time limit the refresh carries
	// in its context. A sync that ran out of it returns ErrSyncBudget.
	SyncLowerBudget = coresandbox.SyncLowerBudget
	// WithSyncBudget sets that limit.
	WithSyncBudget = coresandbox.WithSyncBudget
	ErrSyncBudget  = coresandbox.ErrSyncBudget
	// UnderSyncBudget puts another kind of sync under the same time limit.
	UnderSyncBudget = coresandbox.UnderSyncBudget
)

// CheckPorts reports a port outside 1 to 65535, the reserved AgentPort or a
// nil handler.
func CheckPorts(ports map[int]PortHandler) error { return coresandbox.CheckPorts(ports) }

// ImageCache is implemented by a backend that pulls its images from a
// registry and keeps them in a cache by digest. The profile delivery uses it
// to prepare an image before the first sandbox needs it, and to delete the
// images of old releases. A backend that has no images (the host backend)
// does not implement it.
type ImageCache interface {
	// ImageCached says whether ref is in the cache, ready to boot.
	ImageCached(ctx context.Context, ref string) bool
	// PrepareImage pulls ref and converts it into the cache. A pull reports
	// its progress to the ociimage.Progress in ctx, when there is one.
	PrepareImage(ctx context.Context, ref string) error
	// ForgetImage deletes ref from the cache; an absent image is not an error.
	ForgetImage(ctx context.Context, ref string) error
}
