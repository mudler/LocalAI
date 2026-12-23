// SPDX-License-Identifier: MIT
package modelauth

import (
	"context"
	"errors"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/coreos/go-oidc/v3/oidc"
	"github.com/mudler/LocalAI/core/services/studio/oauthtoken"
	"github.com/mudler/LocalAI/pkg/addons/contract"
	"golang.org/x/oauth2"
)

const (
	callback     = "http://127.0.0.1:1455/auth/callback"
	registration = "dynamic_agent_client"
)

var ErrLogin = errors.New("OpenAI sign-in did not complete")

type pending struct {
	Admin, State, Verifier, Nonce string
	Until                         time.Time
}

func (s *Service) Start(ctx context.Context, name, admin string) (string, error) {
	g, v, err := s.load(ctx, name)
	if err != nil {
		return "", err
	}
	if time.Now().Before(g.RefreshingUntil) || g.Access != "" {
		return "", errConflict
	}
	host, err := s.hostID(ctx)
	if err != nil {
		return "", err
	}
	p := &pending{Admin: admin, State: oauth2.GenerateVerifier(), Verifier: oauth2.GenerateVerifier(), Nonce: oauth2.GenerateVerifier(), Until: time.Now().Add(10 * time.Minute)}
	q := url.Values{
		"client_id": {g.ClientID}, "ext_agent_host_id": {host}, "response_type": {"code"},
		"redirect_uri": {callback}, "scope": {"openid profile email offline_access resource.invoke " + planScope},
		"resource": {resource}, "state": {p.State}, "nonce": {p.Nonce},
		"code_challenge_method": {"S256"}, "code_challenge": {oauth2.S256ChallengeFromVerifier(p.Verifier)},
	}
	if g.ClientID == "" {
		q.Set("client_id", registration)
		q.Set("agent_name_hint", "LocalAI")
	}
	g.Pending = p
	if err = s.store.write(ctx, name, v, g); err != nil {
		return "", err
	}
	return issuer + "/api/accounts/authorize?" + q.Encode(), nil
}

type Callback struct {
	State    string `json:"state"`
	ClientID string `json:"client_id"`
	Code     string `json:"code"`
	Issuer   string `json:"iss"`
}

func (s *Service) Complete(ctx context.Context, name, admin string, in Callback) error {
	g, v, err := s.load(ctx, name)
	if err != nil {
		return err
	}
	p := g.Pending
	if p == nil || p.Admin != admin || p.State != in.State || !time.Now().Before(p.Until) || (in.Issuer != "" && in.Issuer != issuer) {
		return ErrLogin
	}
	g.Pending = nil
	// Consume the state before the exchange, but only persist a new
	// client ID after verifying the identity it belongs to.
	if err = s.store.write(ctx, name, v, g); err != nil {
		return err
	}
	if in.Code == "" {
		return ErrLogin
	}
	if g.ClientID == "" {
		if in.ClientID == "" || in.ClientID == registration || len(in.ClientID) > 256 || strings.ContainsAny(in.ClientID, " \t\r\n") {
			return ErrLogin
		}
		g.ClientID = in.ClientID
	} else if in.ClientID != "" && in.ClientID != g.ClientID {
		return ErrLogin
	}
	ctx, cancel := context.WithTimeout(ctx, oauthtoken.Timeout)
	defer cancel()
	t, err := s.client.TokenAt(ctx, tokenURL, contract.OAuthClientAuthNone, oauthtoken.Credentials{ID: g.ClientID}, url.Values{
		"grant_type": {"authorization_code"}, "code": {in.Code}, "code_verifier": {p.Verifier}, "redirect_uri": {callback}, "resource": {resource},
	})
	if err != nil || t.IDToken == "" || t.ExpiresIn <= 0 || t.Refresh == "" || !hasInferenceScopes(t.Scopes) {
		return ErrLogin
	}
	keys := oidc.NewRemoteKeySet(oidc.ClientContext(ctx, s.client.HTTP), issuer+"/.well-known/jwks.json")
	identity, err := oidc.NewVerifier(issuer, keys, &oidc.Config{ClientID: g.ClientID}).Verify(ctx, t.IDToken)
	if err != nil || identity.Nonce != p.Nonce || identity.Subject == "" || (g.Subject != "" && g.Subject != identity.Subject) {
		return ErrLogin
	}
	g.Subject = identity.Subject
	g.Access, g.Refresh, g.Scopes, g.Expires = t.Access, t.Refresh, t.Scopes, time.Now().Add(t.ExpiresIn)
	return s.store.write(ctx, name, v+1, g)
}

func hasInferenceScopes(scopes []string) bool {
	return slices.Contains(scopes, planScope) && slices.Contains(scopes, "resource.invoke")
}
