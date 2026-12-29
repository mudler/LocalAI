// SPDX-License-Identifier: MIT
package ncapi

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"crypto/tls"
	"crypto/x509"
	"encoding/hex"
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

// MaxBody bounds one answer read in memory. A larger answer is an error.
const MaxBody = 1 << 20

const defaultWait = 30

// UserAgent is what Nextcloud lists as the name of the device in the app
// passwords of the person, so they know what they approved and can revoke it.
const UserAgent = "LocalAI Nextcloud add-on"

// Errors of a call. None of them holds a token, a password or the text of an
// answer.
var (
	ErrNotFound     = errors.New("not found")
	ErrInvalid      = errors.New("the server refused the request")
	ErrUnavailable  = errors.New("the server is not reachable now")
	ErrRedirect     = errors.New("the server answered with a redirect, which the add-on does not follow")
	ErrCertificate  = errors.New("the certificate of the server is not trusted; for a self-signed certificate, add its SHA-256 fingerprint to the server address")
	ErrPin          = errors.New("the certificate of the server is not the pinned one")
	ErrTooLarge     = errors.New("the answer of the server is too large")
	ErrNotNextcloud = errors.New("the server did not answer like Nextcloud Login Flow v2; check the address and that Nextcloud is a current version")
)

// Client calls the API. The zero value is ready.
type Client struct {
	mu      sync.Mutex
	clients map[string]*http.Client
}

// New returns a client.
func New() *Client { return &Client{} }

func (c *Client) client(pin string) *http.Client {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.clients == nil {
		c.clients = map[string]*http.Client{}
	}
	if h, ok := c.clients[pin]; ok {
		return h
	}
	tr := httpclient.HardenedTransport()
	// The add-on talks to the configured server directly, never through a
	// proxy of the environment.
	tr.Proxy = nil
	if pin != "" {
		want, _ := hex.DecodeString(pin)
		tr.TLSClientConfig = &tls.Config{
			MinVersion:         tls.VersionTLS12,
			InsecureSkipVerify: true, //nolint:gosec // replaced by the fingerprint check in VerifyConnection
			VerifyConnection: func(cs tls.ConnectionState) error {
				if len(cs.PeerCertificates) == 0 {
					return ErrPin
				}
				sum := sha256.Sum256(cs.PeerCertificates[0].Raw)
				if subtle.ConstantTimeCompare(sum[:], want) != 1 {
					return ErrPin
				}
				return nil
			},
		}
	}
	h := httpclient.NewWithTimeout(30*time.Second, httpclient.WithTransport(tr))
	c.clients[pin] = h
	return h
}

// Response is the part of an answer a caller needs.
type Response struct {
	Status int
	Header http.Header
	Body   []byte
}

// postForm sends an anonymous POST with a form body to u, which the caller
// has already checked to be on the server.
func (c *Client) postForm(ctx context.Context, srv Server, u *url.URL, form url.Values) (Response, error) {
	if !srv.sameOrigin(u) {
		return Response{}, ErrForeignAddress
	}
	var body io.Reader
	if form != nil {
		body = strings.NewReader(form.Encode())
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, u.String(), body)
	if err != nil {
		return Response{}, ErrInvalid
	}
	if form != nil {
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", UserAgent)
	resp, err := c.client(srv.Pin).Do(req)
	if err != nil {
		return Response{}, classify(ctx, err)
	}
	defer func() { _ = resp.Body.Close() }()
	b, err := io.ReadAll(io.LimitReader(resp.Body, MaxBody+1))
	if err != nil {
		return Response{}, ErrUnavailable
	}
	if len(b) > MaxBody {
		return Response{}, ErrTooLarge
	}
	return Response{Status: resp.StatusCode, Header: resp.Header, Body: b}, nil
}

func classify(ctx context.Context, err error) error {
	if ctx.Err() != nil {
		return ctx.Err()
	}
	var unknown x509.UnknownAuthorityError
	var invalid x509.CertificateInvalidError
	var host x509.HostnameError
	switch {
	case errors.Is(err, ErrPin):
		return ErrPin
	case errors.Is(err, httpclient.ErrRedirectBlocked):
		return ErrRedirect
	case errors.As(err, &unknown), errors.As(err, &invalid), errors.As(err, &host):
		return ErrCertificate
	}
	var cv *tls.CertificateVerificationError
	if errors.As(err, &cv) {
		return ErrCertificate
	}
	return ErrUnavailable
}

// failure maps a status that is not the expected one to an error.
func failure(r Response) error {
	h := r.Header
	switch r.Status {
	case http.StatusNotFound, http.StatusGone:
		return ErrNotFound
	case http.StatusTooManyRequests, http.StatusServiceUnavailable:
		wait := defaultWait
		if n, err := strconv.Atoi(strings.TrimSpace(h.Get("Retry-After"))); err == nil {
			wait = n
		}
		if r.Status == http.StatusTooManyRequests || h.Get("Retry-After") != "" {
			return &contract.ErrRateLimited{RetryAfter: min(max(wait, 1), contract.MaxRetryAfter)}
		}
		return ErrUnavailable
	case http.StatusMovedPermanently, http.StatusFound, http.StatusSeeOther, http.StatusTemporaryRedirect, http.StatusPermanentRedirect:
		return ErrRedirect
	}
	if r.Status >= 500 {
		return ErrUnavailable
	}
	return ErrInvalid
}

// Describe is a fixed sentence for an error of this package, for a log line or
// a refusal. It exists so no caller formats the error of a transport.
func Describe(err error) string {
	for _, e := range []error{ErrNotFound, ErrInvalid, ErrRedirect, ErrCertificate, ErrPin, ErrTooLarge, ErrNotNextcloud, ErrForeignAddress} {
		if errors.Is(err, e) {
			return e.Error()
		}
	}
	return ErrUnavailable.Error()
}
