package p2psharing

import (
	"encoding/json"
	"errors"
	"fmt"
	"time"
)

// Protocol is the libp2p protocol of the sharing center stream.
const Protocol = "/localai/share/1"

// Version is the version of the stream's request and response.
const Version = 1

// Kind is the kind of a shared resource.
type Kind string

// The kinds of share.
const (
	KindFolder     Kind = "folder"
	KindCollection Kind = "collection"
	KindAgent      Kind = "agent"
	KindWorker     Kind = "worker"
)

// AudienceMode says who of the paired peers a share is offered to.
type AudienceMode string

// The audiences.
const (
	// AudienceAll is every paired peer.
	AudienceAll AudienceMode = "all"
	// AudiencePeers is the listed peers.
	AudiencePeers AudienceMode = "peers"
	// AudienceGroups is the members of the listed sharing groups.
	AudienceGroups AudienceMode = "groups"
	// AudiencePeople is the devices of the listed local accounts.
	AudiencePeople AudienceMode = "people"
)

// Direction is where the resource lives.
type Direction string

// The directions.
const (
	// DirOut is a share of this instance: "I share".
	DirOut Direction = "out"
	// DirIn is a share of a peer, as the catalog shows it: "Shared with me".
	DirIn Direction = "in"
)

// Access is what a peer may do with a share. The order is the order of
// strength: a share that grants invoke also grants read.
type Access string

// The access levels.
const (
	AccessRead   Access = "read"
	AccessInvoke Access = "invoke"
	AccessLend   Access = "lend"
)

func (a Access) rank() int {
	switch a {
	case AccessRead:
		return 1
	case AccessInvoke:
		return 2
	case AccessLend:
		return 3
	}
	return 0
}

// Covers reports whether a grants at least what need asks.
func (a Access) Covers(need Access) bool { return a.rank() >= need.rank() && need.rank() > 0 }

// State is the state of a share.
type State string

// The states.
const (
	// StateActive is a share that peers of the audience may open.
	StateActive State = "active"
	// StatePending waits for an approval (a worker lent to this instance
	// that its owner has not accepted yet).
	StatePending State = "pending"
	// StatePaused is a share that is kept and offered to nobody.
	StatePaused State = "paused"
	// StateRevoked is a share that ended; it is listed only as history.
	StateRevoked State = "revoked"
)

// Audience says who may see and open a share.
type Audience struct {
	Mode AudienceMode `json:"mode"`
	// Peers are peer IDs (mode peers).
	Peers []string `json:"peers,omitempty"`
	// Groups are sharing group IDs (mode groups).
	Groups []string `json:"groups,omitempty"`
	// People are IDs of local accounts (mode people).
	People []string `json:"people,omitempty"`
}

// Share is one thing shared, in either direction.
type Share struct {
	ID string `json:"id"`
	// Kind is the kind of the resource.
	Kind Kind `json:"kind"`
	// Ref names the resource on the owner: a folder path, a collection name,
	// an agent ID. It is never sent to a peer.
	Ref string `json:"ref"`
	// Name is what the peers see.
	Name string `json:"name"`
	// Owner is the account of the owner of the resource, or the peer ID of
	// the instance that offers an incoming share.
	Owner     string    `json:"owner,omitempty"`
	Audience  Audience  `json:"audience"`
	Direction Direction `json:"direction"`
	Access    Access    `json:"access"`
	State     State     `json:"state"`
	// Params are the settings that belong to one kind: the tools an agent
	// share exposes, the resources a worker lends.
	Params    json.RawMessage `json:"params,omitempty"`
	CreatedAt time.Time       `json:"created_at"`
	UpdatedAt time.Time       `json:"updated_at"`
}

// OpSpec is an operation of a kind and the access it needs.
type OpSpec struct {
	Name   string `json:"name"`
	Access Access `json:"access"`
}

// Description is what the catalog tells a peer about a share.
type Description struct {
	Title   string `json:"title"`
	Summary string `json:"summary,omitempty"`
	// Ops are the operations a peer may open on it.
	Ops []OpSpec `json:"ops"`
	// Meta is kind-specific and safe for a peer to read: the tools of an
	// agent, the resource caps of a worker. Never a path or a credential.
	Meta map[string]any `json:"meta,omitempty"`
}

// CatalogEntry is a share as a peer sees it.
type CatalogEntry struct {
	ID          string `json:"id"`
	Kind        Kind   `json:"kind"`
	Name        string `json:"name"`
	Access      Access `json:"access"`
	Description        // title, summary, ops, meta
}

// Request is the first line a peer sends on the stream.
type Request struct {
	V  int    `json:"v"`
	Op string `json:"op"` // catalog, open or cancel
	// Kind and Ref (the share ID) select the share of an open.
	Kind Kind   `json:"kind,omitempty"`
	Ref  string `json:"ref,omitempty"`
	// Call is the operation of the kind that an open starts ("list", "chat").
	Call   string          `json:"call,omitempty"`
	Params json.RawMessage `json:"params,omitempty"`
	// ID is the call that a cancel ends.
	ID string `json:"id,omitempty"`
}

// The operations of the stream.
const (
	OpCatalog = "catalog"
	OpOpen    = "open"
	OpCancel  = "cancel"
)

// Header is the first line of the answer. After an open with status 200 the
// stream carries the kind's own protocol.
type Header struct {
	Status  int            `json:"status"`
	Error   string         `json:"error,omitempty"`
	Call    string         `json:"call,omitempty"`
	Catalog []CatalogEntry `json:"catalog,omitempty"`
}

// Errors a caller can switch on with errors.Is.
var (
	ErrNotFound    = errors.New("p2psharing: share not found")
	ErrInvalid     = errors.New("p2psharing: invalid share")
	ErrConflict    = errors.New("p2psharing: a share with that name exists")
	ErrForbidden   = errors.New("p2psharing: not allowed")
	ErrUnsupported = errors.New("p2psharing: unsupported")
)

func invalid(format string, a ...any) error {
	return fmt.Errorf("%w: %s", ErrInvalid, fmt.Sprintf(format, a...))
}
