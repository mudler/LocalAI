package p2pshare

import (
	"errors"
	"time"
)

// Protocol is the libp2p protocol of the file share stream. It is the same
// string as p2pnet.ProtoFileShare.
const Protocol = "/localai/fileshare/1"

const (
	// KindPath is a folder under the root (the data path).
	KindPath = "path"
	// KindCollection is a Files collection. It is reserved: v1 refuses it.
	KindCollection = "collection"

	// AccessRead is the only access of v1.
	AccessRead = "read"
)

// Operations of the protocol.
const (
	OpShares = "shares"
	OpList   = "list"
	OpStat   = "stat"
	OpRead   = "read"
)

// Error codes of a response.
const (
	CodeShareGone = "share_gone" // no such share, or not offered to the peer
	CodeNotFound  = "not_found"  // no such path in the share
	CodeInvalid   = "invalid"
	CodeInternal  = "internal"
)

const (
	// MaxChunk is the most bytes that one read request returns.
	MaxChunk = 8 << 20
	// MaxEntries is the most entries that one list returns.
	MaxEntries = 10000

	maxRequest  = 64 << 10
	maxResponse = 16 << 20
)

var (
	// ErrInvalid is a request that cannot be served: a bad name or path.
	ErrInvalid = errors.New("p2pshare: invalid request")
	// ErrNotFound is a share that does not exist.
	ErrNotFound = errors.New("p2pshare: share not found")
	// ErrConflict is a share name that is in use.
	ErrConflict = errors.New("p2pshare: a share with that name exists")
	// ErrUnsupported is a share kind or access that v1 does not have.
	ErrUnsupported = errors.New("p2pshare: not supported yet")
	// ErrRevoked is returned by the client when the owner no longer offers
	// the share: the mount and its cache are gone.
	ErrRevoked = errors.New("p2pshare: the owner no longer offers this share")
	// ErrOffline is returned by the client when the owner cannot be reached
	// and nothing is cached.
	ErrOffline = errors.New("p2pshare: the owner is not reachable")
	// ErrRelayed is returned by the client when only a relayed path reaches
	// the owner: a bulk transfer needs a direct connection.
	ErrRelayed = errors.New("p2pshare: bulk transfer needs a direct connection to the owner; the only path is relayed")
	// ErrChanged is returned when the file changed during a transfer.
	ErrChanged = errors.New("p2pshare: the file changed during the transfer")
)

// Share is a folder that the owner offers.
type Share struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	Kind string `json:"kind"`
	// Path is the folder, relative to the root, with slashes.
	Path string `json:"path,omitempty"`
	// Collection names a Files collection (reserved).
	Collection string `json:"collection,omitempty"`
	Access     string `json:"access"`
	// Peers are the paired peers that the share is offered to; empty means
	// every paired peer.
	Peers []string `json:"peers,omitempty"`
	// Groups are the sharing groups that the share is assigned to. Reserved:
	// sharing groups set it later; v1 stores it and does not read it.
	Groups    []string  `json:"groups,omitempty"`
	CreatedAt time.Time `json:"created_at"`
	CreatedBy string    `json:"created_by,omitempty"`
}

// CreateRequest makes a share.
type CreateRequest struct {
	Name       string   `json:"name"`
	Kind       string   `json:"kind,omitempty"`
	Path       string   `json:"path,omitempty"`
	Collection string   `json:"collection,omitempty"`
	Access     string   `json:"access,omitempty"`
	Peers      []string `json:"peers,omitempty"`
}

// Offered is a share as a peer sees it: nothing of the owner's file system.
type Offered struct {
	ID     string `json:"id"`
	Name   string `json:"name"`
	Access string `json:"access"`
}

// Entry is a file or a folder of a share.
type Entry struct {
	Name     string    `json:"name"`
	Kind     string    `json:"kind"` // file or dir
	Size     int64     `json:"size"`
	Modified time.Time `json:"modified"`
	// ETag changes when the file does; a resume is valid only for one ETag.
	ETag string `json:"etag,omitempty"`
}

// Request is what a peer sends on the stream: one request per stream.
type Request struct {
	Op    string `json:"op"`
	Share string `json:"share,omitempty"`
	Path  string `json:"path,omitempty"`
	// Offset and Length select the bytes of a read; Length 0 means MaxChunk.
	Offset int64 `json:"offset,omitempty"`
	Length int64 `json:"length,omitempty"`
}

// Response is the header of the answer. After a read header with OK set,
// Length raw bytes follow.
type Response struct {
	OK        bool      `json:"ok"`
	Code      string    `json:"code,omitempty"`
	Error     string    `json:"error,omitempty"`
	Shares    []Offered `json:"shares,omitempty"`
	Entries   []Entry   `json:"entries,omitempty"`
	Truncated bool      `json:"truncated,omitempty"`
	Entry     *Entry    `json:"entry,omitempty"`
	Offset    int64     `json:"offset,omitempty"`
	Length    int64     `json:"length,omitempty"`
}
