package auth

import (
	"time"

	"github.com/coreos/go-oidc/v3/oidc"
	"golang.org/x/oauth2"
)

// SetFeatureDefaultsClock replaces the clock of the feature defaults cache and
// returns a function that restores it.
func SetFeatureDefaultsClock(now func() time.Time) func() {
	prev := featureDefaultsClock
	featureDefaultsClock = now
	return func() { featureDefaultsClock = prev }
}

// NewTestOIDCManager returns an OAuthManager with one OIDC provider whose
// token endpoint is tokenURL and whose ID tokens verifier checks.
func NewTestOIDCManager(tokenURL string, verifier *oidc.IDTokenVerifier, params OAuthParams) *OAuthManager {
	m := &OAuthManager{providers: map[string]*providerEntry{}, localAuth: params.LocalAuth, linkVerifiedEmail: params.LinkVerifiedEmail}
	m.providers[ProviderOIDC] = &providerEntry{
		name:         ProviderOIDC,
		oidcVerifier: verifier,
		oauth2Config: oauth2.Config{
			ClientID:     params.OIDCClientID,
			ClientSecret: params.OIDCClientSecret,
			Endpoint:     oauth2.Endpoint{AuthURL: tokenURL, TokenURL: tokenURL},
			RedirectURL:  "http://localhost/api/auth/oidc/callback",
		},
	}
	return m
}
