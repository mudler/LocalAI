// SPDX-License-Identifier: MIT
package mcpconns

import (
	"context"
	"errors"
	"net/url"
	"time"

	"github.com/mudler/LocalAI/core/services/studio/oauthtoken"
)

var errReconnect = errors.New("OAuth authentication required, reconnect the MCP server")

// OAuth sessions can outlive their tokens. Re-read the grant for every
// request, including calls on a session another frontend disconnected.
type grantProvider struct {
	service   *Service
	connector Connector
}

func (t *grantProvider) Token(ctx context.Context) (string, error) {
	return t.access(ctx, "")
}

func (t *grantProvider) Refresh(ctx context.Context, rejected string) (string, error) {
	return t.access(ctx, rejected)
}

func (t *grantProvider) access(ctx context.Context, rejected string) (string, error) {
	s := t.service
	original := t.connector
	user := original.Owner
	if user == AnonymousOwner {
		user = ""
	}
	if err := s.permit(ctx, user); err != nil {
		return "", err
	}
	ctx, cancel := context.WithTimeout(ctx, oauthtoken.Timeout+2*time.Second)
	defer cancel()
	for {
		c, err := s.o.Store.Get(ctx, original.ID)
		if err != nil || !c.OAuth || c.Owner != original.Owner || c.URL != original.URL || c.Enabled != original.Enabled ||
			c.AgentsOnly != original.AgentsOnly || !c.Updated.Equal(original.Updated) {
			return "", errReconnect
		}
		sec, err := s.open(ctx, c)
		if err != nil || sec.OAuth == nil || sec.OAuth.Grant == nil {
			return "", errReconnect
		}
		g := sec.OAuth.Grant
		if g.Provider.Resource != c.URL {
			return "", errReconnect
		}
		now := s.o.Clock()
		if g.Access != rejected && (g.Expires.IsZero() || g.Expires.After(now)) {
			return g.Access, nil
		}
		if g.Refresh == "" {
			sec.OAuth.Grant = nil
			sec.OAuth.Reason = "expired"
			_, _ = s.saveLogin(ctx, c, sec, false)
			return "", errReconnect
		}
		if g.RefreshingUntil.After(now) {
			select {
			case <-ctx.Done():
				return "", ctx.Err()
			case <-time.After(100 * time.Millisecond):
				continue
			}
		}

		// The lease expires after the HTTP timeout if the refreshing frontend dies.
		g.RefreshingUntil = now.Add(oauthtoken.Timeout + time.Second)
		leased, err := s.saveLogin(ctx, c, sec, false)
		if errors.Is(err, ErrChanged) {
			continue
		}
		if err != nil {
			return "", err
		}
		return s.refresh(ctx, leased, sec)
	}
}

func (s *Service) refresh(ctx context.Context, c Connector, sec Secrets) (string, error) {
	g := sec.OAuth.Grant
	err := s.exchange(ctx, g, url.Values{"grant_type": {"refresh_token"}, "refresh_token": {g.Refresh}})
	g.RefreshingUntil = time.Time{}
	if errors.Is(err, oauthtoken.ErrInvalidGrant) || errors.Is(err, oauthtoken.ErrInvalidClient) {
		sec.OAuth.Grant = nil
		sec.OAuth.Reason = "revoked"
		err = errReconnect
	}
	// A rotated refresh token must be saved even if the chat was cancelled.
	saveCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	if _, saveErr := s.saveLogin(saveCtx, c, sec, false); saveErr != nil {
		return "", saveErr
	}
	if err != nil {
		return "", err
	}
	return g.Access, nil
}
