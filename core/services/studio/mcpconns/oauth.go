// SPDX-License-Identifier: MIT
package mcpconns

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/mudler/LocalAI/core/privacy"
	"github.com/mudler/LocalAI/core/services/studio/connectors"
	"github.com/mudler/LocalAI/core/services/studio/oauthtoken"
	"github.com/mudler/LocalAI/pkg/addons/contract"
	"github.com/mudler/LocalAI/pkg/randtoken"
)

// oauthSecrets is sealed together with the connector's other credentials.
// One pending login per connector bounds storage and supersedes abandoned flows.
type oauthSecrets struct {
	LoopbackCallback bool
	ClientID, Scopes string
	Registered       *oauthProvider
	Pending          *pendingLogin
	Grant            *oauthGrant
	Reason           string
}

type pendingLogin struct {
	Provider               oauthProvider
	State, Nonce, Verifier string
	Expires                time.Time
	Scopes                 []string
}

type oauthGrant struct {
	Provider                 oauthProvider
	Access, Refresh          string
	Scopes                   []string
	Expires, RefreshingUntil time.Time
}

// OAuthStatus is the non-secret view of a personal connector.
type OAuthStatus struct {
	LoopbackCallback                   bool
	ClientID, Requested, State, Reason string
	Scopes                             []string
	Expires                            *time.Time
}

func (o *oauthSecrets) status() *OAuthStatus {
	if o == nil {
		return &OAuthStatus{State: connectors.GrantReconnectNeeded, Reason: "unreadable"}
	}
	status := &OAuthStatus{LoopbackCallback: o.LoopbackCallback, ClientID: o.ClientID, Requested: o.Scopes, State: "not_connected", Reason: o.Reason}
	if g := o.Grant; g != nil {
		status.State = connectors.GrantConnected
		status.Scopes = g.Scopes
		if !g.Expires.IsZero() {
			status.Expires = &g.Expires
		}
	}
	if o.Reason != "" {
		status.State = connectors.GrantReconnectNeeded
	}
	return status
}

func configureOAuth(c *Connector, old Connector, in Input, sec *Secrets) error {
	if in.OAuth != nil {
		c.OAuth = *in.OAuth
	}
	if !c.OAuth {
		sec.OAuth = nil
		sec.Redact = nil
		return nil
	}
	if !supportsOAuth(*c) {
		return bad("OAuth requires an HTTPS MCP address without query or fragment (HTTP is allowed on loopback)")
	}
	if sec.Token != "" || len(sec.Headers) > 0 {
		return bad("clear the token and headers before using OAuth")
	}
	if !old.OAuth || old.URL != c.URL || sec.OAuth == nil {
		sec.OAuth = &oauthSecrets{}
	}
	o := sec.OAuth
	o.Pending = nil
	sec.Redact = nil
	if in.OAuth != nil {
		id := strings.TrimSpace(in.ClientID)
		scopes := strings.Fields(in.Scopes)
		if len(id) > MaxValueBytes || (id != "" && !contract.GraphicASCII(id)) || !validScopes(scopes) {
			return bad("invalid OAuth client ID or scopes")
		}
		if in.LoopbackCallback != o.LoopbackCallback || id != o.ClientID || strings.Join(scopes, " ") != o.Scopes {
			o.Grant = nil
			o.Reason = ""
		}
		o.LoopbackCallback = in.LoopbackCallback
		o.ClientID = id
		o.Scopes = strings.Join(scopes, " ")
	}
	if o.Grant == nil {
		c.Enabled = false
	}
	return nil
}

func (s *Service) login(ctx context.Context, user, id string) (Connector, Secrets, error) {
	if err := s.permit(ctx, user); err != nil {
		return Connector{}, Secrets{}, err
	}
	c, err := s.owned(ctx, user, id)
	if err != nil {
		return c, Secrets{}, err
	}
	if !c.OAuth || c.PluginInstallID != "" || c.Transport != TransportHTTP {
		return c, Secrets{}, bad("choose OAuth on a personal HTTP connector")
	}
	sec, err := s.open(ctx, c)
	if err != nil || sec.OAuth == nil {
		return c, Secrets{}, bad("could not read OAuth settings")
	}
	return c, sec, nil
}

