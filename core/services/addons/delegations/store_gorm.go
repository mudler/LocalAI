// SPDX-License-Identifier: MIT
package delegations

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/mudler/LocalAI/core/services/advisorylock"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// GormStore keeps the records in the account database, which every frontend
// and the add-on owner of a deployment share.
type GormStore struct{ db *gorm.DB }

func NewGormStore(db *gorm.DB) (*GormStore, error) {
	if err := advisorylock.WithLockCtx(context.Background(), db, advisorylock.KeySchemaMigrate, func() error {
		return db.AutoMigrate(&Delegation{}, &Action{}, &Conversation{}, &PlaceDelivery{})
	}); err != nil {
		return nil, fmt.Errorf("migrating add-on delegation tables: %w", err)
	}
	return &GormStore{db: db}, nil
}

func first[T any](q *gorm.DB) (T, bool, error) {
	var v T
	err := q.Take(&v).Error
	switch {
	case errors.Is(err, gorm.ErrRecordNotFound):
		return v, false, nil
	case err != nil:
		return v, false, fmt.Errorf("%w: %w", ErrUnavailable, err)
	}
	return v, true, nil
}

func (s *GormStore) Get(ctx context.Context, userID, addonID string) (Delegation, bool, error) {
	return first[Delegation](s.db.WithContext(ctx).Where("user_id = ? AND addon_id = ?", userID, addonID))
}

func (s *GormStore) ByID(ctx context.Context, id string) (Delegation, bool, error) {
	return first[Delegation](s.db.WithContext(ctx).Where("id = ?", id))
}

func (s *GormStore) Put(ctx context.Context, userID, addonID, binding, model string, now time.Time) (Delegation, error) {
	var out Delegation
	err := s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		d, ok, err := first[Delegation](locked(tx).Where("user_id = ? AND addon_id = ?", userID, addonID))
		if err != nil {
			return err
		}
		if !ok {
			d = Delegation{ID: NewID(), UserID: userID, AddonID: addonID}
		}
		d.touch(stamp(now))
		d.Binding, d.Model = binding, model
		if err := tx.Save(&d).Error; err != nil {
			return fmt.Errorf("%w: %w", ErrUnavailable, err)
		}
		out = d
		return nil
	})
	return out, err
}

func (s *GormStore) SetAgent(ctx context.Context, userID, addonID, agent string, choice AgentChoice, now time.Time) (Delegation, error) {
	return s.SetAgents(ctx, userID, addonID, []DelegatedAgent{{Agent: agent, Tools: choice.Tools, Acts: choice.Acts}}, now)
}

func (s *GormStore) SetAgents(ctx context.Context, userID, addonID string, agents []DelegatedAgent, now time.Time, opts ...SetOption) (Delegation, error) {
	var out Delegation
	err := s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		d, ok, err := first[Delegation](locked(tx).Where("user_id = ? AND addon_id = ?", userID, addonID))
		if err != nil {
			return err
		}
		if !ok {
			d = Delegation{ID: NewID(), UserID: userID, AddonID: addonID}
		}
		d.choose(agents, stamp(now), opts)
		if err := tx.Save(&d).Error; err != nil {
			return fmt.Errorf("%w: %w", ErrUnavailable, err)
		}
		out = d
		return nil
	})
	return out, err
}

// locked holds the row until the transaction ends, so that two writes of one
// delegation do not undo each other: a removed place must not come back.
// SQLite has one writer and ignores it.
func locked(tx *gorm.DB) *gorm.DB { return tx.Clauses(clause.Locking{Strength: "UPDATE"}) }

func (s *GormStore) ChangePlaces(ctx context.Context, userID, addonID string, now time.Time, change func([]Connection) ([]Connection, error)) (Delegation, error) {
	out, created, err := s.changePlaces(ctx, userID, addonID, now, change)
	if err != nil && created {
		// No row could be locked, so another write may have made it first.
		// It can be locked now.
		out, _, err = s.changePlaces(ctx, userID, addonID, now, change)
	}
	return out, err
}

