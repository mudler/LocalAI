// SPDX-License-Identifier: MIT
package mcpconns

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/modelcontextprotocol/go-sdk/oauthex"
	"github.com/mudler/LocalAI/pkg/addons/contract"
	"github.com/mudler/LocalAI/pkg/httpclient"
	"github.com/mudler/LocalAI/pkg/mcpauth"
	"github.com/mudler/LocalAI/pkg/mcptransport"
	"github.com/mudler/LocalAI/pkg/web/safehttp"
)

// All endpoints, including those learned from a remote server, get the
// connector's dial-time address policy. Never follow a token POST redirect.
func (s *Service) guardedTransport() http.RoundTripper {
	guard := safehttp.NewGuard(safehttp.GuardPolicy{AllowPrivate: s.o.AllowPrivate(), DenyAddrs: s.o.DenyAddrs}, nil)
	t := httpclient.HardenedTransport()
	t.Proxy = nil
	t.DialContext = guard.DialContext
	return t
}

func (s *Service) oauthHTTP() *http.Client {
	return httpclient.NewWithTimeout(15*time.Second, httpclient.WithTransport(s.guardedTransport()))
}

func secureEndpoint(raw string) bool {
	if len(raw) > MaxValueBytes || strings.ContainsAny(raw, "#\\ ") || CheckURL(raw, false) != nil {
		return false
	}
	u, err := url.Parse(raw)
	return err == nil && (u.Scheme == "https" || u.Hostname() == "localhost" || net.ParseIP(u.Hostname()).IsLoopback())
}

func supportsOAuth(c Connector) bool {
	return c.Transport == TransportHTTP && secureEndpoint(c.URL) && !strings.Contains(c.URL, "?")
}

// Reuse the failed initialization's challenge. A timeout, TLS failure or
// arbitrary message from the server must never trigger browser sign-in.
func (s *Service) oauthAvailable(ctx context.Context, c Connector, failure error) bool {
	var authErr *mcptransport.AuthError
	if !errors.As(failure, &authErr) || !supportsOAuth(c) {
		return false
	}
	ctx, cancel := context.WithTimeout(ctx, s.o.ConnectTimeout)
	defer cancel()
	hc := s.oauthHTTP()
	defer hc.CloseIdleConnections()
	u, _ := url.Parse(c.URL)
	meta, _, err := lookupResource(ctx, hc, c.URL, u, mcpauth.Challenge(authErr.Challenge))
	return err == nil && secureEndpoint(meta.AuthorizationServers[0])
}

func resourceMetadata(ctx context.Context, hc *http.Client, resource string) (*oauthex.ProtectedResourceMetadata, string, error) {
	// An unauthenticated initialize obtains the server's least-privilege challenge.
	const initBody = `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-11-25","capabilities":{},"clientInfo":{"name":"LocalAI","version":"1"}}}`
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, resource, strings.NewReader(initBody))
	if err != nil {
		return nil, "", bad("invalid MCP URL")
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/event-stream")
	res, err := hc.Do(req)
	if err != nil {
		return nil, "", bad("could not reach the MCP server for OAuth discovery")
	}
	_ = res.Body.Close()
	var params map[string]string
	if res.StatusCode == http.StatusUnauthorized || res.StatusCode == http.StatusForbidden {
		params = mcpauth.Challenge(res.Header)
	}

	return lookupResource(ctx, hc, resource, req.URL, params)
}

func lookupResource(ctx context.Context, hc *http.Client, resource string, u *url.URL, params map[string]string) (*oauthex.ProtectedResourceMetadata, string, error) {
	base := u.Scheme + "://" + u.Host + "/.well-known/oauth-protected-resource"
	locations := []string{base + u.EscapedPath(), base}
	if advertised := params["resource_metadata"]; advertised != "" {
		locations = []string{advertised}
	}
	for _, location := range slices.Compact(locations) {
		if !secureEndpoint(location) {
			continue
		}
		meta, err := oauthex.GetProtectedResourceMetadata(ctx, location, resource, hc)
		if err == nil && len(meta.AuthorizationServers) > 0 {
			return meta, params["scope"], nil
		}
	}
	return nil, "", bad("the MCP server did not provide matching OAuth resource metadata")
}

