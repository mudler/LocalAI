package inproc

import (
	"context"
	"errors"

	"gorm.io/gorm"

	"github.com/mudler/LocalAI/core/http/auth"
	"github.com/mudler/LocalAI/core/services/localaitools"
	"github.com/mudler/LocalAI/pkg/addons/contract"
)

// errNoUsers is the answer of the user tools on a server without accounts.
var errNoUsers = errors.New("authentication is off on this server, so there are no users")

func (c *Client) authDB(ctx context.Context) (*gorm.DB, error) {
	if c.AuthDB == nil {
		return nil, errNoUsers
	}
	db := c.AuthDB()
	if db == nil {
		return nil, errNoUsers
	}
	return db.WithContext(ctx), nil
}

// ListUserAddons implements localaitools.LocalAIClient.
func (c *Client) ListUserAddons(ctx context.Context) (*localaitools.UserAddonAccessList, error) {
	db, err := c.authDB(ctx)
	if err != nil {
		return nil, err
	}
	var users []auth.User
	if err := db.Order("created_at ASC").Find(&users).Error; err != nil {
		return nil, err
	}
	out := &localaitools.UserAddonAccessList{Users: []localaitools.UserAddonAccess{}, Addons: []auth.AddonMeta{}}
	for _, u := range users {
		allowed, err := auth.GetAddonAllowlist(db, u.ID)
		if err != nil {
			return nil, err
		}
		out.Users = append(out.Users, localaitools.UserAddonAccess{ID: u.ID, Name: localaitools.UserAddonName(u.ID, u.Name, u.Email), Role: u.Role, Status: u.Status, AllowedAddons: allowed})
	}
	if c.AddonMetas != nil {
		out.Addons = append(out.Addons, c.AddonMetas(ctx, c.adminActor(ctx))...)
	}
	return out, nil
}

// SetUserAddons implements localaitools.LocalAIClient with the rules of
// PUT /api/auth/admin/users/:id/addons.
func (c *Client) SetUserAddons(ctx context.Context, req localaitools.SetUserAddonsRequest) (*localaitools.SetUserAddonsResult, error) {
	db, err := c.authDB(ctx)
	if err != nil {
		return nil, err
	}
	var u auth.User
	if err := db.First(&u, "id = ?", req.UserID).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, errors.New("user not found")
		}
		return nil, err
	}
	allowed, err := auth.NewAddonAllowlist(req.Enabled, req.Addons)
	if err != nil {
		return nil, err
	}
	if c.SaveUserAddons == nil {
		if _, _, err := auth.UpdateAddonAllowlist(db, u.ID, allowed); err != nil {
			return nil, err
		}
		return &localaitools.SetUserAddonsResult{UserID: u.ID, AllowedAddons: allowed}, nil
	}
	// The owner checks again that the one who asked is an administrator
	// before it stops the user's work. A call without that person still
	// saves, as the REST route does, and the revocation answers with a
	// warning.
	warning, err := c.SaveUserAddons(ctx, c.adminActor(ctx), u.ID, allowed)
	if err != nil {
		return nil, err
	}
	return &localaitools.SetUserAddonsResult{UserID: u.ID, AllowedAddons: allowed, Warning: warning}, nil
}

// adminActor is the acting user as the add-on owner checks an administrator,
// or the zero actor, which the owner refuses, for a call without one.
func (c *Client) adminActor(ctx context.Context) contract.Actor {
	if by := c.actingUser(ctx); by != nil {
		return contract.Actor{UserID: by.ID, CredentialID: auth.AddonChatsCredential, Mode: auth.AddonModeNamedUser}
	}
	return contract.Actor{}
}
