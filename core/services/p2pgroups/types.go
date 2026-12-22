package p2pgroups

import (
	"context"
	"errors"
	"fmt"
	"time"
)

// Kind is the kind of a shared resource.
type Kind string

const (
	// KindRemote is a remote: a saved connection to another server.
	KindRemote Kind = "remote"
	// KindFederation is a federation group: one model name served by several
	// instances.
	KindFederation Kind = "federation"
	// KindFolder and KindAgent are reserved for the folder and agent shares.
	// They are accepted once a Resolver is registered for them.
	KindFolder Kind = "folder"
	KindAgent  Kind = "agent"
	// KindCollection and KindWorker are the other kinds of the sharing center.
	KindCollection Kind = "collection"
	KindWorker     Kind = "worker"
)

// Limits.
const (
	MaxGroups       = 100
	MaxMembers      = 100
	MaxPeople       = 100
	MaxShares       = 500
	MaxNameLen      = 64
	maxIDLen        = 256
	maxPeerIDLen    = 128
	maxAccountIDLen = 128
)

// Errors a caller can switch on with errors.Is.
var (
	ErrNotFound = errors.New("sharing group not found")
	ErrConflict = errors.New("a sharing group with that name already exists")
	// ErrInvalid is wrapped by the errors that carry a message.
	ErrInvalid = errors.New("invalid sharing group")
)

func invalid(format string, a ...any) error {
	return fmt.Errorf("%w: %s", ErrInvalid, fmt.Sprintf(format, a...))
}

// ShareRef names one shared resource.
type ShareRef struct {
	Kind Kind   `json:"kind"`
	ID   string `json:"id"`
}

// Group is a sharing group.
type Group struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	// Members are the peer IDs of paired peers: devices, or remotes over P2P.
	Members []string `json:"members"`
	// People are the IDs of local accounts that belong to the group.
	People []string `json:"people"`
	// Shares are the resources assigned to the group.
	Shares    []ShareRef `json:"shares"`
	CreatedAt time.Time  `json:"created_at"`
	UpdatedAt time.Time  `json:"updated_at"`
}

// Resource is something that can be shared: a row of the matrix.
type Resource struct {
	Kind Kind   `json:"kind"`
	ID   string `json:"id"`
	Name string `json:"name"`
}

// Resolver lists the resources of one kind. A kind that has none registered
// cannot be assigned.
type Resolver interface {
	Kind() Kind
	List(ctx context.Context) ([]Resource, error)
}

// Peer is a paired peer that can be a member.
type Peer struct {
	PeerID string `json:"peer_id"`
	Label  string `json:"label"`
}

// Directory says which peers and accounts exist now. A nil function is not
// checked.
type Directory struct {
	// Peers lists the paired peers that are not revoked.
	Peers func(ctx context.Context) ([]Peer, error)
	// Accounts returns the display name of each account of ids that exists.
	Accounts func(ctx context.Context, ids []string) (map[string]string, error)
}

// Store keeps the groups. The JSON and GORM stores pass the same tests.
type Store interface {
	// List returns the groups by name.
	List(ctx context.Context) ([]Group, error)
	// Get returns one group or ErrNotFound.
	Get(ctx context.Context, id string) (Group, error)
	// Save creates or replaces a group.
	Save(ctx context.Context, g Group) error
	// Delete removes a group; ErrNotFound for an unknown ID.
	Delete(ctx context.Context, id string) error
}

// MemberView is a member as the hub shows it.
type MemberView struct {
	PeerID string `json:"peer_id"`
	Label  string `json:"label,omitempty"`
	// Paired is false when the peer is no longer paired: it sees nothing.
	Paired bool `json:"paired"`
}

// PersonView is a local account of a group.
type PersonView struct {
	ID   string `json:"id"`
	Name string `json:"name,omitempty"`
}

// GroupView is a group with its members and shares worked out.
type GroupView struct {
	ID        string       `json:"id"`
	Name      string       `json:"name"`
	Members   []MemberView `json:"members"`
	People    []PersonView `json:"people"`
	Shares    []Resource   `json:"shares"`
	CreatedAt time.Time    `json:"created_at"`
	UpdatedAt time.Time    `json:"updated_at"`
}

// CreateRequest makes a group.
type CreateRequest struct {
	Name    string     `json:"name"`
	Members []string   `json:"members"`
	People  []string   `json:"people"`
	Shares  []ShareRef `json:"shares"`
}

// UpdateRequest changes a group. A nil field is left as it is.
type UpdateRequest struct {
	Name    *string     `json:"name"`
	Members *[]string   `json:"members"`
	People  *[]string   `json:"people"`
	Shares  *[]ShareRef `json:"shares"`
}

// Matrix is the table of resources by groups.
type Matrix struct {
	Groups []GroupRef  `json:"groups"`
	Rows   []MatrixRow `json:"rows"`
	// Kinds are the kinds that can be assigned now.
	Kinds []Kind `json:"kinds"`
}

// GroupRef names a group.
type GroupRef struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

// MatrixRow is a resource and the IDs of the groups it is assigned to.
type MatrixRow struct {
	Resource
	Groups []string `json:"groups"`
}

// VisibleShare is a resource that a peer sees, and the groups that give it.
type VisibleShare struct {
	Resource
	Groups []GroupRef `json:"groups"`
}