// changePlaces is one try of ChangePlaces. created says that it failed to
// write a row that it did not find.
func (s *GormStore) changePlaces(ctx context.Context, userID, addonID string, now time.Time, change func([]Connection) ([]Connection, error)) (out Delegation, created bool, err error) {
	err = s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		d, ok, err := first[Delegation](locked(tx).Where("user_id = ? AND addon_id = ?", userID, addonID))
		if err != nil {
			return err
		}
		if !ok {
			d = Delegation{ID: NewID(), UserID: userID, AddonID: addonID}
		}
		if err := d.changePlaces(stamp(now), change); err != nil {
			return err
		}
		if !ok && len(d.Places()) == 0 {
			return nil
		}
		if err := tx.Save(&d).Error; err != nil {
			created = !ok
			return fmt.Errorf("%w: %w", ErrUnavailable, err)
		}
		if err := settleDeliveries(tx, d); err != nil {
			return fmt.Errorf("%w: %w", ErrUnavailable, err)
		}
		out = d
		return nil
	})
	return out, created, err
}

// settleDeliveries rewrites the delivery rows of d, whose places changed.
func settleDeliveries(tx *gorm.DB, d Delegation) error {
	mine := func() *gorm.DB { return tx.Where("user_id = ? AND addon_id = ?", d.UserID, d.AddonID) }
	var rows []PlaceDelivery
	if err := mine().Find(&rows).Error; err != nil || len(rows) == 0 {
		return err
	}
	if err := mine().Delete(&PlaceDelivery{}).Error; err != nil {
		return err
	}
	if kept := d.settleDeliveries(rows); len(kept) > 0 {
		return tx.Create(&kept).Error
	}
	return nil
}

func (s *GormStore) RemoveChannel(ctx context.Context, userID, addonID, binding, channel string, now time.Time) error {
	return s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		d, ok, err := first[Delegation](locked(tx).Where("user_id = ? AND addon_id = ?", userID, addonID))
		if err != nil || !ok || !d.removeChannel(stamp(now), binding, channel) {
			return err
		}
		if err := tx.Save(&d).Error; err != nil {
			return fmt.Errorf("%w: %w", ErrUnavailable, err)
		}
		return nil
	})
}

func (s *GormStore) Delete(ctx context.Context, userID, addonID string) error {
	err := s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		for _, m := range []any{&Delegation{}, &Conversation{}, &PlaceDelivery{}} {
			if err := tx.Where("user_id = ? AND addon_id = ?", userID, addonID).Delete(m).Error; err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return fmt.Errorf("%w: %w", ErrUnavailable, err)
	}
	return nil
}

func (s *GormStore) Conversation(ctx context.Context, d Delegation, chatID string, now time.Time) (Conversation, error) {
	db := s.db.WithContext(ctx)
	c := newConversation(d, chatID, now)
	// Two uses at once: the unique index keeps one, and both read it.
	if err := db.Clauses(clause.OnConflict{DoNothing: true}).Create(&c).Error; err != nil {
		return Conversation{}, fmt.Errorf("%w: %w", ErrUnavailable, err)
	}
	out, ok, err := first[Conversation](db.Where("delegation = ? AND chat_id = ?", d.ID, chatID))
	if err == nil && !ok {
		err = ErrUnavailable
	}
	return out, err
}

func (s *GormStore) ConversationByHandle(ctx context.Context, handle string) (Conversation, bool, error) {
	return first[Conversation](s.db.WithContext(ctx).Where("handle = ?", handle))
}

func (s *GormStore) DeleteConversation(ctx context.Context, handle string) error {
	if err := s.db.WithContext(ctx).Where("handle = ?", handle).Delete(&Conversation{}).Error; err != nil {
		return fmt.Errorf("%w: %w", ErrUnavailable, err)
	}
	return nil
}

func (s *GormStore) DeleteConversations(ctx context.Context, delegationID string) error {
	if err := s.db.WithContext(ctx).Where("delegation = ?", delegationID).Delete(&Conversation{}).Error; err != nil {
		return fmt.Errorf("%w: %w", ErrUnavailable, err)
	}
	return nil
}

func (s *GormStore) AddActions(ctx context.Context, actions []Action) error {
	if len(actions) == 0 {
		return nil
	}
	if err := s.db.WithContext(ctx).Create(&actions).Error; err != nil {
		return fmt.Errorf("%w: %w", ErrUnavailable, err)
	}
	return nil
}

func (s *GormStore) ActionByToken(ctx context.Context, token string) (Action, bool, error) {
	return first[Action](s.db.WithContext(ctx).Where("token = ?", token))
}

func (s *GormStore) LatestByWord(ctx context.Context, binding, chat, word string, now time.Time) (Action, bool, error) {
	return first[Action](s.db.WithContext(ctx).
		Where("binding = ? AND chat = ? AND word = ? AND consumed_at IS NULL AND expires_at > ?", binding, chat, word, now.UTC()).
		Order("created_at DESC"))
}

