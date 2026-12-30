// Package cluster keeps the cluster copy of the disk prompt cache: a central
// store of finished entries, so a worker can restore what another one wrote.
//
// The bytes are in the object store of the frontends, the index is a table of
// the shared database. Every frontend serves every call from those two, so an
// upload may take its ticket on one frontend and commit on another, and no
// frontend keeps state of its own. One frontend at a time sweeps.
//
// An entry holds a prompt in clear. A purge therefore wins every race: see
// Ticket, Commit and Purge.
package cluster

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"io"
	"path"
	"regexp"
	"time"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"github.com/mudler/LocalAI/core/services/workerctl"
	pc "github.com/mudler/LocalAI/pkg/promptcache"
)

// Prefix is where the entries are in the object store. The sweep deletes
// nothing outside it.
const Prefix = "prompt-cache/"

// The states of an entry.
const (
	// StatePending: a worker holds a ticket and may be uploading.
	StatePending = "pending"
	// StateReady: the object is complete. Only these are ever offered.
	StateReady = "ready"
	// StatePurged: the entry must go, and its object may still exist or still
	// arrive over a URL that was given out before.
	StatePurged = "purged"
)

// Entry is one row of the index.
type Entry struct {
	ID int64 `gorm:"primaryKey;autoIncrement"`
	// ObjectKey is the identity of the entry: one row holds it at a time.
	ObjectKey string `gorm:"size:255;not null;uniqueIndex"`
	// Object is where the bytes are. Each ticket has an object of its own, so
	// an upload that ends late cannot write over the one of another ticket.
	Object     string  `gorm:"size:300;not null;default:''"`
	Backend    string  `gorm:"size:128;not null"`
	Pin16      string  `gorm:"size:16;not null"`
	Model16    string  `gorm:"size:16;not null;index:idx_prompt_cache_cluster_lookup,priority:1"`
	Compat16   string  `gorm:"size:16;not null"`
	NSID       string  `gorm:"column:nsid;size:16;not null;index:idx_prompt_cache_cluster_lookup,priority:2"`
	Name       string  `gorm:"size:80;not null"`
	SizeBytes  int64   `gorm:"not null"`
	NTokens    int64   `gorm:"not null;default:0"`
	PrefillTPS float64 `gorm:"not null;default:0"`
	SHA256     string  `gorm:"column:sha256;size:64;not null"`
	OriginNode string  `gorm:"size:36;not null"`
	State      string  `gorm:"size:16;not null;index"`
	// Received is set when a frontend took the upload and checked its size and
	// sha256. An upload over a presigned URL never sets it: there the object
	// store checks both.
	Received bool `gorm:"not null;default:false"`
	// Uploading is set while a frontend takes the upload. A ticket has one
	// upload at a time, or many of them could fill the disk.
	Uploading bool      `gorm:"not null;default:false"`
	LastUse   time.Time `gorm:"not null;index:idx_prompt_cache_cluster_lookup,priority:3"`
	CreatedAt time.Time `gorm:"not null"`
}

// TableName names the index.
func (Entry) TableName() string { return "prompt_cache_cluster_entries" }

func (e Entry) key() pc.Key {
	return pc.Key{Backend: e.Backend, ModelDir: e.Pin16 + "-" + e.Model16, Name: e.Name}
}

// newObject gives e an object of its own. The name is random, because an id is
// known only after the insert.
func (e *Entry) newObject() { e.Object = e.ObjectKey + "." + rand.Text() }

