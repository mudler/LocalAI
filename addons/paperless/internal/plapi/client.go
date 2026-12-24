// SPDX-License-Identifier: MIT

// Package plapi is the part of the Paperless-ngx REST API that the Paperless
// add-on reads. It talks to one server only: the one the person put on the
// list of the connection. The address never comes from a model. A model can
// name only the connection's own server (the host checks that against the
// list), and every path is built here from fixed segments.
//
// The API token is passed to each call by the caller and is never stored. It
// leaves this package only in the Authorization header ("Token <token>"),
// never in the address, and an error built here never holds it. There is one
// token per call and no other: a refused token is an error, never a reason to
// try something else.
//
// Redirects are refused, so a server cannot send the token to another host.
// Every request asks for one fixed version of the API, so an update of
// Paperless cannot change the format of the answers without notice.
package plapi

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/mudler/LocalAI/pkg/addons/contract"
	"github.com/mudler/LocalAI/pkg/httpclient"
)

// APIVersion is the version of the Paperless-ngx REST API the add-on asks
// for. Paperless-ngx 3.5 accepts 9 and 10 and answers 10 by default
// (REST_FRAMEWORK ALLOWED_VERSIONS in src/paperless/settings); 9 is the one it
// drops first.
const APIVersion = "10"

// Accept is the Accept header of every request.
const Accept = "application/json; version=" + APIVersion

// MaxBody bounds one answer read in memory. A larger answer is an error, not a
// cut document.
const MaxBody = 8 << 20

// defaultWait is how long a limit with no stated end lasts, in seconds.
const defaultWait = 30

// Errors of a call. None of them holds the token or the text of the answer.
var (
	// ErrUnauthorized means Paperless refused the token (401).
	ErrUnauthorized = errors.New("the Paperless server refused the API token")
	// ErrForbidden means the account of the token may not do this (403).
	ErrForbidden = errors.New("the Paperless account of this token has no permission for this")
	// ErrNotFound means the thing does not exist or the account cannot see it (404).
	ErrNotFound = errors.New("not found, or the Paperless account of this token cannot see it")
	// ErrVersion means the server does not speak the API version the add-on asks for (406).
	ErrVersion = errors.New("the server does not accept version " + APIVersion + " of the Paperless-ngx API")
	// ErrInvalid means the server could not process the request (other 4xx).
	ErrInvalid = errors.New("the Paperless server refused the request")
	// ErrUnavailable means a failure on the way or on the server.
	ErrUnavailable = errors.New("the Paperless server is not reachable now")
	// ErrRedirect means the server answered with a redirect, which is refused.
	ErrRedirect = errors.New("the server answered with a redirect, which the add-on does not follow; use the address Paperless itself answers on")
	// ErrCertificate means the certificate of the server is not trusted.
	ErrCertificate = errors.New("the certificate of the Paperless server is not trusted")
	// ErrTooLarge means an answer above MaxBody.
	ErrTooLarge = errors.New("the answer of the server is too large")
)

// Server is the one server of a connection.
type Server struct {
	// Base is scheme://host[:port][/prefix] with no trailing slash, no user
	// information, no query and no fragment.
	Base *url.URL
}

// ParseServer reads the address a person put on the list of a connection:
// http or https, a host, an optional port and path prefix. Anything else is
// refused.
func ParseServer(key string) (Server, error) {
	key = strings.TrimSpace(key)
	u, err := url.Parse(key)
	if err != nil || key == "" {
		return Server{}, errors.New("the server address is not a valid URL")
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		return Server{}, errors.New("the server address must start with http:// or https://")
	}
	if u.Host == "" || u.Hostname() == "" || u.User != nil || u.RawQuery != "" || u.ForceQuery || u.Opaque != "" ||
		u.Fragment != "" || strings.Contains(key, "#") {
		return Server{}, errors.New("the server address is a host with an optional port and path, with no user name, password, query or fragment")
	}
	for _, r := range key {
		if r < 0x20 || r == 0x7f || r == '\\' || r == ' ' {
			return Server{}, errors.New("the server address has a character that is not allowed")
		}
	}
	if p := u.EscapedPath(); strings.Contains(p, "..") || strings.Contains(p, "//") || strings.Contains(p, "%") {
		return Server{}, errors.New("the server address path is not valid")
	}
	b := *u
	b.Path = strings.TrimRight(b.Path, "/")
	b.RawPath = ""
	return Server{Base: &b}, nil
}

// DocumentLink is the address of a document in the Paperless web UI, for the
// person to open. It is built from the server of the connection and the number
// of the document only.
func (s Server) DocumentLink(id int) string {
	if s.Base == nil || id < 1 {
		return ""
	}
	return s.Base.JoinPath("documents", strconv.Itoa(id), "details").String()
}

// Client calls the API. The zero value is ready.
type Client struct {
	once sync.Once
	http *http.Client
}

// New returns a client.
func New() *Client { return &Client{} }

func (c *Client) client() *http.Client {
	c.once.Do(func() {
		tr := httpclient.HardenedTransport()
		// The add-on talks to the configured server directly, never through a
		// proxy of the environment.
		tr.Proxy = nil
		if tr.TLSClientConfig == nil {
			tr.TLSClientConfig = &tls.Config{MinVersion: tls.VersionTLS12}
		}
		// httpclient refuses every redirect (NoRedirect) unless asked otherwise.
		c.http = httpclient.NewWithTimeout(25*time.Second, httpclient.WithTransport(tr))
	})
	return c.http
}

