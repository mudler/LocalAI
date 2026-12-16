// SPDX-License-Identifier: MIT
package mcpauth

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"sync"
	"time"

	"github.com/mudler/xlog"
	"golang.org/x/oauth2"
	"golang.org/x/oauth2/clientcredentials"
)

const (
	// oauth2ExpirySafetyMargin is how long before expiry a token that could
	// not be refreshed stops being used. Sending a token that expires in
	// flight only turns a clear local error into a confusing 401 upstream.
	oauth2ExpirySafetyMargin = 30 * time.Second
	// RetryInterval throttles refresh attempts while the token endpoint
	// is failing, so every MCP request does not hammer the IdP.
	RetryInterval = 5 * time.Second
	// oauth2DefaultLifetime applies when the IdP omits expires_in, which
	// RFC 6749 permits. Assuming "forever" would pin a revoked token.
	oauth2DefaultLifetime = 5 * time.Minute
	TokenRequestTimeout   = 30 * time.Second
)

// ClientCredentials caches a machine grant per connection and renews it
// halfway through its lifetime, leaving time to tolerate issuer outages.
type ClientCredentials struct {
	conf        *clientcredentials.Config
	tokenClient *http.Client
	now         func() time.Time

	mu          sync.Mutex
	token       *oauth2.Token
	expiresAt   time.Time
	refreshAt   time.Time
	nextAttempt time.Time
}

func NewClientCredentials(conf *clientcredentials.Config, client *http.Client, now func() time.Time) *ClientCredentials {
	return &ClientCredentials{conf: conf, tokenClient: client, now: now}
}

func (rt *ClientCredentials) Token(ctx context.Context) (string, error) {
	return rt.currentToken(ctx, "")
}

func (rt *ClientCredentials) Refresh(ctx context.Context, rejected string) (string, error) {
	return rt.currentToken(ctx, rejected)
}

func (rt *ClientCredentials) currentToken(ctx context.Context, rejected string) (string, error) {
	rt.mu.Lock()
	defer rt.mu.Unlock()

	// Do not fall back to a rejected token if the issuer is unavailable.
	if rt.token != nil && rt.token.AccessToken == rejected {
		rt.token = nil
	}
	now := rt.now()
	if rt.token != nil && now.Before(rt.refreshAt) {
		return rt.token.AccessToken, nil
	}
	if now.Before(rt.nextAttempt) {
		if rt.stillUsable(now) {
			return rt.token.AccessToken, nil
		}
		return "", fmt.Errorf("oauth2: token for %s is unavailable and refresh is failing", rt.conf.TokenURL)
	}

	fetchCtx, cancel := context.WithTimeout(context.WithValue(ctx, oauth2.HTTPClient, rt.tokenClient), TokenRequestTimeout)
	defer cancel()
	tok, err := rt.conf.Token(fetchCtx)
	if err != nil {
		// A slow token request can consume the remaining safety margin.
		now = rt.now()
		rt.nextAttempt = now.Add(RetryInterval)
		if rt.stillUsable(now) {
			xlog.Warn("MCP OAuth2 token refresh failed, keeping current token until near expiry",
				"token_url", rt.conf.TokenURL, "expires_at", rt.expiresAt)
			return rt.token.AccessToken, nil
		}
		return "", errors.New("oauth2: unable to fetch access token")
	}
	if tok.AccessToken == "" {
		return "", errors.New("oauth2: token endpoint returned an empty access_token")
	}

	lifetime := tokenLifetime(tok)
	rt.token = tok
	rt.expiresAt = now.Add(lifetime)
	rt.refreshAt = now.Add(lifetime / 2)
	rt.nextAttempt = time.Time{}
	return tok.AccessToken, nil
}

func (rt *ClientCredentials) stillUsable(now time.Time) bool {
	return rt.token != nil && now.Before(rt.expiresAt.Add(-oauth2ExpirySafetyMargin))
}

// tokenLifetime reads the wire value of expires_in. clientcredentials only
// exposes an absolute Expiry computed from the wall clock, which would make the
// refresh schedule depend on time.Now instead of the injected clock.
func tokenLifetime(tok *oauth2.Token) time.Duration {
	var secs float64
	switch v := tok.Extra("expires_in").(type) {
	case float64:
		secs = v
	case string:
		secs, _ = strconv.ParseFloat(v, 64)
	}
	if secs > 0 {
		return time.Duration(secs * float64(time.Second))
	}
	if !tok.Expiry.IsZero() {
		if d := time.Until(tok.Expiry); d > 0 {
			return d
		}
	}
	return oauth2DefaultLifetime
}