// defaultScopes keeps the challenge's requested permissions ahead of the
// resource's full list. An issuer can also serve unrelated resources.
func defaultScopes(meta *oauthex.ProtectedResourceMetadata, challenge string) []string {
	if requested := strings.Fields(challenge); len(requested) > 0 {
		// Ask for renewal without adding unrelated optional permissions.
		if slices.Contains(meta.ScopesSupported, "offline_access") && !slices.Contains(requested, "offline_access") {
			requested = append(requested, "offline_access")
		}
		return requested
	}
	return meta.ScopesSupported
}

type issuerMetadata struct {
	oauthex.AuthServerMeta
	RequireIssuer bool `json:"authorization_response_iss_parameter_supported"`
}

type registrationResponse struct {
	ClientID string `json:"client_id"`
	Method   string `json:"token_endpoint_auth_method"`
	Error    string `json:"error"`
}

// Limit both discovery and registration answers. Provider errors can contain
// credentials and never become API errors.
func metadataJSON(ctx context.Context, hc *http.Client, endpoint string, body, answer any) int {
	if !secureEndpoint(endpoint) {
		return 0
	}
	method := http.MethodGet
	var reader io.Reader
	if body != nil {
		method = http.MethodPost
		data, err := json.Marshal(body)
		if err != nil {
			return 0
		}
		reader = bytes.NewReader(data)
	}
	req, err := http.NewRequestWithContext(ctx, method, endpoint, reader)
	if err != nil {
		return 0
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	req.Header.Set("Accept", "application/json")
	resp, err := hc.Do(req)
	if err != nil {
		return 0
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		if result, ok := answer.(*registrationResponse); ok && resp.StatusCode == http.StatusBadRequest {
			// Only use known error codes. Descriptions can echo credentials.
			_ = json.NewDecoder(io.LimitReader(resp.Body, 16<<10)).Decode(result)
		}
		return resp.StatusCode
	}
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20+1))
	if err != nil || len(raw) > 1<<20 || json.Unmarshal(raw, answer) != nil {
		return 0
	}
	return resp.StatusCode
}

func discoverIssuer(ctx context.Context, hc *http.Client, issuer string) (issuerMetadata, error) {
	var m issuerMetadata
	if !secureEndpoint(issuer) || strings.Contains(issuer, "?") {
		return m, bad("invalid OAuth issuer")
	}
	u, _ := url.Parse(issuer)
	base := u.Scheme + "://" + u.Host
	path := strings.TrimSuffix(u.EscapedPath(), "/")
	const oidc = "/.well-known/openid-configuration"
	for _, endpoint := range slices.Compact([]string{base + "/.well-known/oauth-authorization-server" + path, base + oidc + path, base + path + oidc}) {
		status := metadataJSON(ctx, hc, endpoint, nil, &m)
		if status == 404 {
			continue
		}
		if status != 200 || m.Issuer != issuer || !secureEndpoint(m.AuthorizationEndpoint) ||
			!secureEndpoint(m.TokenEndpoint) || (m.RevocationEndpoint != "" && !secureEndpoint(m.RevocationEndpoint)) {
			break
		}
		return m, nil
	}
	return m, bad("could not verify OAuth authorization server metadata")
}

// ClientMetadata is shared by the public client document and dynamic registration.
func ClientMetadata(callback string) oauthex.ClientRegistrationMetadata {
	return oauthex.ClientRegistrationMetadata{
		ClientName: "LocalAI", RedirectURIs: []string{callback},
		TokenEndpointAuthMethod: "none", ResponseTypes: []string{"code"},
		GrantTypes: []string{"authorization_code", "refresh_token"},
	}
}