// ValidToken reports whether token can be sent in a header at all.
func ValidToken(token string) bool {
	if token == "" || len(token) > contract.MaxCredentialBytes {
		return false
	}
	for _, r := range token {
		if r < 0x21 || r == 0x7f || r == '"' || r == '\\' {
			return false
		}
	}
	return true
}

func validSegment(s string) bool {
	if s == "" || s == "." || s == ".." || len(s) > 100 {
		return false
	}
	return !strings.ContainsAny(s, "/\\?#%\x00") && !strings.ContainsFunc(s, func(r rune) bool { return r < 0x20 || r == 0x7f })
}

// GetJSON calls GET <base>/api/<path...>/ with the token and decodes the body
// into v. A non-2xx answer is an error from the list above, or a
// *contract.ErrRateLimited.
func (c *Client) GetJSON(ctx context.Context, srv Server, token string, path []string, query url.Values, v any) error {
	if srv.Base == nil {
		return ErrInvalid
	}
	if !ValidToken(token) {
		return ErrUnauthorized
	}
	elems := []string{"api"}
	for _, s := range path {
		if !validSegment(s) {
			return ErrInvalid
		}
		elems = append(elems, s)
	}
	u := *srv.Base.JoinPath(elems...)
	// Paperless routes end with a slash; without it Django answers a redirect.
	u.Path += "/"
	if len(query) > 0 {
		u.RawQuery = query.Encode()
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if err != nil {
		return ErrInvalid
	}
	// The request goes to the host of the connection and to no other.
	if !strings.EqualFold(req.URL.Host, srv.Base.Host) || req.URL.Scheme != srv.Base.Scheme {
		return ErrInvalid
	}
	req.Header.Set("Accept", Accept)
	req.Header.Set("User-Agent", "LocalAI-paperless-addon")
	req.Header.Set("Authorization", "Token "+token)
	resp, err := c.client().Do(req)
	if err != nil {
		return classify(ctx, err)
	}
	defer func() { _ = resp.Body.Close() }()
	body, err := io.ReadAll(io.LimitReader(resp.Body, MaxBody+1))
	if err != nil {
		return ErrUnavailable
	}
	if len(body) > MaxBody {
		return ErrTooLarge
	}
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		return failure(resp.StatusCode, resp.Header)
	}
	if json.Unmarshal(body, v) != nil {
		return ErrUnavailable
	}
	return nil
}

// classify maps a transport error to one of the errors above. The text of the
// transport error names the address, so it is dropped.
func classify(ctx context.Context, err error) error {
	if ctx.Err() != nil {
		return ctx.Err()
	}
	var unknown x509.UnknownAuthorityError
	var invalid x509.CertificateInvalidError
	var host x509.HostnameError
	var cv *tls.CertificateVerificationError
	switch {
	case errors.Is(err, httpclient.ErrRedirectBlocked):
		return ErrRedirect
	case errors.As(err, &unknown), errors.As(err, &invalid), errors.As(err, &host), errors.As(err, &cv):
		return ErrCertificate
	}
	return ErrUnavailable
}

func failure(status int, h http.Header) error {
	switch status {
	case http.StatusUnauthorized:
		return ErrUnauthorized
	case http.StatusForbidden:
		return ErrForbidden
	case http.StatusNotFound, http.StatusGone:
		return ErrNotFound
	case http.StatusNotAcceptable:
		return ErrVersion
	case http.StatusTooManyRequests, http.StatusServiceUnavailable:
		wait := defaultWait
		if n, err := strconv.Atoi(strings.TrimSpace(h.Get("Retry-After"))); err == nil {
			wait = n
		}
		if status == http.StatusTooManyRequests || h.Get("Retry-After") != "" {
			return &contract.ErrRateLimited{RetryAfter: min(max(wait, 1), contract.MaxRetryAfter)}
		}
		return ErrUnavailable
	case http.StatusMovedPermanently, http.StatusFound, http.StatusSeeOther, http.StatusTemporaryRedirect, http.StatusPermanentRedirect:
		return ErrRedirect
	}
	if status >= 500 {
		return ErrUnavailable
	}
	return ErrInvalid
}

// StatusOf is the HTTP status behind an error of this package, or 0.
func StatusOf(err error) int {
	switch {
	case errors.Is(err, ErrUnauthorized):
		return http.StatusUnauthorized
	case errors.Is(err, ErrForbidden):
		return http.StatusForbidden
	case errors.Is(err, ErrNotFound):
		return http.StatusNotFound
	case errors.Is(err, ErrVersion):
		return http.StatusNotAcceptable
	}
	return 0
}

// Describe is a fixed sentence for an error of this package, for a log line or
// a refusal. It exists so no caller formats the error of a transport.
func Describe(err error) string {
	for _, e := range []error{ErrUnauthorized, ErrForbidden, ErrNotFound, ErrVersion, ErrInvalid, ErrRedirect, ErrCertificate, ErrTooLarge} {
		if errors.Is(err, e) {
			return e.Error()
		}
	}
	return ErrUnavailable.Error()
}
