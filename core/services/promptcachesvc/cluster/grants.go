package cluster

import (
	"context"
	"errors"
	"fmt"
	"io"
	"time"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"github.com/mudler/LocalAI/core/services/workerctl"
)

// Grant allows one node to read one entry until it expires. An entry holds a
// prompt in clear and its id is easy to guess, so the credential of a node is
// not enough: a node reads only what a frontend asked it to pull. The grants
// are in the database because the node may fetch through another frontend.
//
// The row stays after it expired, as long as the entry: it is also the record
// that the node has the entry, which Touch asks for.
type Grant struct {
	EntryID   int64     `gorm:"primaryKey;autoIncrement:false"`
	NodeID    string    `gorm:"primaryKey;size:36"`
	ExpiresAt time.Time `gorm:"not null;index"`
}

// TableName names the table of the grants.
func (Grant) TableName() string { return "prompt_cache_cluster_grants" }

// Grant allows nodeID to read refs for URLTTL and returns them with the URL to
// read each from: a presigned one, or the path of the node on the frontends.
// Call it for the entries of a pull request, just before the request goes out.
// An entry that is gone, expired or purged since Candidates is left out.
func (s *Service) Grant(ctx context.Context, nodeID string, refs []workerctl.PromptCacheEntryRef) ([]workerctl.PromptCacheEntryRef, error) {
	if nodeID == "" {
		return nil, errors.New("a grant needs a node")
	}
	if !s.enabled() || len(refs) == 0 {
		return nil, nil
	}
	keys := make([]string, 0, len(refs))
	for _, r := range refs {
		if e, err := entryOf(r); err == nil {
			keys = append(keys, e.ObjectKey)
		}
	}
	var rows []Entry
	if err := s.DB.WithContext(ctx).Where("object_key IN ? AND state = ?", keys, StateReady).Find(&rows).Error; err != nil {
		return nil, fmt.Errorf("reading the entries to grant: %w", err)
	}
	byKey := make(map[string]Entry, len(rows))
	for _, e := range rows {
		if ok, err := s.readable(ctx, e); err != nil {
			return nil, err
		} else if ok {
			byKey[e.ObjectKey] = e
		}
	}
	presigner, presigned := s.presigner()
	expires := dbTime(s.now().Add(URLTTL))
	var out []workerctl.PromptCacheEntryRef
	var grants []Grant
	for _, r := range refs {
		named, err := entryOf(r)
		if err != nil {
			continue
		}
		e, ok := byKey[named.ObjectKey]
		// Another sha256 is another upload of the key since Candidates.
		if !ok || e.SHA256 != r.SHA256 {
			continue
		}
		delete(byKey, e.ObjectKey) // a key named twice is granted once
		if presigned {
			if r.URL, err = presigner.PresignGet(ctx, e.Object, URLTTL); err != nil {
				return nil, err
			}
		} else {
			r.URL = objectPath(nodeID, e.ID)
		}
		grants = append(grants, Grant{EntryID: e.ID, NodeID: nodeID, ExpiresAt: expires})
		out = append(out, r)
	}
	if len(grants) > 0 {
		if err := s.DB.WithContext(ctx).Clauses(clause.OnConflict{
			Columns:   []clause.Column{{Name: "entry_id"}, {Name: "node_id"}},
			DoUpdates: clause.AssignmentColumns([]string{"expires_at"}),
		}).Create(&grants).Error; err != nil {
			return nil, fmt.Errorf("storing the grants of a pull: %w", err)
		}
	}
	return out, nil
}

// holds records that the node has an entry that the store got from another one.
// It gives no right to read the one of the store.
func (s *Service) holds(ctx context.Context, nodeID string, id int64) error {
	err := s.DB.WithContext(ctx).Clauses(clause.OnConflict{DoNothing: true}).
		Create(&Grant{EntryID: id, NodeID: nodeID, ExpiresAt: dbTime(s.now())}).Error
	if err != nil {
		return fmt.Errorf("recording the holder of a cluster copy: %w", err)
	}
	return nil
}

// readable reports whether a ready entry may still be read: it is within its
// time to live, and no purge covers it. The purge log is asked because a purge
// writes it before it marks the rows.
func (s *Service) readable(ctx context.Context, e Entry) (bool, error) {
	if ttl := s.ttl(e.Model16); ttl > 0 && s.now().Sub(e.LastUse) > ttl {
		return false, nil
	}
	purged, err := s.purged(ctx, e)
	return !purged, err
}

// Open reads an entry for a node that holds a grant for it.
func (s *Service) Open(ctx context.Context, nodeID string, id int64) (io.ReadCloser, Entry, error) {
	if !s.enabled() {
		return nil, Entry{}, ErrOff
	}
	db := s.DB.WithContext(ctx)
	var granted int64
	if err := db.Model(&Grant{}).Where("entry_id = ? AND node_id = ? AND expires_at > ?", id, nodeID, dbTime(s.now())).Count(&granted).Error; err != nil {
		return nil, Entry{}, err
	}
	if granted == 0 {
		return nil, Entry{}, ErrNotFound
	}
	var e Entry
	err := db.Where("id = ? AND state = ?", id, StateReady).Take(&e).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, Entry{}, ErrNotFound
	}
	if err != nil {
		return nil, Entry{}, err
	}
	if ok, err := s.readable(ctx, e); err != nil {
		return nil, Entry{}, err
	} else if !ok {
		return nil, Entry{}, ErrNotFound
	}
	r, err := s.Objects.Get(ctx, e.Object)
	return r, e, err
}
