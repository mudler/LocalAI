// SPDX-License-Identifier: MIT
package auth

import (
	"context"
	"database/sql/driver"
	"encoding/json"
	"errors"
	"fmt"
	"slices"

	"github.com/mudler/LocalAI/core/services/addons"
	"github.com/mudler/LocalAI/pkg/addons/contract"
	"gorm.io/gorm"
)

// AddonAllowlist says which add-ons a user may use. The zero value is "all
// add-ons", the ones installed later too, so a row written before the column
// existed needs no migration. With Enabled the user may use only Addons, and
// an empty list means none. It never replaces the add-ons feature, which stays
// the first gate.
type AddonAllowlist struct {
	Enabled bool     `json:"enabled"`
	Addons  []string `json:"addons,omitempty"`
}

// Value implements driver.Valuer for GORM JSON serialization.
func (a AddonAllowlist) Value() (driver.Value, error) {
	b, err := json.Marshal(a)
	if err != nil {
		return nil, fmt.Errorf("failed to marshal AddonAllowlist: %w", err)
	}
	return string(b), nil
}

// Scan implements sql.Scanner for GORM JSON deserialization.
func (a *AddonAllowlist) Scan(value any) error {
	*a = AddonAllowlist{}
	var bytes []byte
	switch v := value.(type) {
	case nil:
		return nil
	case string:
		bytes = []byte(v)
	case []byte:
		bytes = v
	default:
		return fmt.Errorf("cannot scan %T into AddonAllowlist", value)
	}
	return json.Unmarshal(bytes, a)
}

// AddonMeta names an installed add-on for the administrator who chooses the
// add-ons of a user.
type AddonMeta struct {
	ID          string `json:"id"`
	Title       string `json:"title"`
	Description string `json:"description"`
}

// ListAddonMetas names the installed add-ons for the administrator admin, who
// reads them from the add-on owner where the process is not the owner. It
// returns nil when the add-ons cannot be read.
type ListAddonMetas func(ctx context.Context, admin contract.Actor) []AddonMeta

// NormalizeAddonIDs checks the add-on IDs of a request and drops duplicates,
// keeping the order. An ID of an add-on that is not installed is accepted, so
// a reinstall finds the choice again.
func NormalizeAddonIDs(ids []string) ([]string, error) {
	var out []string
	for _, id := range ids {
		if !contract.ValidAddonID(id) {
			return nil, fmt.Errorf("invalid add-on id %q", id)
		}
		if !slices.Contains(out, id) {
			out = append(out, id)
		}
	}
	return out, nil
}

// ErrAddonEnabledRequired is the refusal of a change that does not say which
// mode it wants. Reading it as "all add-ons" would lift a restriction.
var ErrAddonEnabledRequired = errors.New("enabled is required")

// NewAddonAllowlist builds the access that an administrator asked for.
// enabled is required, the IDs are checked in both modes, and the "all
// add-ons" mode keeps none of them.
func NewAddonAllowlist(enabled *bool, ids []string) (AddonAllowlist, error) {
	if enabled == nil {
		return AddonAllowlist{}, ErrAddonEnabledRequired
	}
	ids, err := NormalizeAddonIDs(ids)
	if err != nil {
		return AddonAllowlist{}, err
	}
	if !*enabled {
		ids = nil
	}
	return AddonAllowlist{Enabled: *enabled, Addons: ids}, nil
}

// GetAddonAllowlist reads the stored choice of a user. A user without a record
// has the zero value. It only reads, and it returns the store error: showing
// "all add-ons" for a record that cannot be read would invite an administrator
// to save that.
func GetAddonAllowlist(db *gorm.DB, userID string) (AddonAllowlist, error) {
	var p UserPermission
	err := db.Where("user_id = ?", userID).First(&p).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return AddonAllowlist{}, nil
	}
	if err != nil {
		return AddonAllowlist{}, err
	}
	return p.AllowedAddons, nil
}

