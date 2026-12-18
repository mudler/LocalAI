// SPDX-License-Identifier: MIT

// Package mcpauth authenticates requests to remote MCP servers. The caller
// chooses the network policy and the provider owns the credential lifecycle.
package mcpauth

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"maps"
	"net/http"
	"net/url"
	"strings"
	"sync"

	"github.com/modelcontextprotocol/go-sdk/oauthex"
)

// TokenProvider supplies a nonempty bearer token or fails the request.
type TokenProvider interface {
	Token(context.Context) (string, error)
}

// Refreshable replaces a rejected access token. Concurrent callers may
// already have replaced it, so providers compare before refreshing.
type Refreshable interface {
	TokenProvider
	Refresh(ctx context.Context, rejected string) (string, error)
}

// Static holds a fixed bearer credential.
type Static string

func (s Static) Token(context.Context) (string, error) { return string(s), nil }

// Config binds credentials to one server origin. ExactResource also binds
// the path for grants issued to a particular MCP resource. Legacy SSE uses
// a separate message endpoint on the same origin.
type Config struct {
	Endpoint      string
	ExactResource bool
	Provider      TokenProvider
	Headers       map[string]string
}

type Transport struct {
	base   http.RoundTripper
	origin *url.URL
	config Config

	mu                sync.Mutex
	current, previous string
}

func NewTransport(base http.RoundTripper, c Config) (*Transport, error) {
	u, err := url.Parse(c.Endpoint)
	if err != nil || u.Hostname() == "" || (u.Scheme != "https" && u.Scheme != "http") || base == nil {
		return nil, errors.New("invalid MCP HTTP transport or endpoint")
	}
	c.Headers = maps.Clone(c.Headers)
	return &Transport{base: base, origin: u, config: c}, nil
}

// Secrets includes the previous bearer token for responses still in flight
// when an OAuth provider rotates credentials.
func (t *Transport) Secrets() []string {
	t.mu.Lock()
	defer t.mu.Unlock()
	return []string{t.current, t.previous}
}

func (t *Transport) send(r *http.Request, token string) (*http.Response, error) {
	if token == "" && t.config.Provider != nil {
		return reject(r, errors.New("MCP token provider returned an empty credential"))
	}
	out := r.Clone(r.Context())
	if token != "" {
		t.mu.Lock()
		if t.current != token {
			t.previous, t.current = t.current, token
		}
		t.mu.Unlock()
		out.Header.Set("Authorization", "Bearer "+token)
	}
	for name, value := range t.config.Headers {
		out.Header.Set(name, value)
	}
	return t.base.RoundTrip(out)
}

func reject(r *http.Request, err error) (*http.Response, error) {
	if r.Body != nil {
		_ = r.Body.Close()
	}
	return nil, err
}

func (t *Transport) RoundTrip(r *http.Request) (*http.Response, error) {
	if t.config.ExactResource && r.URL.String() != t.config.Endpoint {
		return reject(r, errors.New("OAuth request outside the MCP resource"))
	}
	if !strings.EqualFold(r.URL.Scheme, t.origin.Scheme) || !strings.EqualFold(r.URL.Host, t.origin.Host) {
		// A public connector may follow redirects. Never attach its credentials
		// or custom headers to a different origin.
		return t.base.RoundTrip(r)
	}

	provider := t.config.Provider
	if provider == nil {
		return t.send(r, "")
	}
	token, err := provider.Token(r.Context())
	if err != nil {
		return reject(r, err)
	}
	res, err := t.send(r, token)
	renewable, ok := provider.(Refreshable)
	if err != nil || !ok {
		return res, err
	}
	if res.StatusCode == http.StatusForbidden && Challenge(res.Header)["error"] == "insufficient_scope" {
		_ = res.Body.Close()
		return nil, errors.New("403 insufficient OAuth scope, review the MCP server permissions")
	}
	if res.StatusCode != http.StatusUnauthorized {
		return res, nil
	}
	_ = res.Body.Close()

	fresh, err := renewable.Refresh(r.Context(), token)
	if err != nil {
		return nil, err
	}
	// Renew for the next call even when the failed operation is unsafe to replay.
	retry := r.Clone(r.Context())
	if r.Method != http.MethodGet && r.Method != http.MethodHead || r.Body != nil && r.Body != http.NoBody {
		body, ok := safeRetryBody(r)
		if !ok {
			return nil, errors.New("401 OAuth access renewed, retry the request")
		}
		retry.Body = body
	}
	return t.send(retry, fresh)
}

// Streamable HTTP uses POST even for discovery and read-only methods.
func safeRetryBody(req *http.Request) (io.ReadCloser, bool) {
	if req.Method != http.MethodPost || req.GetBody == nil || req.ContentLength > 64<<10 {
		return nil, false
	}
	body, err := req.GetBody()
	if err != nil {
		return nil, false
	}
	defer func() { _ = body.Close() }()
	var rpc struct {
		Method string `json:"method"`
	}
	data, err := io.ReadAll(io.LimitReader(body, (64<<10)+1))
	if err != nil || len(data) > 64<<10 || json.Unmarshal(data, &rpc) != nil {
		return nil, false
	}
	switch rpc.Method {
	case "initialize", "notifications/initialized", "tools/list", "prompts/list", "resources/list", "resources/read", "prompts/get", "ping":
		return io.NopCloser(bytes.NewReader(data)), true
	}
	return nil, false
}

// Challenge returns the first Bearer challenge parameters.
func Challenge(h http.Header) map[string]string {
	challenges, _ := oauthex.ParseWWWAuthenticate(h.Values("WWW-Authenticate"))
	for _, ch := range challenges {
		if ch.Scheme == "bearer" {
			return ch.Params
		}
	}
	return nil
}