type oauthProvider struct {
	RegistrationScope                                         string
	Issuer, TokenURL, RevokeURL, ClientID, Callback, Resource string
	RequireIssuer                                             bool
}

func (s *Service) discover(ctx context.Context, c Connector, o *oauthSecrets, callback, document string) (oauthProvider, string, []string, error) {
	var p oauthProvider
	hc := s.oauthHTTP()
	defer hc.CloseIdleConnections()
	meta, scope, err := resourceMetadata(ctx, hc, c.URL)
	if err != nil {
		return p, "", nil, err
	}
	m, err := discoverIssuer(ctx, hc, meta.AuthorizationServers[0])
	if err != nil {
		return p, "", nil, err
	}

	if !slices.Contains(m.CodeChallengeMethodsSupported, "S256") {
		return p, "", nil, bad("OAuth requires PKCE with S256")
	}
	scopes := defaultScopes(meta, scope)
	if o.Scopes != "" {
		scopes = strings.Fields(o.Scopes)
	}
	if !validScopes(scopes) {
		return p, "", nil, bad("invalid OAuth scopes")
	}
	p = oauthProvider{
		Issuer: m.Issuer, RequireIssuer: m.RequireIssuer,
		TokenURL: m.TokenEndpoint, RevokeURL: m.RevocationEndpoint,
		ClientID: o.ClientID, Callback: callback, Resource: c.URL,
	}
	// A private LocalAI deployment can register outbound even when the
	// provider cannot fetch its HTTPS client metadata document.
	if p.ClientID == "" {
		p.RegistrationScope = strings.Join(scopes, " ")
		switch {
		case o.Registered != nil && o.Registered.Issuer == p.Issuer && o.Registered.Callback == callback && o.Registered.RegistrationScope == p.RegistrationScope:
			p.ClientID = o.Registered.ClientID
		case secureEndpoint(m.RegistrationEndpoint):
			registration := ClientMetadata(callback)
			registration.Scope = p.RegistrationScope
			var result registrationResponse
			status := metadataJSON(ctx, hc, m.RegistrationEndpoint, registration, &result)
			if status == 0 {
				return p, "", nil, bad("could not reach the OAuth registration endpoint or read its response")
			}
			if status != 201 && status != 200 {
				switch result.Error {
				case "invalid_redirect_uri":
					if o.LoopbackCallback {
						return p, "", nil, bad("OAuth provider rejected the loopback callback URL %s (invalid_redirect_uri). Check whether the provider accepts localhost callbacks.", callback)
					}
					return p, "", nil, bad("OAuth provider rejected the callback URL %s (invalid_redirect_uri). Check the LocalAI base URL. If it is correct, try enabling “Use a loopback callback” under OAuth 2.0 or register the web callback manually and enter the public client ID.", callback)
				case "invalid_scope":
					return p, "", nil, bad("OAuth provider rejected the requested scopes (invalid_scope). Use Discover settings to check supported scopes.")
				}
				return p, "", nil, bad("OAuth client registration failed (HTTP %d), check the requested scopes and callback URL", status)
			}
			if result.Method != "" && result.Method != "none" {
				return p, "", nil, bad("OAuth provider requires client authentication, enter a registered public client ID")
			}
			if result.ClientID == "" || len(result.ClientID) > MaxValueBytes || !contract.GraphicASCII(result.ClientID) {
				return p, "", nil, bad("OAuth provider did not return a valid client ID")
			}
			p.ClientID = result.ClientID
			o.Registered = &p
		case m.ClientIDMetadataDocumentSupported && strings.HasPrefix(document, "https://"):
			p.ClientID = document
		default:
			return p, "", nil, bad("register a public OAuth client with callback %s and enter its client ID", callback)
		}
	}
	return p, m.AuthorizationEndpoint, scopes, nil
}

func validScopes(scopes []string) bool {
	if len(scopes) > contract.MaxGrantedScopes {
		return false
	}
	for _, scope := range scopes {
		if !contract.ValidScopeToken(scope) {
			return false
		}
	}
	return true
}