// UpdateAddonAllowlist replaces the choice of a user and reports what the
// change took away. removed holds the IDs that left an "only these" list. all
// is true when the user went from every add-on to a list: what was taken away
// is then every installed add-on that the new list does not name, which only
// the caller knows.
func UpdateAddonAllowlist(db *gorm.DB, userID string, a AddonAllowlist) (removed []string, all bool, err error) {
	if !a.Enabled {
		a.Addons = nil
	}
	err = db.Transaction(func(tx *gorm.DB) error {
		p, err := GetUserPermissions(tx, userID)
		if err != nil {
			return err
		}
		old := p.AllowedAddons
		// Only this column: the permissions and the models of the row stay.
		if err := tx.Model(p).Update("allowed_addons", a).Error; err != nil {
			return err
		}
		switch {
		case !a.Enabled:
		case !old.Enabled:
			all = true
		default:
			for _, id := range old.Addons {
				if !slices.Contains(a.Addons, id) {
					removed = append(removed, id)
				}
			}
		}
		return nil
	})
	if err != nil {
		return nil, false, err
	}
	return removed, all, nil
}

// SaveAddonAccess saves the add-ons a user may use and takes the ones the
// change removed away from the user: the running work and the connectors.
// Only a failed save is an error; what of the revocation did not finish is the
// warning, and the saved access stands. admin is the administrator who made
// the change. The application provides it, and the REST route and the
// assistant tool both save through it.
type SaveAddonAccess func(ctx context.Context, admin contract.Actor, userID string, a AddonAllowlist) (warning string, err error)

// AddonAccess answers whether the actor may use one add-on. nil means yes. A
// definite refusal satisfies IsAddonDenied and gateway.ErrForbidden, the same
// answer as for an unknown add-on; ErrAddonUnavailable means the store could
// not answer.
type AddonAccess func(ctx context.Context, actor contract.Actor, addonID string) error

// NewAddonAccess returns the per-add-on check for the ownership mode. It is
// not the account or credential check (see AddonRevalidate) and does not
// replace it. An unknown mode denies everything.
func NewAddonAccess(db *gorm.DB, mode string) AddonAccess {
	switch mode {
	case AddonModeNamedUser:
		return func(ctx context.Context, a contract.Actor, addonID string) error {
			if a.Mode != AddonModeNamedUser {
				return errAddonIdentity
			}
			return AddonAllowedUser(ctx, db, a.UserID, addonID)
		}
	case AddonModeLocalOwner:
		// The one local owner may use every add-on.
		return func(ctx context.Context, a contract.Actor, _ string) error {
			if err := ctx.Err(); err != nil {
				return err
			}
			return ValidateLocalOwnerActor(a)
		}
	}
	return func(context.Context, contract.Actor, string) error { return errAddonIdentity }
}

// NewAddonAccessOf is NewAddonAccess read once for an actor: it returns the
// answer for each add-on from one read of the account. A caller that checks a
// list of add-ons for one request reads it once, and again on the next
// request.
func NewAddonAccessOf(db *gorm.DB, mode string) func(context.Context, contract.Actor) (func(string) error, error) {
	switch mode {
	case AddonModeNamedUser:
		return func(ctx context.Context, a contract.Actor) (func(string) error, error) {
			if a.Mode != AddonModeNamedUser {
				return nil, errAddonIdentity
			}
			return AddonAccessOf(ctx, db, a.UserID)
		}
	case AddonModeLocalOwner:
		return func(ctx context.Context, a contract.Actor) (func(string) error, error) {
			if err := ctx.Err(); err != nil {
				return nil, err
			}
			if err := ValidateLocalOwnerActor(a); err != nil {
				return nil, err
			}
			return allowEveryAddon, nil
		}
	}
	return func(context.Context, contract.Actor) (func(string) error, error) { return nil, errAddonIdentity }
}

// NewManagerAddonAccessOf is NewAddonAccessOf in the add-on manager's words,
// like NewManagerAddonAccess.
func NewManagerAddonAccessOf(db *gorm.DB, mode string) func(context.Context, contract.Actor) (func(string) error, error) {
	resolve := NewAddonAccessOf(db, mode)
	manager := func(err error) error {
		if IsAddonDenied(err) {
			return addons.ErrForbidden
		}
		return err
	}
	return func(ctx context.Context, actor contract.Actor) (func(string) error, error) {
		allowed, err := resolve(ctx, actor)
		if err != nil {
			return nil, manager(err)
		}
		return func(addonID string) error { return manager(allowed(addonID)) }, nil
	}
}

