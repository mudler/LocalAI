// SPDX-License-Identifier: MIT
package reminders

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/mudler/LocalAI/core/services/advisorylock"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// GormStore keeps the records in the account database, which every frontend
// and the add-on owner of a deployment share.
type GormStore struct{ db *gorm.DB }

var _ Store = (*GormStore)(nil)

// ThingRow is a thing in the database. The columns are what the store selects
// by; the rest is in Data.
type ThingRow struct {
	Addon    string `gorm:"primaryKey;size:64"`
	Resource string `gorm:"primaryKey;size:64"`
	ThingKey string `gorm:"primaryKey;size:255"`
	Data     Thing  `gorm:"serializer:json;type:text"`
}

func (ThingRow) TableName() string { return "addon_reminder_things" }

// SettingRow is a setting in the database.
type SettingRow struct {
	UserID   string `gorm:"primaryKey;size:255"`
	Addon    string `gorm:"primaryKey;size:64;index:idx_addon_reminder_setting_resource"`
	Resource string `gorm:"primaryKey;size:64;index:idx_addon_reminder_setting_resource"`
	Saved    bool
	Data     Setting `gorm:"serializer:json;type:text"`
}

func (SettingRow) TableName() string { return "addon_reminder_settings" }

// MarkRow is a mark in the database. The unique index decides which of two
// claims wins. Times are Unix microseconds, so that equal instants are equal
// in the index; Again and ToldAt are 0 when they are not set.
type MarkRow struct {
	Token    string `gorm:"primaryKey;size:40"`
	Addon    string `gorm:"size:64;uniqueIndex:idx_addon_reminder_mark,priority:1"`
	Resource string `gorm:"size:64;uniqueIndex:idx_addon_reminder_mark,priority:2"`
	ThingKey string `gorm:"size:255;uniqueIndex:idx_addon_reminder_mark,priority:3"`
	UserID   string `gorm:"size:255;uniqueIndex:idx_addon_reminder_mark,priority:4;index"`
	Kind     string `gorm:"size:16;uniqueIndex:idx_addon_reminder_mark,priority:5"`
	Due      int64  `gorm:"uniqueIndex:idx_addon_reminder_mark,priority:6"`
	Again    int64
	// Added to an existing table, so a row from before has neither.
	Told   []string `gorm:"serializer:json;type:text"`
	ToldAt int64    `gorm:"not null;default:0"`
}

func (MarkRow) TableName() string { return "addon_reminder_marks" }

func micros(t time.Time) int64 {
	if t.IsZero() {
		return 0
	}
	return t.UnixMicro()
}

func markRow(m Mark) MarkRow {
	return MarkRow{Token: m.Token, Addon: m.Addon, Resource: m.Resource, ThingKey: m.Key, UserID: m.User,
		Kind: string(m.Kind), Due: m.Due.UnixMicro(), Again: micros(m.Again),
		Told: m.Told, ToldAt: micros(m.ToldAt)}
}

func (r MarkRow) mark() Mark {
	m := Mark{Token: r.Token, ThingID: ThingID{Addon: r.Addon, Resource: r.Resource, Key: r.ThingKey},
		User: r.UserID, Kind: MarkKind(r.Kind), Due: time.UnixMicro(r.Due).UTC()}
	if r.Again != 0 {
		m.Again = time.UnixMicro(r.Again).UTC()
	}
	m.Told = r.Told
	if r.ToldAt != 0 {
		m.ToldAt = time.UnixMicro(r.ToldAt).UTC()
	}
	return m
}

func marksOf(rows []MarkRow) []Mark {
	var out []Mark
	for _, r := range rows {
		out = append(out, r.mark())
	}
	return out
}

func NewGormStore(db *gorm.DB) (*GormStore, error) {
	if err := advisorylock.WithLockCtx(context.Background(), db, advisorylock.KeySchemaMigrate, func() error {
		return db.AutoMigrate(&ThingRow{}, &SettingRow{}, &MarkRow{})
	}); err != nil {
		return nil, fmt.Errorf("migrating add-on reminder tables: %w", err)
	}
	return &GormStore{db: db}, nil
}

func unavailable(err error) error {
	if err == nil {
		return nil
	}
	return fmt.Errorf("%w: %w", ErrUnavailable, err)
}

func first[T any](q *gorm.DB) (T, bool, error) {
	var v T
	err := q.Take(&v).Error
	switch {
	case errors.Is(err, gorm.ErrRecordNotFound):
		return v, false, nil
	case err != nil:
		return v, false, unavailable(err)
	}
	return v, true, nil
}

const (
	whereThing    = "addon = ? AND resource = ? AND thing_key = ?"
	whereResource = "addon = ? AND resource = ?"
	whereOwn      = "user_id = ? AND addon = ? AND resource = ?"
)

