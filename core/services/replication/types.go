// SPDX-License-Identifier: MIT

// Package replication publishes immutable recovery points to a single trusted
// peer. Only a successful commit advances a dataset's durable revision.
package replication

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"path/filepath"
	"regexp"
	"strings"
	"time"
)

const (
	Protocol    = 1
	ChunkSize   = 4 << 20
	maxManifest = 32 << 20
	maxBatch    = 1024
	Off         = "off"
	Full        = "full"
	Selected    = "selected"
	Inventory   = "inventory"
	External    = "external"
)

// A dataset is also a consistency group. Members are published together or
// discarded together. Names and local source paths never identify a dataset.
type Dataset struct {
	ID           string   `json:"id"`
	Name         string   `json:"name"`
	Format       string   `json:"format"`
	Version      uint64   `json:"version"`
	Adapter      string   `json:"adapter"`
	Modes        []string `json:"modes"`
	Default      Policy   `json:"default"`
	Dependencies []string `json:"dependencies,omitempty"`
}

type Policy struct {
	Mode            string   `json:"mode"`
	Paths           []string `json:"paths,omitempty"`
	Required        bool     `json:"required"`
	Continuous      bool     `json:"continuous,omitempty"`
	IntervalSeconds int      `json:"interval_seconds"`
	RetentionDays   int      `json:"retention_days"`
}

type Settings struct {
	Enabled       bool              `json:"enabled"`
	ProtectWrites bool              `json:"protect_writes"`
	GraceSeconds  int               `json:"grace_seconds"`
	VerifyHours   int               `json:"verify_hours"`
	Policies      map[string]Policy `json:"policies"`
}

// Providers may use a built-in adapter or stream their own consistent export.
// Capture must give Add stable bytes and report any change invalidating the
// group before returning. Calls to Add are serial.
type Provider interface {
	Dataset() Dataset
	Capture(context.Context, Policy, Writer) error
}

type Writer interface {
	Add(path string, kind Kind, mode fs.FileMode, src io.Reader) error
	Inventory(path string, size int64, sha256 string) error
	Check(Check)
	SkipLink()
}

// Optional providers can add semantic checks using a private reconstructed
// copy. No executable or validation code received from a peer is run.
type Validator interface {
	Validate(context.Context, Manifest, fs.FS) error
}

type ChangeSource interface {
	Subscribe(context.Context, func()) error
}

// A database managed by the operator can report native durability without
// claiming LocalAI has a restorable copy of it.
type Monitor interface {
	Check(context.Context) (string, error)
}

type Kind string

const (
	Bytes     Kind = "bytes"
	SQLite    Kind = "sqlite"
	SQLiteLTX Kind = "sqlite-ltx"
	Bolt      Kind = "bbolt"
	JSON      Kind = "json"
	Model     Kind = "model"
	Reference Kind = "reference"
	Link      Kind = "link"
)

type File struct {
	Path       string    `json:"path"`
	Kind       Kind      `json:"kind"`
	Size       int64     `json:"size"`
	SHA256     string    `json:"sha256"`
	Executable bool      `json:"executable,omitempty"`
	Chunks     []string  `json:"chunks,omitempty"`
	Target     string    `json:"target,omitempty"`
	LTX        []Segment `json:"ltx,omitempty"`
}

// Keep the routable envelope independent of the payload format. A storage
// peer only needs this metadata and the list of opaque content addresses.
type Envelope struct {
	Protocol      int    `json:"protocol"`
	Dataset       string `json:"dataset"`
	Format        string `json:"format"`
	Version       uint64 `json:"version"`
	SkippedLinks  int    `json:"skipped_links,omitempty"`
	SourceVersion string `json:"source_version,omitempty"`
	Mode          string `json:"mode"`
	RetentionDays int    `json:"retention_days"`
}

type Manifest struct {
	Envelope
	Files        []File   `json:"files"`
	Dependencies []string `json:"dependencies,omitempty"`
	Checks       []Check  `json:"checks,omitempty"`
}

// Check describes a built-in invariant. It is data, never a query or code
// supplied by a provider.
type Check struct {
	Database  string `json:"database"`
	Table     string `json:"table"`
	Column    string `json:"column"`
	Digest    string `json:"digest,omitempty"`
	Optional  bool   `json:"optional,omitempty"`
	Directory string `json:"directory"`
	Layout    string `json:"layout"`
}

type Receipt struct {
	Envelope
	ID             string    `json:"id"`
	ManifestSHA256 string    `json:"manifest_sha256"`
	Created        time.Time `json:"created"`
	Bytes          int64     `json:"bytes"`
	Files          int       `json:"files"`
	References     int       `json:"references"`
	SQLiteStreams  int       `json:"sqlite_streams,omitempty"`
	Verified       time.Time `json:"verified"`
	Pinned         bool      `json:"pinned,omitempty"`
	Superseded     time.Time `json:"superseded,omitzero"`
}

// Pin state, supersession and the time of the latest check can change.
// A confirmation must refer to the same immutable point.
func (r Receipt) samePoint(other Receipt) bool {
	return r.ID == other.ID && r.ManifestSHA256 == other.ManifestSHA256 && r.Envelope == other.Envelope && r.Created.Equal(other.Created) &&
		r.Bytes == other.Bytes && r.Files == other.Files && r.References == other.References && r.SQLiteStreams == other.SQLiteStreams
}