// NewManagerAddonAccess is NewAddonAccess in the add-on manager's words: a
// definite refusal is the manager's denial, and a check that could not answer
// keeps its own error, which is served as unavailable.
func NewManagerAddonAccess(db *gorm.DB, mode string) func(context.Context, contract.Actor, string) error {
	check := NewAddonAccess(db, mode)
	return func(ctx context.Context, actor contract.Actor, addonID string) error {
		err := check(ctx, actor, addonID)
		if IsAddonDenied(err) {
			return addons.ErrForbidden
		}
		return err
	}
}

// AddonAllowedUser answers for a named account. It reads storage on every
// call, so a change of the role or of the list holds from the next call. An
// administrator may use every add-on, and so may an account without a
// permission record.
func AddonAllowedUser(ctx context.Context, db *gorm.DB, userID, addonID string) error {
	allowed, err := AddonAccessOf(ctx, db, userID)
	if err != nil {
		return err
	}
	return allowed(addonID)
}

// AddonAccessOf reads the account and its add-on list once and answers for
// each add-on from what it read, so a list of add-ons costs two reads and not
// two for each one. Read it again for each request: it keeps the answer of
// the moment it was read. A refusal of the whole account and a store that
// cannot answer are its error, as in AddonAllowedUser.
func AddonAccessOf(ctx context.Context, db *gorm.DB, userID string) (func(addonID string) error, error) {
	return addonUserAccess(ctx, db, userID, false)
}

// AddonFeatureAccessOf is AddonAccessOf behind AddonFeatureUser: the account
// must hold the add-ons feature too. It reads the account once for both.
func AddonFeatureAccessOf(ctx context.Context, db *gorm.DB, userID string) (func(addonID string) error, error) {
	return addonUserAccess(ctx, db, userID, true)
}

// addonUserAccess reads the account and its permission row once. feature
// asks for the add-ons feature, which an account without a permission row
// does not hold; without it such an account may use every add-on.
func addonUserAccess(ctx context.Context, db *gorm.DB, userID string, feature bool) (func(string) error, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if db == nil || userID == "" || userID == "legacy-api-key" || userID == AddonLocalOwnerID {
		return nil, errAddonIdentity
	}
	db = db.WithContext(ctx)
	var u User
	if err := db.Where("id = ? AND status = ?", userID, StatusActive).First(&u).Error; err != nil {
		return nil, storeError(err)
	}
	if u.Role == RoleAdmin {
		return allowEveryAddon, nil
	}
	var p UserPermission
	switch err := db.Where("user_id = ?", u.ID).First(&p).Error; {
	case errors.Is(err, gorm.ErrRecordNotFound):
		if feature {
			return nil, errAddonIdentity
		}
		return allowEveryAddon, nil
	case err != nil:
		return nil, ErrAddonUnavailable
	}
	if feature && !p.Permissions[FeatureAddons] {
		return nil, errAddonIdentity
	}
	list := p.AllowedAddons
	return func(addonID string) error {
		if list.Enabled && !slices.Contains(list.Addons, addonID) {
			return errAddonIdentity
		}
		return nil
	}, nil
}

func allowEveryAddon(string) error { return nil }

// AddonFeatureUser answers whether a named account holds the add-ons feature
// now, by the add-on rule of ValidateAddonActor: an account without a
// permission row, or whose row does not set the feature, does not hold it, and
// an administrator always does. It is for the add-on work that passes neither
// the gateway nor the feature middleware of an add-on route, such as the
// connectors and the watches, so the feature stays the first gate there too.
// A refusal satisfies IsAddonDenied; a store that cannot answer is
// ErrAddonUnavailable.
func AddonFeatureUser(ctx context.Context, db *gorm.DB, userID string) error {
	_, err := AddonFeatureAccessOf(ctx, db, userID)
	return err
}

// IsAddonDenied reports whether err is a definite refusal of AddonAccess or
// AddonAllowedUser, as opposed to a check that could not answer.
func IsAddonDenied(err error) bool { return errors.Is(err, errAddonIdentity) }