// remove deletes, in one transaction, the rows of each model that match.
func (s *GormStore) remove(ctx context.Context, models []any, where string, args ...any) error {
	return unavailable(s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		for _, m := range models {
			if err := tx.Where(where, args...).Delete(m).Error; err != nil {
				return err
			}
		}
		return nil
	}))
}

func (s *GormStore) PutThing(ctx context.Context, t Thing, now time.Time) (bool, error) {
	moved := false
	err := s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		row, ok, err := first[ThingRow](tx.Where(whereThing, t.Addon, t.Resource, t.Key))
		if err != nil {
			return err
		}
		var old *Thing
		if ok {
			old = &row.Data
		}
		next, m := t.replacing(old, now)
		moved = m
		if old != nil {
			var marks []MarkRow
			if err := tx.Where(whereThing, t.Addon, t.Resource, t.Key).Find(&marks).Error; err != nil {
				return err
			}
			var stale []string
			mine := marksOf(marks)
			for _, r := range marks {
				if next.outdated(*old, r.mark()) {
					stale = append(stale, r.Token)
				}
			}
			if len(stale) > 0 {
				if err := tx.Where("token IN ?", stale).Delete(&MarkRow{}).Error; err != nil {
					return err
				}
			}
			for _, p := range next.past(*old, mine, now) {
				row := markRow(p)
				if err := tx.Create(&row).Error; err != nil {
					return err
				}
			}
		}
		return tx.Clauses(clause.OnConflict{UpdateAll: true}).
			Create(&ThingRow{Addon: t.Addon, Resource: t.Resource, ThingKey: t.Key, Data: next}).Error
	})
	if err != nil {
		return false, unavailable(err)
	}
	return moved, nil
}

func (s *GormStore) DeleteThing(ctx context.Context, id ThingID) ([]Mark, bool, error) {
	var marks []MarkRow
	found := false
	err := s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		res := tx.Where(whereThing, id.Addon, id.Resource, id.Key).Delete(&ThingRow{})
		if res.Error != nil {
			return res.Error
		}
		found = res.RowsAffected > 0
		// Returning gives exactly the rows that went, also one claimed by
		// another process a moment ago.
		return tx.Clauses(clause.Returning{}).Where(whereThing, id.Addon, id.Resource, id.Key).Delete(&marks).Error
	})
	if err != nil {
		return nil, false, unavailable(err)
	}
	return marksOf(marks), found, nil
}

func (s *GormStore) ExpireThing(ctx context.Context, id ThingID) error {
	return s.remove(ctx, []any{&ThingRow{}}, whereThing, id.Addon, id.Resource, id.Key)
}

func (s *GormStore) Things(ctx context.Context, addon, resource string) ([]Thing, error) {
	var rows []ThingRow
	if err := s.db.WithContext(ctx).Where(whereResource, addon, resource).Find(&rows).Error; err != nil {
		return nil, unavailable(err)
	}
	var out []Thing
	for _, r := range rows {
		out = append(out, r.Data)
	}
	return out, nil
}

func (s *GormStore) Thing(ctx context.Context, id ThingID) (Thing, bool, error) {
	row, ok, err := first[ThingRow](s.db.WithContext(ctx).Where(whereThing, id.Addon, id.Resource, id.Key))
	return row.Data, ok, err
}

func (s *GormStore) ThingMarks(ctx context.Context, id ThingID) ([]Mark, error) {
	var rows []MarkRow
	if err := s.db.WithContext(ctx).Where(whereThing, id.Addon, id.Resource, id.Key).Find(&rows).Error; err != nil {
		return nil, unavailable(err)
	}
	return marksOf(rows), nil
}

func (s *GormStore) Count(ctx context.Context, addon, resource string) (int, int, error) {
	var inResource, inAddon int64
	db := s.db.WithContext(ctx)
	if err := db.Model(&ThingRow{}).Where(whereResource, addon, resource).Count(&inResource).Error; err != nil {
		return 0, 0, unavailable(err)
	}
	if err := db.Model(&ThingRow{}).Where("addon = ?", addon).Count(&inAddon).Error; err != nil {
		return 0, 0, unavailable(err)
	}
	return int(inResource), int(inAddon), nil
}

func (s *GormStore) PutSetting(ctx context.Context, v Setting) error {
	row := SettingRow{UserID: v.User, Addon: v.Addon, Resource: v.Resource, Saved: v.Saved, Data: v.clean()}
	return unavailable(s.db.WithContext(ctx).Clauses(clause.OnConflict{UpdateAll: true}).Create(&row).Error)
}

func (s *GormStore) Setting(ctx context.Context, user, addon, resource string) (Setting, bool, error) {
	row, ok, err := first[SettingRow](s.db.WithContext(ctx).Where(whereOwn, user, addon, resource))
	return row.Data, ok, err
}

func (s *GormStore) Settings(ctx context.Context) ([]Setting, error) {
	var rows []SettingRow
	if err := s.db.WithContext(ctx).Find(&rows).Error; err != nil {
		return nil, unavailable(err)
	}
	var out []Setting
	for _, r := range rows {
		out = append(out, r.Data)
	}
	return out, nil
}

