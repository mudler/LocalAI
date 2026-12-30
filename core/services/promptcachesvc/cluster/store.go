package cluster

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"hash"
	"io"
	"time"

	"gorm.io/gorm"

	"github.com/mudler/LocalAI/core/config"
	"github.com/mudler/LocalAI/core/services/advisorylock"
	"github.com/mudler/LocalAI/core/services/promptcachesvc"
	"github.com/mudler/LocalAI/core/services/storage"
	"github.com/mudler/xlog"
)

// The kinds of a central store.
const (
	// KindS3: the workers move the bytes themselves, over presigned URLs.
	KindS3 = "s3"
	// KindFrontend: the bytes go through a frontend to its data path.
	KindFrontend = "frontend"
)

const (
	// URLTTL is how long a presigned URL is valid.
	URLTTL = 15 * time.Minute
	// MaxS3ObjectBytes is the most one S3 PUT takes.
	MaxS3ObjectBytes = int64(5) << 30
	// DefaultS3MaxBytes caps an S3 store when no cap is set.
	DefaultS3MaxBytes = int64(100) << 30
)

var (
	// ErrPurgesPending: the node has not applied every purge yet, so what it
	// holds may be purged. It asks again after its next sync.
	ErrPurgesPending = errors.New("the node has purges to apply first")
	// ErrBusy: the entry is being uploaded, or too many others are.
	ErrBusy = errors.New("the store is busy with other uploads")
	// ErrPurged: the entry was purged.
	ErrPurged = errors.New("the entry was purged")
	// ErrExpired: the ticket is gone or was replaced. A new one may work.
	ErrExpired = errors.New("the ticket is no longer valid")
	// ErrTooLarge: the store never takes an entry of this size.
	ErrTooLarge = errors.New("the entry is too large for the store")
	// ErrOff: the cluster copy is off.
	ErrOff = errors.New("the cluster copy of the prompt cache is off")
	// ErrBadEntry: the request names no entry of the cache.
	ErrBadEntry = errors.New("not a prompt cache entry")
	// ErrNotRouted: no frontend sent the node a request of this user and
	// model lately, so it has no entry of theirs to upload.
	ErrNotRouted = errors.New("no request of this user and model went to the node lately")
	// ErrMismatch: the object is not the one the ticket was for.
	ErrMismatch = errors.New("the uploaded object does not match its ticket")
	// ErrNotFound: the node has no grant for the entry, or the entry is gone.
	// The two look the same, so a node cannot probe what the store holds.
	ErrNotFound = errors.New("the store has no such entry for this node")
)

// Service is the central store on one frontend. Every frontend runs one on the
// same database; New checks and migrates it.
type Service struct {
	DB      *gorm.DB
	Objects storage.ObjectStore
	Ledger  promptcachesvc.Ledger
	// Settings gives the settings in force.
	Settings func() config.PromptCacheConfig
	// ModelTTLs gives the time to live of the models (model16) that set their
	// own. Nil is none.
	ModelTTLs func() map[string]time.Duration
	// InstanceID is the id of this frontend in the instances table.
	InstanceID string
	// Live lists the ids of the frontends that are alive.
	Live func(ctx context.Context) ([]string, error)
	// Now is the clock; time.Now when nil.
	Now func() time.Time

	parses chan struct{} // see maxParses
}

// New migrates the tables under the schema-migrate lock and returns the
// service.
func New(s Service) (*Service, error) {
	if s.DB == nil || s.Objects == nil || s.Ledger == nil || s.Settings == nil {
		return nil, errors.New("the central prompt cache store needs a database, an object store, the purge log and the settings")
	}
	if err := advisorylock.WithLockCtx(context.Background(), s.DB, advisorylock.KeySchemaMigrate, func() error {
		if err := s.DB.AutoMigrate(&Entry{}, &Grant{}, &Route{}, &StoreCheck{}); err != nil {
			return err
		}
		// Rows from before each ticket had an object of its own.
		return s.DB.Model(&Entry{}).Where("object = ?", "").Update("object", gorm.Expr("object_key")).Error
	}); err != nil {
		return nil, fmt.Errorf("migrating the index of the cluster copies: %w", err)
	}
	s.parses = make(chan struct{}, maxParses)
	return &s, nil
}

func (s *Service) now() time.Time {
	if s.Now != nil {
		return s.Now()
	}
	return time.Now()
}

