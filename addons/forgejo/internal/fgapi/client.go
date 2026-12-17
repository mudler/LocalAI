// SPDX-License-Identifier: MIT

// Package fgapi is the part of the Forgejo REST API (/api/v1) that the Forgejo
// add-on uses. The instance address is not fixed: it is the address the person
// gave the connection, which the host hands over with each call. No address
// comes from a model, and the add-on checks the one it gets (ParseBase).
//
// The token is passed to each call by the caller and is never stored. It
// leaves this package only in the Authorization header, and an error built
// here never holds it.
package fgapi

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/mudler/LocalAI/pkg/addons/contract"
	"github.com/mudler/LocalAI/pkg/httpclient"
)

// MaxBody bounds one answer read in memory.
const MaxBody = 16 << 20

const defaultWait = 60

// Errors of a call. None of them holds the token or the text of the answer.
var (
	ErrBadAddress   = errors.New("the Forgejo address must be https://host[:port][/prefix], or http on a local network address")
	ErrUnauthorized = errors.New("forgejo refused the token")
	ErrForbidden    = errors.New("the token has no permission for this")
	ErrNotFound     = errors.New("not found or the token cannot see it")
	ErrInvalid      = errors.New("forgejo refused the request")
	ErrUnavailable  = errors.New("forgejo is not reachable now")
	ErrUnreadable   = errors.New("forgejo accepted the change but its answer was not readable")
	ErrTooLarge     = errors.New("the answer of forgejo is too large")
)

// StatusError is a refusal with the status it answered. It wraps one of the
// errors above and holds no text of the answer.
type StatusError struct {
	Status int
	Err    error
}

func (e *StatusError) Error() string { return e.Err.Error() }
func (e *StatusError) Unwrap() error { return e.Err }

// StatusOf returns the HTTP status of a refusal, or 0.
func StatusOf(err error) int {
	var se *StatusError
	if errors.As(err, &se) {
		return se.Status
	}
	return 0
}

// Base is a checked instance address, as scheme://host:port[/prefix].
type Base string