func (s *GormStore) DeleteSetting(ctx context.Context, user, addon, resource string) error {
	return s.remove(ctx, []any{&SettingRow{}, &MarkRow{}}, whereOwn, user, addon, resource)
}

func (s *GormStore) Claim(ctx context.Context, m Mark) (bool, error) {
	m = m.clean()
	row := markRow(m)
	// One insert decides the race between two claims, also on two processes.
	res := s.db.WithContext(ctx).Clauses(clause.OnConflict{DoNothing: true}).Create(&row)
	if res.Error != nil {
		return false, unavailable(res.Error)
	}
	return res.RowsAffected == 1, nil
}

func (s *GormStore) Marks(ctx context.Context, user, addon, resource string) ([]Mark, error) {
	var rows []MarkRow
	if err := s.db.WithContext(ctx).Where(whereOwn, user, addon, resource).Find(&rows).Error; err != nil {
		return nil, unavailable(err)
	}
	return marksOf(rows), nil
}

func (s *GormStore) AllMarks(ctx context.Context) ([]Mark, error) {
	var rows []MarkRow
	if err := s.db.WithContext(ctx).Find(&rows).Error; err != nil {
		return nil, unavailable(err)
	}
	return marksOf(rows), nil
}

func (s *GormStore) MarkByToken(ctx context.Context, token string) (Mark, bool, error) {
	row, ok, err := first[MarkRow](s.db.WithContext(ctx).Where("token = ?", token))
	if !ok {
		return Mark{}, false, err
	}
	return row.mark(), true, nil
}

func (s *GormStore) SetAgain(ctx context.Context, token string, at time.Time) error {
	return unavailable(s.db.WithContext(ctx).Model(&MarkRow{}).Where("token = ?", token).Update("again", micros(stamp(at))).Error)
}

func (s *GormStore) SetTold(ctx context.Context, token string, chats []string, at time.Time) error {
	// A struct, so that the list goes through its serializer.
	return unavailable(s.db.WithContext(ctx).Model(&MarkRow{}).Where("token = ?", token).Select("Told", "ToldAt").
		Updates(&MarkRow{Told: chats, ToldAt: micros(stamp(at))}).Error)
}

func (s *GormStore) DeleteResource(ctx context.Context, addon, resource string) error {
	return s.remove(ctx, []any{&ThingRow{}, &SettingRow{}, &MarkRow{}}, whereResource, addon, resource)
}

func (s *GormStore) DeleteAddon(ctx context.Context, addonID string) error {
	return s.remove(ctx, []any{&ThingRow{}, &SettingRow{}, &MarkRow{}}, "addon = ?", addonID)
}

func (s *GormStore) DeleteUser(ctx context.Context, user string) error {
	return s.remove(ctx, []any{&SettingRow{}, &MarkRow{}}, "user_id = ?", user)
}

func (s *GormStore) DeleteMarks(ctx context.Context, tokens ...string) error {
	if len(tokens) == 0 {
		return nil
	}
	return unavailable(s.db.WithContext(ctx).Where("token IN ?", tokens).Delete(&MarkRow{}).Error)
}

func (s *GormStore) Resources(ctx context.Context) ([]ResourceRef, error) {
	var out []ResourceRef
	for _, m := range []any{&ThingRow{}, &SettingRow{}, &MarkRow{}} {
		var found []ResourceRef
		if err := s.db.WithContext(ctx).Model(m).Distinct("addon", "resource").Scan(&found).Error; err != nil {
			return nil, unavailable(err)
		}
		for _, ref := range found {
			if !slices.Contains(out, ref) {
				out = append(out, ref)
			}
		}
	}
	return out, nil
}

func (s *GormStore) ResourceSettings(ctx context.Context, addon, resource string) ([]Setting, error) {
	var rows []SettingRow
	if err := s.db.WithContext(ctx).Where(whereResource, addon, resource).Find(&rows).Error; err != nil {
		return nil, unavailable(err)
	}
	var out []Setting
	for _, r := range rows {
		out = append(out, r.Data)
	}
	return out, nil
}

func (s *GormStore) ResourceMarks(ctx context.Context, addon, resource string) ([]Mark, error) {
	var rows []MarkRow
	if err := s.db.WithContext(ctx).Where(whereResource, addon, resource).Find(&rows).Error; err != nil {
		return nil, unavailable(err)
	}
	return marksOf(rows), nil
}

func (s *GormStore) Addons(ctx context.Context) ([]string, error) {
	var ids []string
	for _, m := range []any{&ThingRow{}, &SettingRow{}, &MarkRow{}} {
		var found []string
		if err := s.db.WithContext(ctx).Model(m).Distinct().Pluck("addon", &found).Error; err != nil {
			return nil, unavailable(err)
		}
		ids = append(ids, found...)
	}
	slices.Sort(ids)
	return slices.Compact(ids), nil
}