func (s *Service) enabled() bool {
	c := s.Settings()
	return c.Cluster && !c.DiskDisabled
}

func (s *Service) presigner() (storage.Presigner, bool) {
	p, ok := s.Objects.(storage.Presigner)
	return p, ok
}

func (s *Service) kind() string {
	if _, ok := s.presigner(); ok {
		return KindS3
	}
	return KindFrontend
}

func (s *Service) modelTTLs() map[string]time.Duration {
	if s.ModelTTLs == nil {
		return nil
	}
	return s.ModelTTLs()
}

func (s *Service) ttl(model16 string) time.Duration {
	if t, ok := s.modelTTLs()[model16]; ok {
		return t
	}
	return s.Settings().TTL
}

// maxBytes is the cap of a store that holds used bytes. The automatic cap on
// the disk of the frontends counts what the store holds as free, or the cap
// would shrink as the store fills.
func (s *Service) maxBytes(used int64) int64 {
	mib := s.Settings().ClusterMaxSizeMiB
	if mib > 0 {
		return int64(mib) << 20
	}
	if s.kind() == KindS3 {
		return DefaultS3MaxBytes
	}
	if d, ok := s.Objects.(interface{ FreeBytes() (uint64, error) }); ok {
		if free, err := d.FreeBytes(); err == nil {
			// Never 0: to the sweep that means no cap.
			return max(config.PromptCacheMaxBytes(0, free+uint64(max(used, 0))), 1)
		}
	}
	return config.DefaultPromptCacheMaxBytes
}

// Upload stores the bytes of a ticket on the store of the frontends. Bytes of
// another size or sha256 than the ticket says never become an object.
func (s *Service) Upload(ctx context.Context, nodeID string, id int64, body io.Reader) error {
	if !s.enabled() {
		return ErrOff
	}
	e, err := s.ticket(ctx, nodeID, id)
	if err != nil {
		return err
	}
	// After this time another node may take the entry over.
	if e.State != StatePending {
		return s.ended(ctx, id)
	}
	if s.now().Sub(e.CreatedAt) >= URLTTL {
		return ErrExpired
	}
	claim := s.DB.WithContext(ctx).Model(&Entry{}).Where("id = ? AND state = ? AND uploading = ?", id, StatePending, false).Update("uploading", true)
	if claim.Error != nil {
		return claim.Error
	}
	if claim.RowsAffected == 0 {
		return ErrBusy
	}
	if err := s.Objects.Put(ctx, e.Object, &checkedReader{r: body, left: e.SizeBytes, want: e.SHA256, sum: sha256.New()}); err != nil {
		// Also when the worker went away. Without this it takes a new ticket.
		if err := s.DB.WithContext(context.WithoutCancel(ctx)).Model(&Entry{}).Where("id = ?", id).Update("uploading", false).Error; err != nil {
			xlog.Warn("Could not free a ticket after a failed upload", "error", err)
		}
		return err
	}
	res := s.DB.WithContext(ctx).Model(&Entry{}).Where("id = ? AND state = ?", id, StatePending).Update("received", true)
	if res.Error != nil {
		return res.Error
	}
	if res.RowsAffected == 0 {
		// Purged, swept or taken over while the bytes came in, so whoever did
		// that did not see this object.
		return errors.Join(s.ended(ctx, id), s.discard(ctx, e))
	}
	return nil
}

// checkedReader passes on exactly the bytes of a ticket. It fails before the
// end of any others, so the store, which finishes an object only after a clean
// end, keeps nothing of them.
type checkedReader struct {
	r    io.Reader
	left int64
	want string
	sum  hash.Hash
}

func (c *checkedReader) Read(p []byte) (int, error) {
	n, err := c.r.Read(p)
	c.left -= int64(n)
	if c.left < 0 {
		return 0, fmt.Errorf("%w: more bytes than the ticket", ErrTooLarge)
	}
	_, _ = c.sum.Write(p[:n]) // hash.Hash.Write never returns an error
	if !errors.Is(err, io.EOF) {
		return n, err
	}
	if c.left > 0 {
		return n, fmt.Errorf("%w: %d bytes are missing", ErrMismatch, c.left)
	}
	if hex.EncodeToString(c.sum.Sum(nil)) != c.want {
		return n, fmt.Errorf("%w: another sha256", ErrMismatch)
	}
	return n, io.EOF
}
