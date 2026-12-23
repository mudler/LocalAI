// SPDX-License-Identifier: MIT
package modelauth

import (
	"context"
	"errors"
	"net/url"
	"path/filepath"
	"time"

	"github.com/google/uuid"
	"github.com/mudler/LocalAI/core/services/studio/oauthtoken"
	"github.com/mudler/LocalAI/pkg/addons/contract"
	"gorm.io/gorm"
)

const (
	issuer    = "https://auth.openai.com"
	resource  = "https://api.openai.com/v1"
	tokenURL  = issuer + "/api/accounts/oauth/token"
	revokeURL = issuer + "/api/accounts/oauth/revoke"
	planScope = "chatgpt.tokens.use.direct"
)

var (
	ErrConnect     = errors.New("administrator authorization required")
	ErrUnavailable = errors.New("authorization service unavailable")
)

type Service struct {
	store  store
	client *oauthtoken.Client
}

func New(db *gorm.DB, dir string, key func(context.Context) ([]byte, error)) (*Service, error) {
	if key == nil || (db == nil && dir == "") {
		return nil, ErrUnavailable
	}
	if db != nil {
		if err := db.AutoMigrate(&record{}); err != nil {
			return nil, err
		}
	}
	return &Service{store: store{db: db, dir: filepath.Join(dir, "cloud-authorizations"), key: key}, client: oauthtoken.New()}, nil
}

// Registrations survive logout. Only the administrator can start, replace
// or disconnect one. A model user is never given the upstream credentials.
type session struct {
	ClientID, Subject        string
	Access, Refresh          string
	Expires, RefreshingUntil time.Time
	Scopes                   []string
	Pending                  *pending
}

func (s *Service) load(ctx context.Context, name string) (session, int64, error) {
	var g session
	if s == nil {
		return g, 0, ErrUnavailable
	}
	v, err := s.store.read(ctx, name, &g)
	return g, v, err
}

func (s *Service) Connected(ctx context.Context, name string) (bool, error) {
	g, _, err := s.load(ctx, name)
	return g.Access != "" && (time.Now().Before(g.Expires) || g.Refresh != ""), err
}

func (g *session) clear() {
	*g = session{ClientID: g.ClientID, Subject: g.Subject}
}

func (s *Service) Disconnect(ctx context.Context, name string) (bool, error) {
	g, v, err := s.load(ctx, name)
	if err != nil {
		return false, err
	}
	if time.Now().Before(g.RefreshingUntil) {
		return false, errConflict
	}
	refresh := g.Refresh
	g.clear()
	if err := s.store.write(ctx, name, v, g); err != nil {
		return false, err
	}
	if refresh == "" {
		return true, nil
	}
	cred := oauthtoken.Credentials{ID: g.ClientID}
	err = s.client.RevokeAt(ctx, revokeURL, contract.OAuthClientAuthNone, cred, refresh, "refresh_token")
	return err == nil, nil
}

// Reject invalidates only the specific credential the upstream rejected.
// A concurrent reconnect or refresh must survive a late 401.
func (s *Service) Reject(ctx context.Context, name, token string) {
	g, v, err := s.load(ctx, name)
	if err == nil && g.Access == token && g.Pending == nil && !time.Now().Before(g.RefreshingUntil) {
		g.clear()
		_ = s.store.write(ctx, name, v, g)
	}
}

func (s *Service) Token(ctx context.Context, name string) (string, error) {
	for {
		g, v, err := s.load(ctx, name)
		if err != nil {
			return "", err
		}
		if g.Access == "" {
			return "", ErrConnect
		}
		if time.Until(g.Expires) > 30*time.Second {
			return g.Access, nil
		}
		if g.Refresh == "" {
			return "", ErrConnect
		}
		if time.Now().Before(g.RefreshingUntil) {
			select {
			case <-ctx.Done():
				return "", ctx.Err()
			case <-time.After(250 * time.Millisecond):
				continue
			}
		}
		g.RefreshingUntil = time.Now().Add(oauthtoken.Timeout + 5*time.Second)
		if err := s.store.write(ctx, name, v, g); errors.Is(err, errConflict) {
			continue
		} else if err != nil {
			return "", err
		}
		return s.refresh(ctx, name, v+1, g)
	}
}

func (s *Service) refresh(ctx context.Context, name string, v int64, g session) (string, error) {
	// Finish saving the rotating refresh token even if the chat is cancelled.
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), oauthtoken.Timeout+4*time.Second)
	defer cancel()
	t, err := s.client.TokenAt(ctx, tokenURL, contract.OAuthClientAuthNone, oauthtoken.Credentials{ID: g.ClientID}, url.Values{
		"grant_type": {"refresh_token"}, "refresh_token": {g.Refresh}, "resource": {resource},
	})
	g.RefreshingUntil = time.Time{}
	switch {
	case errors.Is(err, oauthtoken.ErrInvalidGrant), errors.Is(err, oauthtoken.ErrInvalidClient):
		g.clear()
		err = ErrConnect
	case err != nil:
		err = ErrUnavailable
	case t.ExpiresIn <= 0 || t.Refresh == "" || (t.ScopeSet && !hasInferenceScopes(t.Scopes)):
		g.clear()
		err = ErrConnect
	default:
		g.Access, g.Refresh, g.Expires = t.Access, t.Refresh, time.Now().Add(t.ExpiresIn)
		if t.ScopeSet {
			g.Scopes = t.Scopes
		}
	}
	if writeErr := s.store.write(ctx, name, v, g); writeErr != nil {
		return "", writeErr
	}
	if err != nil {
		return "", err
	}
	return g.Access, nil
}

// The installation ID is shared across the model registrations on this host.
func (s *Service) hostID(ctx context.Context) (string, error) {
	const host = "\x00host"
	var id string
	for {
		v, err := s.store.read(ctx, host, &id)
		if err != nil || v != 0 {
			return id, err
		}
		id = uuid.New().URN()
		err = s.store.write(ctx, host, 0, id)
		if !errors.Is(err, errConflict) {
			return id, err
		}
	}
}