// saveLogin uses the previous ciphertext as a compare-and-swap version. A
// late callback or refresh cannot replace a newer definition or grant.
func (s *Service) saveLogin(ctx context.Context, c Connector, sec Secrets, changeSession bool) (Connector, error) {
	sec.Redact = nil
	next := c
	if changeSession {
		next.Updated = s.o.Clock().UTC()
		if !next.Updated.After(c.Updated) {
			next.Updated = c.Updated.Add(time.Microsecond)
		}
		if sec.OAuth.Grant == nil {
			next.Enabled = false
		}
	}
	var err error
	next.Secrets, err = s.seal(ctx, next, sec)
	if err != nil {
		return c, err
	}
	if err = s.o.Store.Replace(ctx, c, next); err != nil {
		return c, err
	}
	if changeSession {
		s.invalidate(c.ID)
	}
	return next, nil
}

const OAuthCallbackPath = "/api/chats/mcp-connectors/oauth/callback"

type LoginStart struct {
	LoopbackCallback  bool
	URL, State, Nonce string
	Expires           time.Time
}

func (s *Service) StartOAuth(ctx context.Context, user, id, callback, document string) (LoginStart, error) {
	if !privacy.Allows(ctx, privacy.StoreContent) || !secureEndpoint(callback) {
		return LoginStart{}, bad("OAuth needs secure persistent login settings")
	}
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	c, sec, err := s.login(ctx, user, id)
	if err != nil {
		return LoginStart{}, err
	}
	// Register a stable loopback URI. The actual authorization and token
	// requests must share the same port for this login (RFC 8252 section 7.3).
	if sec.OAuth.LoopbackCallback {
		callback = "http://localhost" + OAuthCallbackPath
		document = ""
	}
	p, endpoint, scopes, err := s.discover(ctx, c, sec.OAuth, callback, document)
	if err != nil {
		return LoginStart{}, err
	}

	if sec.OAuth.LoopbackCallback {
		var b [2]byte
		if _, err := rand.Read(b[:]); err != nil {
			return LoginStart{}, err
		}
		port := 49152 + (int(b[0])&63)*256 + int(b[1])
		callback = "http://127.0.0.1:" + strconv.Itoa(port) + OAuthCallbackPath
		p.Callback = callback
	}
	target, err := url.Parse(endpoint)
	if err != nil {
		return LoginStart{}, bad("invalid OAuth authorization endpoint")
	}
	verifier, err := randtoken.Base64URL(32)
	if err != nil {
		return LoginStart{}, err
	}
	login := &pendingLogin{
		Provider: p, Scopes: scopes,
		State: id + "." + rand.Text(), Nonce: rand.Text(),
		Verifier: verifier,
		Expires:  s.o.Clock().UTC().Add(connectors.LoginStateTTL),
	}
	sec.OAuth.Pending = login
	if _, err = s.saveLogin(ctx, c, sec, false); err != nil {
		return LoginStart{}, err
	}

	challenge := sha256.Sum256([]byte(verifier))
	q := target.Query()
	q.Set("response_type", "code")
	q.Set("client_id", p.ClientID)
	q.Set("redirect_uri", callback)
	q.Set("state", login.State)
	q.Set("resource", c.URL)
	q.Set("code_challenge_method", contract.OAuthPKCES256)
	q.Set("code_challenge", base64.RawURLEncoding.EncodeToString(challenge[:]))
	if len(scopes) > 0 {
		q.Set("scope", strings.Join(scopes, " "))
	}
	target.RawQuery = q.Encode()
	return LoginStart{LoopbackCallback: sec.OAuth.LoopbackCallback, URL: target.String(), State: login.State, Nonce: login.Nonce, Expires: login.Expires}, nil
}

var (
	ErrLoginState = errors.New("invalid OAuth login")
	ErrDenied     = errors.New("OAuth login declined")
)

func (s *Service) CompleteOAuth(ctx context.Context, user, nonce, callback string, q url.Values) (string, error) {
	return s.completeOAuth(ctx, user, nonce, callback, q, false)
}

// CompleteLoopback accepts only the literal redirect generated at start.
// The pasted address is compared with sealed state and is never fetched.
func (s *Service) CompleteLoopback(ctx context.Context, user, id, nonce, callback string, q url.Values) error {
	if !strings.HasPrefix(q.Get("state"), id+".") || !strings.HasPrefix(callback, "http://127.0.0.1:") {
		return ErrLoginState
	}
	_, err := s.completeOAuth(ctx, user, nonce, callback, q, true)
	return err
}

