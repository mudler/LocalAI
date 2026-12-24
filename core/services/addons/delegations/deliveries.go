// SPDX-License-Identifier: MIT
package delegations

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"slices"
	"strings"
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
// for a granted place, and one for a place that was only tested (see testKey),
// which only a place that the person can list may get.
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

// testKey is the DestinationID of the test of a place that is not granted. A
// grant gets its destination ID only when it is made, so the test waits under
// the chat until then. No destination ID has a colon.
func testKey(binding, chat string) string {
	sum := sha256.Sum256([]byte(binding + "\x00" + chat))
	return testKeyPrefix + hex.EncodeToString(sum[:15])
}

const testKeyPrefix = "t:"

// testedAt is where a test of the chat of the binding belongs: the place of d
// when it is granted, else the key that the grant will take it from.
func (d Delegation) testedAt(binding, chat string) string {
	for _, c := range d.Places() {
		for _, p := range c.Places {
			if c.Binding == binding && p.Chat == chat {
				_, id := d.PlaceSelectors(c.Binding, p)
				return id
			}
		}
	}
	return testKey(binding, chat)
}

// testKeys maps the test key of each granted place to its destination ID.
func (d Delegation) testKeys() map[string]string {
	out := map[string]string{}
	for _, c := range d.Places() {
		for _, p := range c.Places {
			_, id := d.PlaceSelectors(c.Binding, p)
			out[testKey(c.Binding, p.Chat)] = id
		}
	}
	return out
}

// settleDeliveries is the rows of one delegation after its places changed:
// those of granted places, with the test sent before a place was granted as
// its last delivery, and the tests of places that are still not granted.
func (d Delegation) settleDeliveries(rows []PlaceDelivery) []PlaceDelivery {
	granted, tests := d.destinations(), d.testKeys()
	var out, moved []PlaceDelivery
	for _, r := range rows {
		if to, ok := tests[r.DestinationID]; ok {
			r.DestinationID = to
			moved = append(moved, r)
		} else if slices.Contains(granted, r.DestinationID) || strings.HasPrefix(r.DestinationID, testKeyPrefix) {
			out = append(out, r)
		}
	}
	for _, m := range moved {
		if !slices.ContainsFunc(out, func(r PlaceDelivery) bool { return r.DestinationID == m.DestinationID }) {
			out = append(out, m)
		}
	}
	return out
}

func (st *fileState) putDelivery(row PlaceDelivery) {
	if i := slices.IndexFunc(st.Deliveries, func(p PlaceDelivery) bool {
		return p.UserID == row.UserID && p.AddonID == row.AddonID && p.DestinationID == row.DestinationID
	}); i >= 0 {
		st.Deliveries[i] = row
	} else {
		st.Deliveries = append(st.Deliveries, row)
	}
}

func (s *FileStore) RecordTest(_ context.Context, userID, addonID, binding, chat string, v Delivery) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.change(func(st *fileState) (bool, error) {
		var d Delegation
		if i := slices.IndexFunc(st.Delegations, func(d Delegation) bool { return d.UserID == userID && d.AddonID == addonID }); i >= 0 {
			d = st.Delegations[i]
		}
		st.putDelivery(deliveryRow(userID, addonID, d.testedAt(binding, chat), v))
		return true, nil
	})
}

func (s *GormStore) RecordTest(ctx context.Context, userID, addonID, binding, chat string, v Delivery) error {
	err := s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		d, _, err := first[Delegation](locked(tx).Where("user_id = ? AND addon_id = ?", userID, addonID))
		if err != nil {
			return err
		}
		row := deliveryRow(userID, addonID, d.testedAt(binding, chat), v)
		return tx.Clauses(clause.OnConflict{UpdateAll: true}).Create(&row).Error
	})
	if err != nil && !errors.Is(err, ErrUnavailable) {
		return fmt.Errorf("%w: %w", ErrUnavailable, err)
	}
	return err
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
		st.putDelivery(deliveryRow(userID, addonID, destinationID, v))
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