// ParseBase checks the address of a connection: https, or http on a local
// network address only; a host, no credentials, no query, no fragment. A path
// prefix is kept for an instance behind a reverse proxy. A trailing /api/v1 is
// dropped.
func ParseBase(raw string) (Base, error) {
	raw = strings.TrimSpace(raw)
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" || u.Opaque != "" || strings.ContainsAny(raw, "#?") {
		return "", ErrBadAddress
	}
	scheme := strings.ToLower(u.Scheme)
	if scheme != "http" && scheme != "https" {
		return "", ErrBadAddress
	}
	host := strings.ToLower(u.Hostname())
	if host == "" {
		return "", ErrBadAddress
	}
	port := u.Port()
	if port == "" {
		port = map[string]string{"http": "80", "https": "443"}[scheme]
	}
	if ip, err := netip.ParseAddr(host); err == nil {
		if ip.IsUnspecified() || ip.IsMulticast() || ip.IsLinkLocalUnicast() {
			return "", ErrBadAddress
		}
		if scheme == "http" && !(ip.IsPrivate() || ip.IsLoopback()) {
			return "", ErrBadAddress
		}
	} else if scheme == "http" && !localName(host) {
		return "", ErrBadAddress
	}
	path := strings.TrimRight(u.EscapedPath(), "/")
	path = strings.TrimSuffix(path, "/api/v1")
	if strings.Contains(path, "..") || strings.Contains(path, `\`) {
		return "", ErrBadAddress
	}
	return Base(scheme + "://" + net.JoinHostPort(host, port) + path), nil
}

func localName(h string) bool {
	if !strings.Contains(h, ".") {
		return true
	}
	for _, s := range []string{".local", ".lan", ".home", ".internal", ".home.arpa", ".localdomain"} {
		if strings.HasSuffix(h, s) {
			return true
		}
	}
	return false
}

// Client calls the API. Use New.
type Client struct {
	// RoundTripper replaces the transport; a test sets it.
	RoundTripper http.RoundTripper
	// Timeout bounds one call. Zero: 30 seconds.
	Timeout time.Duration
	Now     func() time.Time

	once sync.Once
	http *http.Client
}

// New returns a client.
func New() *Client { return &Client{} }

func (c *Client) httpClient() *http.Client {
	c.once.Do(func() {
		rt := c.RoundTripper
		if rt == nil {
			tr := httpclient.HardenedTransport()
			// The instance is reached directly: a proxy would see the token.
			tr.Proxy = nil
			rt = tr
		}
		t := c.Timeout
		if t <= 0 {
			t = 30 * time.Second
		}
		c.http = httpclient.NewWithTimeout(t, httpclient.WithTransport(rt))
	})
	return c.http
}

// Response is the part of an answer a caller needs besides the body.
type Response struct {
	Status int
	Header http.Header
	Body   []byte
}

// Total is the X-Total-Count header, or -1.
func (r Response) Total() int {
	if n, err := strconv.Atoi(r.Header.Get("X-Total-Count")); err == nil {
		return n
	}
	return -1
}

// NextPage reports whether the Link header offers a next page.
func (r Response) NextPage() bool {
	return strings.Contains(r.Header.Get("Link"), `rel="next"`)
}

// Get calls a path below /api/v1. accept empty means JSON.
func (c *Client) Get(ctx context.Context, base Base, token, path string, q url.Values, accept string) (Response, error) {
	return c.do(ctx, http.MethodGet, base, token, path, q, accept, nil)
}

// GetJSON is Get with the body decoded into v.
func (c *Client) GetJSON(ctx context.Context, base Base, token, path string, q url.Values, v any) (Response, error) {
	r, err := c.Get(ctx, base, token, path, q, "")
	if err != nil {
		return r, err
	}
	if json.Unmarshal(r.Body, v) != nil {
		return r, ErrUnavailable
	}
	return r, nil
}

// SendJSON calls a path with a changing method. A change is never repeated
// here; the caller decides.
func (c *Client) SendJSON(ctx context.Context, method string, base Base, token, path string, body, v any) (Response, error) {
	raw, err := json.Marshal(body)
	if err != nil {
		return Response{}, ErrInvalid
	}
	r, err := c.do(ctx, method, base, token, path, nil, "", raw)
	if err != nil {
		return r, err
	}
	if v != nil && json.Unmarshal(r.Body, v) != nil {
		return r, ErrUnreadable
	}
	return r, nil
}

func (c *Client) do(ctx context.Context, method string, base Base, token, path string, q url.Values, accept string, payload []byte) (Response, error) {
	if token == "" {
		return Response{}, ErrUnauthorized
	}
	if _, err := ParseBase(string(base)); err != nil {
		return Response{}, err
	}
	u := string(base) + "/api/v1" + path
	if len(q) > 0 {
		u += "?" + q.Encode()
	}
	var rd io.Reader
	if payload != nil {
		rd = bytes.NewReader(payload)
	}
	req, err := http.NewRequestWithContext(ctx, method, u, rd)
	if err != nil {
		return Response{}, ErrInvalid
	}
	if payload != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if accept == "" {
		accept = "application/json"
	}
	req.Header.Set("Accept", accept)
	req.Header.Set("Authorization", "token "+token)
	req.Header.Set("User-Agent", "LocalAI-forgejo-addon")
	resp, err := c.httpClient().Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return Response{}, ctx.Err()
		}
		return Response{}, ErrUnavailable
	}
	defer func() { _ = resp.Body.Close() }()
	body, err := io.ReadAll(io.LimitReader(resp.Body, MaxBody+1))
	if err != nil {
		return Response{}, ErrUnavailable
	}
	if len(body) > MaxBody {
		return Response{}, ErrTooLarge
	}
	out := Response{Status: resp.StatusCode, Header: resp.Header, Body: body}
	if resp.StatusCode >= 200 && resp.StatusCode < 300 {
		return out, nil
	}
	return out, c.failure(resp.StatusCode, resp.Header)
}

func (c *Client) failure(status int, h http.Header) error {
	switch status {
	case http.StatusUnauthorized:
		return &StatusError{Status: status, Err: ErrUnauthorized}
	case http.StatusTooManyRequests:
		wait := defaultWait
		if n, err := strconv.Atoi(strings.TrimSpace(h.Get("Retry-After"))); err == nil {
			wait = min(max(n, 1), contract.MaxRetryAfter)
		}
		return &contract.ErrRateLimited{RetryAfter: wait}
	case http.StatusForbidden:
		return &StatusError{Status: status, Err: ErrForbidden}
	case http.StatusNotFound, http.StatusGone:
		return &StatusError{Status: status, Err: ErrNotFound}
	}
	if status >= 500 {
		return ErrUnavailable
	}
	return &StatusError{Status: status, Err: ErrInvalid}
}

// Describe is a fixed sentence for an error of this package.
func Describe(err error) string {
	for _, e := range []error{ErrBadAddress, ErrUnauthorized, ErrForbidden, ErrNotFound, ErrInvalid, ErrTooLarge} {
		if errors.Is(err, e) {
			return e.Error()
		}
	}
	return ErrUnavailable.Error()
}
