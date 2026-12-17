// SPDX-License-Identifier: MIT
package delegations

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"time"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// MaxDeliveryError bounds the words kept of a failed delivery, in characters.
const MaxDeliveryError = 300

// Delivery is how the last message to a place went. It holds no text of the
// message.
type Delivery struct {
	At time.Time `json:"at"`
	OK bool      `json:"ok"`
	// Reason is a short code of a failure, and Error what the platform or the
	// host said of it.
	Reason string `json:"reason,omitempty"`
	Error  string `json:"error,omitempty"`
}

// PlaceDelivery is the stored Delivery of one place. There is one row at most
// for a place that is granted now, so MaxGrantedPlaces bounds the rows of one
// person for one add-on.
type PlaceDelivery struct {
	UserID        string `gorm:"primaryKey;size:64" json:"userId"`
	AddonID       string `gorm:"primaryKey;size:64" json:"addonId"`
	DestinationID string `gorm:"primaryKey;size:32" json:"destinationId"`
	At            time.Time
	OK            bool
	Reason        string `gorm:"size:64"`
	Error         string `gorm:"size:300"`
}

func (PlaceDelivery) TableName() string { return "addon_place_deliveries" }

func (p PlaceDelivery) delivery() Delivery {
	return Delivery{At: p.At, OK: p.OK, Reason: p.Reason, Error: p.Error}
}

func deliveryRow(userID, addonID, destinationID string, v Delivery) PlaceDelivery {
	cut := func(s string, n int) string {
		if r := []rune(s); len(r) > n {
			return string(r[:n])
		}
		return s
	}
	return PlaceDelivery{UserID: userID, AddonID: addonID, DestinationID: destinationID,
		At: stamp(v.At), OK: v.OK, Reason: cut(v.Reason, 64), Error: cut(v.Error, MaxDeliveryError)}
}

// destinations are the destination IDs of the places granted now.
func (d Delegation) destinations() []string {
	var out []string
	for _, c := range d.Places() {
		for _, p := range c.Places {
			_, id := d.PlaceSelectors(c.Binding, p)
			out = append(out, id)
		}
	}
	return out
}

func (s *FileStore) RecordDelivery(_ context.Context, userID, addonID, destinationID string, v Delivery) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.change(func(st *fileState) (bool, error) {
		if !slices.ContainsFunc(st.Delegations, func(d Delegation) bool {
			return d.UserID == userID && d.AddonID == addonID && slices.Contains(d.destinations(), destinationID)
		}) {
			return false, nil
		}
		row := deliveryRow(userID, addonID, destinationID, v)
		if i := slices.IndexFunc(st.Deliveries, func(p PlaceDelivery) bool {
			return p.UserID == userID && p.AddonID == addonID && p.DestinationID == destinationID
		}); i >= 0 {
			st.Deliveries[i] = row
		} else {
			st.Deliveries = append(st.Deliveries, row)
		}
		return true, nil
	})
}

func (s *FileStore) Deliveries(_ context.Context, userID, addonID string) (map[string]Delivery, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := map[string]Delivery{}
	for _, p := range s.st.Deliveries {
		if p.UserID == userID && p.AddonID == addonID {
			out[p.DestinationID] = p.delivery()
		}
	}
	return out, nil
}

// RecordDelivery holds the delegation row, so that a place removed at the same
// time leaves no row behind.
func (s *GormStore) RecordDelivery(ctx context.Context, userID, addonID, destinationID string, v Delivery) error {
	err := s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		d, ok, err := first[Delegation](locked(tx).Where("user_id = ? AND addon_id = ?", userID, addonID))
		if err != nil || !ok || !slices.Contains(d.destinations(), destinationID) {
			return err
		}
		row := deliveryRow(userID, addonID, destinationID, v)
		return tx.Clauses(clause.OnConflict{UpdateAll: true}).Create(&row).Error
	})
	if err != nil && !errors.Is(err, ErrUnavailable) {
		return fmt.Errorf("%w: %w", ErrUnavailable, err)
	}
	return err
}

func (s *GormStore) Deliveries(ctx context.Context, userID, addonID string) (map[string]Delivery, error) {
	var rows []PlaceDelivery
	if err := s.db.WithContext(ctx).Where("user_id = ? AND addon_id = ?", userID, addonID).Find(&rows).Error; err != nil {
		return nil, fmt.Errorf("%w: %w", ErrUnavailable, err)
	}
	out := map[string]Delivery{}
	for _, r := range rows {
		out[r.DestinationID] = r.delivery()
	}
	return out, nil
}