func (s *Service) completeOAuth(ctx context.Context, user, nonce, callback string, q url.Values, loopback bool) (string, error) {
	state := q.Get("state")
	id, _, ok := strings.Cut(state, ".")
	if !ok || len(id) != 24 || nonce == "" || !privacy.Allows(ctx, privacy.StoreContent) {
		return "", ErrLoginState
	}
	c, sec, err := s.login(ctx, user, id)
	if err != nil {
		return "", ErrLoginState
	}
	l := sec.OAuth.Pending
	if sec.OAuth.LoopbackCallback != loopback || l == nil || state != l.State || nonce != l.Nonce || !s.o.Clock().Before(l.Expires) ||
		l.Provider.Callback != callback || l.Provider.Resource != c.URL {
		return "", ErrLoginState
	}

	// Consume before contacting the issuer, even on denial or a failed exchange.
	sec.OAuth.Pending = nil
	c, err = s.saveLogin(ctx, c, sec, false)
	if err != nil {
		return "", ErrLoginState
	}
	for _, key := range []string{"state", "iss", "code", "error"} {
		if len(q[key]) > 1 {
			return id, ErrLoginState
		}
	}
	p := l.Provider
	if (p.RequireIssuer || q.Has("iss")) && q.Get("iss") != p.Issuer {
		return id, ErrLoginState
	}
	if q.Get("error") == "access_denied" {
		return id, ErrDenied
	}
	if q.Has("error") || q.Get("code") == "" || len(q.Get("code")) > 8192 {
		return id, ErrLoginState
	}

	grant := &oauthGrant{Provider: p, Scopes: l.Scopes}
	form := url.Values{"grant_type": {"authorization_code"}, "code": {q.Get("code")}, "code_verifier": {l.Verifier}, "redirect_uri": {callback}}
	if err = s.exchange(ctx, grant, form); err != nil {
		return id, err
	}
	sec.OAuth.Grant = grant
	sec.OAuth.Reason = ""
	_, err = s.saveLogin(ctx, c, sec, true)
	return id, err
}

func (s *Service) exchange(ctx context.Context, g *oauthGrant, form url.Values) error {
	client := oauthtoken.Client{HTTP: s.oauthHTTP()}
	defer client.HTTP.CloseIdleConnections()
	p := g.Provider
	form.Set("resource", p.Resource)
	tokens, err := client.TokenAt(ctx, p.TokenURL, contract.OAuthClientAuthNone, oauthtoken.Credentials{ID: p.ClientID}, form)
	if err != nil {
		return err
	}

	g.Access = tokens.Access
	if tokens.Refresh != "" {
		g.Refresh = tokens.Refresh
	}
	if tokens.ScopeSet {
		g.Scopes = tokens.Scopes
	}
	g.Expires = time.Time{}
	if tokens.ExpiresIn > 0 {
		g.Expires = s.o.Clock().UTC().Add(tokens.ExpiresIn)
	}
	return nil
}

func (s *Service) DisconnectOAuth(ctx context.Context, user, id string) (bool, error) {
	c, sec, err := s.login(ctx, user, id)
	if err != nil {
		return false, err
	}
	grant := sec.OAuth.Grant
	sec.OAuth.Pending = nil
	sec.OAuth.Grant = nil
	sec.OAuth.Reason = ""
	if _, err = s.saveLogin(ctx, c, sec, true); err != nil {
		return false, err
	}
	return s.revoke(ctx, grant), nil
}

func (s *Service) revoke(ctx context.Context, g *oauthGrant) bool {
	if g == nil || g.Provider.RevokeURL == "" {
		return false
	}
	client := oauthtoken.Client{HTTP: s.oauthHTTP()}
	defer client.HTTP.CloseIdleConnections()
	token, hint := g.Refresh, "refresh_token"
	if token == "" {
		token, hint = g.Access, "access_token"
	}
	return client.RevokeAt(ctx, g.Provider.RevokeURL, contract.OAuthClientAuthNone, oauthtoken.Credentials{ID: g.Provider.ClientID}, token, hint) == nil
}