// Target is implemented by both local storage and the instance protocol.
// Chunk bytes are independent of object names, directory layout and content.
type Target interface {
	Missing(context.Context, []string) ([]string, error)
	Put(context.Context, string, []byte) error
	Commit(context.Context, Manifest) (Receipt, error)
	Activate(context.Context, RecoverySet) error
	Verify(context.Context, string, string) (Receipt, error)
	Latest(context.Context, string) (Receipt, error)
	History(context.Context, string) ([]Receipt, error)
}

var (
	validID        = regexp.MustCompile(`^[a-z0-9][a-z0-9_.-]{0,223}$`)
	validHash      = regexp.MustCompile(`^[a-f0-9]{64}$`)
	sqlName        = regexp.MustCompile(`^[a-zA-Z_][a-zA-Z0-9_]{0,62}$`)
	ErrInvalid     = errors.New("invalid recovery point")
	ErrCorrupt     = errors.New("recovery point failed integrity verification")
	ErrMissing     = errors.New("missing replicated object")
	ErrUnsupported = errors.New("unsupported replication format")
	ErrBlocked     = errors.New("writes paused because required replication is overdue")
)

func safeID(id string) bool { return validID.MatchString(id) && safeName(id) }

func safeName(name string) bool {
	if len(name) > 4096 || name == "." || !fs.ValidPath(name) || strings.ContainsAny(name, "\\:\x00") || !filepath.IsLocal(filepath.FromSlash(name)) {
		return false
	}
	// Reject aliases even when the sender is on a case-sensitive filesystem.
	// A Windows receiver cannot materialize a reserved device name.
	for part := range strings.SplitSeq(name, "/") {
		if strings.HasSuffix(part, ".") || strings.HasSuffix(part, " ") {
			return false
		}
		base, _, _ := strings.Cut(part, ".")
		switch strings.ToUpper(base) {
		case "AUX", "CON", "PRN", "NUL", "CONIN$", "CONOUT$":
			return false
		}
		if len(base) == 4 && base[3] >= '1' && base[3] <= '9' && (strings.EqualFold(base[:3], "COM") || strings.EqualFold(base[:3], "LPT")) {
			return false
		}
	}
	return true
}

func digest(b []byte) string {
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

func (m Manifest) validateHeader() error {
	if m.Protocol != Protocol {
		return ErrUnsupported
	}
	if !safeID(m.Dataset) || m.SkippedLinks < 0 || !validID.MatchString(m.Format) || m.Version == 0 || m.RetentionDays < 0 || m.RetentionDays > 36500 || len(m.SourceVersion) > 128 {
		return ErrInvalid
	}
	if m.Mode != Inventory && m.Mode != Full && m.Mode != Selected {
		return ErrInvalid
	}
	for _, id := range m.Dependencies {
		if !safeID(id) || id == m.Dataset {
			return ErrInvalid
		}
	}
	return nil
}

func (m Manifest) encode() ([]byte, error) {
	if err := m.validateHeader(); err != nil {
		return nil, err
	}
	last := ""
	for _, f := range m.Files {
		if !safeName(f.Path) || f.Path <= last || f.Size < 0 || f.Size > 1<<50 || !validHash.MatchString(f.SHA256) {
			return nil, ErrInvalid
		}
		last = f.Path
		if f.Kind != Link && f.Target != "" {
			return nil, ErrInvalid
		}
		if f.Kind != SQLiteLTX && len(f.LTX) != 0 {
			return nil, ErrInvalid
		}
		switch f.Kind {
		case SQLiteLTX:
			if err := f.validateLTX(); err != nil {
				return nil, err
			}
			continue
		case Link:
			if !m.validAlias(f) {
				return nil, ErrInvalid
			}
			continue
		case Reference:
			if len(f.Chunks) != 0 || m.Mode == Full {
				return nil, ErrInvalid
			}
			continue
		case SQLite, Bolt, Bytes, JSON, Model:
		default:
			return nil, ErrUnsupported
		}
		if !f.validChunks() {
			return nil, ErrInvalid
		}
	}
	for _, c := range m.Checks {
		if !safeName(c.Database) || !safeName(c.Directory) || !sqlName.MatchString(c.Table) || !sqlName.MatchString(c.Column) || (c.Digest != "" && !sqlName.MatchString(c.Digest)) || (c.Layout != "flat" && c.Layout != "sha256") {
			return nil, ErrInvalid
		}
	}
	b, err := json.Marshal(m)
	if len(b) > maxManifest {
		return nil, fmt.Errorf("replication manifest exceeds %d bytes", maxManifest)
	}
	return b, err
}

func (f File) validChunks() bool {
	if int64(len(f.Chunks)) != (f.Size+chunkSize(f.Kind)-1)/chunkSize(f.Kind) {
		return false
	}
	for _, key := range f.Chunks {
		if !validHash.MatchString(key) {
			return false
		}
	}
	return true
}

func chunkSize(k Kind) int64 {
	if k == SQLite {
		return 64 << 10
	}
	return ChunkSize
}