var (
	backendRE  = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]{0,127}$`)
	modelDirRE = regexp.MustCompile(`^([0-9a-f]{16})-([0-9a-f]{16})$`)
	nameRE     = regexp.MustCompile(`^([0-9a-f]{16})-([0-9a-f]{16})-[0-9a-f]{32}\.cache$`)
	sha256RE   = regexp.MustCompile(`^[0-9a-f]{64}$`)
)

// objectKey is the object of a cache file. The keys mirror the layout on disk.
func objectKey(k pc.Key) string { return Prefix + path.Join(k.Backend, k.ModelDir, k.Name) }

// entryOf reads the identity of an entry from what a worker sent, and refuses
// every name that is not a finished file of the cache layout.
func entryOf(r workerctl.PromptCacheEntryRef) (Entry, error) {
	dir, name := modelDirRE.FindStringSubmatch(r.ModelDir), nameRE.FindStringSubmatch(r.Name)
	if !backendRE.MatchString(r.Backend) || dir == nil || name == nil {
		return Entry{}, fmt.Errorf("%w: the name is not one of the cache layout", ErrBadEntry)
	}
	return Entry{
		ObjectKey: objectKey(pc.Key{Backend: r.Backend, ModelDir: r.ModelDir, Name: r.Name}),
		Backend:   r.Backend, Pin16: dir[1], Model16: dir[2], Compat16: name[1], NSID: name[2], Name: r.Name,
		SizeBytes: r.Size, NTokens: r.NTokens, PrefillTPS: max(r.PrefillTPS, 0), SHA256: r.SHA256,
	}, nil
}

// siblings selects the ready entries that hold states of the same
// conversation space as e with fewer tokens: what a longer entry may replace.
func siblings(tx *gorm.DB, e Entry) *gorm.DB {
	return tx.Where("backend = ? AND pin16 = ? AND model16 = ? AND compat16 = ? AND nsid = ? AND state = ? AND n_tokens < ?",
		e.Backend, e.Pin16, e.Model16, e.Compat16, e.NSID, StateReady, e.NTokens)
}

// drop removes an entry: first from what is offered, then its object, then its
// row. A failure in between leaves the row purged, and the sweep tries again,
// so the object of an entry that must go is never forgotten. keepRow leaves
// the row for the sweep even on success.
func (s *Service) drop(ctx context.Context, e Entry, keepRow bool) error {
	db := s.DB.WithContext(ctx)
	if err := db.Model(&Entry{}).Where("id = ?", e.ID).Update("state", StatePurged).Error; err != nil {
		return err
	}
	if err := s.Objects.Delete(ctx, e.Object); err != nil {
		return err
	}
	if keepRow {
		return nil
	}
	return db.Where("id = ? AND state = ?", e.ID, StatePurged).Delete(&Entry{}).Error
}

// Candidates lists the entries of one namespace of one model, the last used
// first. It gives none while the cluster copy is off. The entries have no URL:
// no node may read them until Grant.
func (s *Service) Candidates(ctx context.Context, model16, nsid string, limit int) ([]workerctl.PromptCacheEntryRef, error) {
	if !s.enabled() || limit <= 0 {
		return nil, nil
	}
	if off := s.OffReason(ctx); off != "" {
		return nil, nil
	}
	now := s.now()
	q := s.DB.WithContext(ctx).Where("model16 = ? AND nsid = ? AND state = ?", model16, nsid, StateReady)
	// The sweep runs at intervals; an entry past its time to live is not
	// offered in between.
	if ttl := s.ttl(model16); ttl > 0 {
		q = q.Where("last_use > ?", dbTime(now.Add(-ttl)))
	}
	var rows []Entry
	if err := q.Order("last_use DESC, id DESC").Limit(limit).Find(&rows).Error; err != nil {
		return nil, fmt.Errorf("listing the cluster copies of a model: %w", err)
	}
	out := make([]workerctl.PromptCacheEntryRef, 0, len(rows))
	for _, e := range rows {
		k := e.key()
		ref := workerctl.PromptCacheEntryRef{
			Backend: k.Backend, ModelDir: k.ModelDir, Name: k.Name,
			Size: e.SizeBytes, NTokens: e.NTokens, SHA256: e.SHA256, PrefillTPS: e.PrefillTPS,
			AgeMs: max(now.Sub(e.LastUse).Milliseconds(), 0),
		}
		out = append(out, ref)
	}
	return out, nil
}

// touchPage bounds the keys of one query of Touch.
const touchPage = 500

// Touch moves the last use of the entries that a worker used forward. It never
// moves one back, so the reports of several workers, or the same report read
// by two frontends, leave the newest use.
//
// It moves only an entry that the node has: one it wrote, or one with a Grant.
// And it moves it no later than the last request of its user on the node. Else
// a worker could keep any entry past its time to live.
func (s *Service) Touch(ctx context.Context, nodeID string, refs []workerctl.PromptCacheEntryRef) error {
	if !s.enabled() {
		return nil
	}
	now := s.now()
	used := make(map[string]time.Time, len(refs))
	keys := make([]string, 0, len(refs))
	for _, r := range refs {
		e, err := entryOf(r)
		if err != nil {
			continue
		}
		if _, dup := used[e.ObjectKey]; !dup {
			keys = append(keys, e.ObjectKey)
		}
		if at := lastUse(now, r.AgeMs); at.After(used[e.ObjectKey]) {
			used[e.ObjectKey] = at
		}
	}
	if len(keys) == 0 {
		return nil
	}
	routes, err := s.lastRoutes(ctx, nodeID)
	if err != nil {
		return err
	}
	db := s.DB.WithContext(ctx)
	for len(keys) > 0 {
		page := keys[:min(len(keys), touchPage)]
		keys = keys[len(page):]
		var rows []Entry
		if err := db.Select("id", "object_key", "model16", "nsid", "last_use").Where("object_key IN ? AND state = ?", page, StateReady).
			Where("(origin_node = ? OR id IN (?))", nodeID, s.DB.Model(&Grant{}).Select("entry_id").Where("node_id = ?", nodeID)).Find(&rows).Error; err != nil {
			return fmt.Errorf("reading the last use of cluster copies: %w", err)
		}
		for _, e := range rows {
			route, ok := routes[[2]string{e.Model16, e.NSID}]
			if !ok {
				continue
			}
			// Two readings of one use differ by the travel time of the reports.
			if at := notAfter(used[e.ObjectKey], route); at.Sub(e.LastUse) > time.Second {
				if err := s.moveLastUse(ctx, e.ID, at); err != nil {
					return err
				}
			}
		}
	}
	return nil
}

func (s *Service) moveLastUse(ctx context.Context, id int64, at time.Time) error {
	err := s.DB.WithContext(ctx).Model(&Entry{}).Where("id = ? AND last_use < ?", id, dbTime(at)).Update("last_use", dbTime(at)).Error
	if err != nil {
		return fmt.Errorf("storing the last use of a cluster copy: %w", err)
	}
	return nil
}

// StoreUsage is what the central store holds.
type StoreUsage struct {
	// Kind is KindS3 or KindFrontend.
	Kind  string `json:"kind"`
	Files int    `json:"files"`
	Bytes int64  `json:"bytes"`
	// MaxBytes is the cap in force.
	MaxBytes int64 `json:"max_bytes"`
	// Namespaces is the use of each namespace id.
	Namespaces map[string]pc.Usage `json:"namespaces,omitempty"`
}

// Usage sums the finished entries.
func (s *Service) Usage(ctx context.Context) (StoreUsage, error) {
	u := StoreUsage{Kind: s.kind(), Namespaces: map[string]pc.Usage{}}
	var rows []struct {
		NSID  string `gorm:"column:nsid"`
		Files int
		Bytes int64
	}
	err := s.DB.WithContext(ctx).Model(&Entry{}).Where("state = ?", StateReady).
		Select("nsid, COUNT(*) AS files, SUM(size_bytes) AS bytes").Group("nsid").Scan(&rows).Error
	if err != nil {
		return u, fmt.Errorf("summing the cluster copies: %w", err)
	}
	for _, r := range rows {
		u.Files += r.Files
		u.Bytes += r.Bytes
		u.Namespaces[r.NSID] = pc.Usage{Files: r.Files, Bytes: r.Bytes}
	}
	u.MaxBytes = s.maxBytes(u.Bytes)
	return u, nil
}

// indexStore is the index as a promptcache.Store, so the one sweep of the disk
// tier also enforces the rules of the central store.
type indexStore struct {
	s *Service
	// errs are the failed deletions: the sweep skips them without a word.
	errs []error
}

var _ pc.Store = (*indexStore)(nil)

var errIndexOnly = errors.New("the index of the cluster copies holds no bytes")

// List implements promptcache.Store. It gives only the finished entries, for
// dropStale removes the others.
func (x *indexStore) List(ctx context.Context, nsid string) ([]pc.Entry, error) {
	q := x.s.DB.WithContext(ctx).Where("state = ?", StateReady)
	if nsid != "" {
		q = q.Where("nsid = ?", nsid)
	}
	var rows []Entry
	if err := q.Find(&rows).Error; err != nil {
		return nil, err
	}
	out := make([]pc.Entry, 0, len(rows))
	for _, e := range rows {
		out = append(out, pc.Entry{Key: e.key(), Model16: e.Model16, NSID: e.NSID, Size: e.SizeBytes, LastUse: e.LastUse})
	}
	return out, nil
}

// Stat implements promptcache.Store.
func (x *indexStore) Stat(ctx context.Context) (pc.Usage, error) {
	u, err := x.s.Usage(ctx)
	return pc.Usage{Files: u.Files, Bytes: u.Bytes, Namespaces: u.Namespaces}, err
}

// Meta implements promptcache.Store: the central store has no metadata files.
func (*indexStore) Meta(context.Context) ([]pc.Key, error) { return nil, nil }

// Get implements promptcache.Store.
func (x *indexStore) Get(context.Context, pc.Key) (io.ReadCloser, error) { return nil, errIndexOnly }

// Put implements promptcache.Store.
func (x *indexStore) Put(context.Context, pc.Key, io.Reader) error { return errIndexOnly }

// Delete implements promptcache.Store.
func (x *indexStore) Delete(ctx context.Context, k pc.Key) error {
	var e Entry
	err := x.s.DB.WithContext(ctx).Where("object_key = ? AND state = ?", objectKey(k), StateReady).Take(&e).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil
	}
	if err == nil {
		err = x.s.drop(ctx, e, false)
	}
	if err != nil {
		x.errs = append(x.errs, fmt.Errorf("deleting %s: %w", k.Name, err))
	}
	return err
}

// insertPending makes e the one row of its key. replaced is the row it takes
// the place of, or nil. It reports false when another ticket was faster.
//
// The replaced row gives up the key and stays, purged, until its object is gone.
func (s *Service) insertPending(ctx context.Context, e *Entry, replaced *Entry) (bool, error) {
	won := false
	err := s.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if replaced != nil {
			if err := tx.Model(&Entry{}).Where("id = ? AND state <> ?", replaced.ID, StateReady).
				Updates(map[string]any{"object_key": fmt.Sprintf("%s%d", replacedPrefix, replaced.ID), "state": StatePurged}).Error; err != nil {
				return err
			}
		}
		res := tx.Clauses(clause.OnConflict{DoNothing: true}).Create(e)
		won = res.RowsAffected == 1
		if res.Error == nil && !won {
			return errLost
		}
		return res.Error
	})
	if errors.Is(err, errLost) {
		return false, nil
	}
	return won, err
}

// replacedPrefix starts the key of a row that gave up the one of its entry.
const replacedPrefix = "replaced/"

// errLost undoes the replacement of a row whose key another ticket took.
var errLost = errors.New("another ticket was faster")

func lastUse(now time.Time, ageMs int64) time.Time {
	return now.Add(-time.Duration(max(ageMs, 0)) * time.Millisecond)
}

// dbTime is t as every row stores it. One zone and one precision make the
// comparisons of SQLite, which compares text, right too.
func dbTime(t time.Time) time.Time { return t.UTC().Truncate(time.Millisecond) }

func objectPath(node string, id int64) string {
	return fmt.Sprintf("/api/node/%s/prompt-cache/objects/%d", node, id)
}