func (s *GormStore) Consume(ctx context.Context, token string, who Sender, via string, now time.Time) (bool, error) {
	won := false
	err := s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		a, ok, err := first[Action](tx.Where("token = ?", token))
		if err != nil || !ok {
			return err
		}
		at := now.UTC()
		// One conditional update decides the race between two taps, also on
		// two frontends.
		res := tx.Model(&Action{}).Where("notification = ? AND consumed_at IS NULL AND expires_at > ?", a.Notification, at).Update("consumed_at", at)
		if res.Error != nil {
			return fmt.Errorf("%w: %w", ErrUnavailable, res.Error)
		}
		if res.RowsAffected == 0 {
			return nil
		}
		if err := tx.Model(&Action{}).Where("token = ?", token).Updates(map[string]any{
			"via": via, "sender_id": who.ID, "sender_name": who.Name, "sender_username": who.Username, "sender_owner": who.Owner,
		}).Error; err != nil {
			return fmt.Errorf("%w: %w", ErrUnavailable, err)
		}
		won = true
		return nil
	})
	return won, err
}

func (s *GormStore) Pending(ctx context.Context, addonID string, limit int) ([]Action, error) {
	var rows []Action
	if err := s.db.WithContext(ctx).Where("addon_id = ? AND via <> '' AND delivered_at IS NULL", addonID).
		Order("consumed_at ASC").Limit(limit).Find(&rows).Error; err != nil {
		return nil, fmt.Errorf("%w: %w", ErrUnavailable, err)
	}
	return rows, nil
}

func (s *GormStore) Ack(ctx context.Context, addonID string, notifications []string, now time.Time) error {
	if len(notifications) == 0 {
		return nil
	}
	// One statement: the answers are marked together or not at all.
	if err := s.db.WithContext(ctx).Model(&Action{}).
		Where("addon_id = ? AND notification IN ? AND via <> '' AND delivered_at IS NULL", addonID, notifications).
		Update("delivered_at", now.UTC()).Error; err != nil {
		return fmt.Errorf("%w: %w", ErrUnavailable, err)
	}
	return nil
}

func (s *GormStore) DeleteNotification(ctx context.Context, notification string) error {
	if err := s.db.WithContext(ctx).Where("notification = ?", notification).Delete(&Action{}).Error; err != nil {
		return fmt.Errorf("%w: %w", ErrUnavailable, err)
	}
	return nil
}

func (s *GormStore) DeleteNotificationOn(ctx context.Context, notification, binding string) error {
	if err := s.db.WithContext(ctx).Where("notification = ? AND binding = ?", notification, binding).Delete(&Action{}).Error; err != nil {
		return fmt.Errorf("%w: %w", ErrUnavailable, err)
	}
	return nil
}

func (s *GormStore) Addons(ctx context.Context) ([]string, error) {
	var a, b []string
	db := s.db.WithContext(ctx)
	if err := db.Model(&Delegation{}).Distinct().Pluck("addon_id", &a).Error; err != nil {
		return nil, fmt.Errorf("%w: %w", ErrUnavailable, err)
	}
	if err := db.Model(&Action{}).Distinct().Pluck("addon_id", &b).Error; err != nil {
		return nil, fmt.Errorf("%w: %w", ErrUnavailable, err)
	}
	return uniq(append(a, b...)), nil
}

func (s *GormStore) DeleteAddon(ctx context.Context, addonID string) error {
	err := s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := tx.Where("addon_id = ?", addonID).Delete(&Delegation{}).Error; err != nil {
			return err
		}
		if err := tx.Where("addon_id = ?", addonID).Delete(&Conversation{}).Error; err != nil {
			return err
		}
		if err := tx.Where("addon_id = ?", addonID).Delete(&PlaceDelivery{}).Error; err != nil {
			return err
		}
		return tx.Where("addon_id = ?", addonID).Delete(&Action{}).Error
	})
	if err != nil {
		return fmt.Errorf("%w: %w", ErrUnavailable, err)
	}
	return nil
}

func (s *GormStore) Sweep(ctx context.Context, now time.Time) error {
	cut, unread := now.UTC().Add(-sweepAfter), now.UTC().Add(-unreadAfter)
	if err := s.db.WithContext(ctx).Where(
		"(via = '' AND expires_at < ?) OR (delivered_at IS NOT NULL AND delivered_at < ?) OR (via <> '' AND consumed_at < ?)",
		cut, cut, unread).Delete(&Action{}).Error; err != nil {
		return fmt.Errorf("%w: %w", ErrUnavailable, err)
	}
	return nil
}
