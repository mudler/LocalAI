package cluster

import (
	"context"
	"fmt"
	"io"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"
	"gorm.io/gorm/clause"

	"github.com/mudler/LocalAI/core/services/advisorylock"
	"github.com/mudler/xlog"
)

// Why the cluster copy cannot run.
const (
	// OffDiskCache: the disk prompt cache itself is off.
	OffDiskCache = "disk_cache_off"
	// OffNoCommonStore: the frontends do not all use one object store, or one
	// of them has not said yet which it uses.
	OffNoCommonStore = "no_common_store"
)

// markerKey is the object whose content names the store. Two frontends that
// read the same name use the same store: one S3 bucket, or one data path.
const markerKey = Prefix + ".store-id"

// storeCheckRetention keeps the check of a frontend that is gone.
const storeCheckRetention = 24 * time.Hour

// StoreCheck is the store that one frontend saw.
type StoreCheck struct {
	InstanceID string    `gorm:"primaryKey;size:36"`
	StoreID    string    `gorm:"size:64;not null"`
	CheckedAt  time.Time `gorm:"not null;index"`
}

// TableName names the table of the store checks.
func (StoreCheck) TableName() string { return "prompt_cache_store_checks" }

// CheckStore records which store this frontend uses. Every frontend calls it at
// start and then with each sweep; until all of them have, OffReason is
// OffNoCommonStore.
func (s *Service) CheckStore(ctx context.Context) error {
	id, err := s.storeID(ctx)
	if err != nil {
		return fmt.Errorf("reading the id of the central prompt cache store: %w", err)
	}
	now := s.now()
	db := s.DB.WithContext(ctx)
	if err := db.Clauses(clause.OnConflict{
		Columns:   []clause.Column{{Name: "instance_id"}},
		DoUpdates: clause.AssignmentColumns([]string{"store_id", "checked_at"}),
	}).Create(&StoreCheck{InstanceID: s.InstanceID, StoreID: id, CheckedAt: dbTime(now)}).Error; err != nil {
		return fmt.Errorf("storing the check of the central prompt cache store: %w", err)
	}
	return db.Where("checked_at < ?", dbTime(now.Add(-storeCheckRetention))).Delete(&StoreCheck{}).Error
}

// storeID reads the marker, and writes it into a store that has none. The lock
// keeps two frontends that start together from writing two.
func (s *Service) storeID(ctx context.Context) (string, error) {
	var id string
	err := advisorylock.WithLockCtx(ctx, s.DB, advisorylock.KeyFromString("prompt-cache-store-id"), func() error {
		ok, err := s.Objects.Exists(ctx, markerKey)
		if err != nil {
			return err
		}
		if !ok {
			id = uuid.NewString()
			return s.Objects.Put(ctx, markerKey, strings.NewReader(id))
		}
		r, err := s.Objects.Get(ctx, markerKey)
		if err != nil {
			return err
		}
		defer func() { _ = r.Close() }()
		b, err := io.ReadAll(io.LimitReader(r, 64))
		id = strings.TrimSpace(string(b))
		if err == nil && id == "" {
			err = fmt.Errorf("%s is empty", markerKey)
		}
		return err
	})
	return id, err
}

// OffReason says why the cluster copy cannot run, or "" when it can. It does
// not look at the switch itself, so the switch can ask before it turns on.
func (s *Service) OffReason(ctx context.Context) string {
	if s.Settings().DiskDisabled {
		return OffDiskCache
	}
	if !s.CommonStore(ctx) {
		return OffNoCommonStore
	}
	return ""
}

// CommonStore reports whether all live frontends recorded the same store.
func (s *Service) CommonStore(ctx context.Context) bool {
	common, err := s.commonStore(ctx)
	if err != nil {
		xlog.Warn("Could not check that the frontends share one object store", "error", err)
	}
	return common
}

func (s *Service) commonStore(ctx context.Context) (bool, error) {
	ids := []string{s.InstanceID}
	if s.Live != nil {
		live, err := s.Live(ctx)
		if err != nil {
			return false, err
		}
		for _, id := range live {
			if !slices.Contains(ids, id) {
				ids = append(ids, id)
			}
		}
	}
	var checks []StoreCheck
	if err := s.DB.WithContext(ctx).Where("instance_id IN ?", ids).Find(&checks).Error; err != nil {
		return false, err
	}
	if len(checks) != len(ids) {
		return false, nil
	}
	for _, c := range checks {
		if c.StoreID != checks[0].StoreID {
			return false, nil
		}
	}
	return true, nil
}
