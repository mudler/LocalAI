package httpapi

import (
	"context"
	"net/http"
	"net/url"

	"github.com/mudler/LocalAI/core/http/auth"
	"github.com/mudler/LocalAI/core/services/localaitools"
)

// ListUserAddons implements localaitools.LocalAIClient.
func (c *Client) ListUserAddons(ctx context.Context) (*localaitools.UserAddonAccessList, error) {
	// The email is read only to keep it out of the names.
	var users struct {
		Users []struct {
			localaitools.UserAddonAccess
			Email string `json:"email"`
		} `json:"users"`
	}
	if err := c.do(ctx, http.MethodGet, routeAdminUsers, nil, &users); err != nil {
		return nil, err
	}
	out := localaitools.UserAddonAccessList{Users: []localaitools.UserAddonAccess{}}
	for _, u := range users.Users {
		u.Name = localaitools.UserAddonName(u.ID, u.Name, u.Email)
		out.Users = append(out.Users, u.UserAddonAccess)
	}
	var features struct {
		Addons []auth.AddonMeta `json:"addons"`
	}
	if err := c.do(ctx, http.MethodGet, routeAdminFeatures, nil, &features); err != nil {
		return nil, err
	}
	out.Addons = features.Addons
	return &out, nil
}

// SetUserAddons implements localaitools.LocalAIClient.
func (c *Client) SetUserAddons(ctx context.Context, req localaitools.SetUserAddonsRequest) (*localaitools.SetUserAddonsResult, error) {
	if req.Enabled == nil {
		return nil, auth.ErrAddonEnabledRequired
	}
	var out localaitools.SetUserAddonsResult
	body := auth.AddonAllowlist{Enabled: *req.Enabled, Addons: req.Addons}
	if err := c.do(ctx, http.MethodPut, routeAdminUsers+"/"+url.PathEscape(req.UserID)+"/addons", body, &out); err != nil {
		return nil, err
	}
	return &out, nil
}
