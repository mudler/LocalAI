package httpclient

import (
	"fmt"
	"net"
	"net/http"
	"net/url"
	"time"

	"golang.org/x/net/http/httpproxy"
)

// WithEnvironmentProxy lets a WithExternalOnly client use the proxy that
// HTTP_PROXY, HTTPS_PROXY and NO_PROXY select for a URL. Without it such a
// client never uses a proxy, because the proxy address would be what gets
// validated and dialled.
//
// A request that the environment sends to a proxy is checked with
// ValidateProxiedURL before it is sent: a literal loopback, private,
// link-local or metadata address is refused, and so is a host name that
// resolves here to one. The proxy makes the connection, so the address is not
// pinned on that path. A request that the environment does not proxy keeps
// the validated, pinned dial of WithExternalOnly. Redirect hops are checked
// with the same rule as the request they lead to.
//
// The environment is read when the client is built. It has no effect without
// WithExternalOnly.
func WithEnvironmentProxy() Option { return func(o *options) { o.environmentProxy = true } }

// environmentProxyFunc reads the proxy settings. It is read on each New, not
// once per process as http.ProxyFromEnvironment does, so a client built after
// a change of the environment sees it.
var environmentProxyFunc = func() func(*url.URL) (*url.URL, error) {
	return httpproxy.FromEnvironment().ProxyFunc()
}

// ValidateProxiedURL applies the external URL policy to a URL that a proxy
// fetches. It refuses what ValidateExternalURL refuses, with one difference: a
// host name that does not resolve here is accepted, because the proxy resolves
// it and some networks give the names of the internet only to their proxy.
func ValidateProxiedURL(rawURL string) error {
	return validateURL(rawURL, true)
}

// ValidateExternalURLWithProxy checks rawURL with the rule of the path that a
// WithExternalOnly and WithEnvironmentProxy client gives it: ValidateProxiedURL
// when the environment sends it to a proxy, ValidateExternalURL otherwise.
func ValidateExternalURLWithProxy(rawURL string) error {
	u, err := url.Parse(rawURL)
	if err != nil {
		return fmt.Errorf("invalid URL: %w", err)
	}
	p, err := environmentProxyFunc()(u)
	if err != nil {
		return err
	}
	if p != nil {
		return ValidateProxiedURL(rawURL)
	}
	return ValidateExternalURL(rawURL)
}

// proxySplitTransport sends each request either through the proxy that the
// environment selects for it or, when there is none, through the validated
// dial of WithExternalOnly.
type proxySplitTransport struct {
	proxy   func(*url.URL) (*url.URL, error)
	proxied *http.Transport
	direct  *http.Transport
}

func newProxySplitTransport(proxy func(*url.URL) (*url.URL, error)) *proxySplitTransport {
	proxied := HardenedTransport()
	proxied.Proxy = func(r *http.Request) (*url.URL, error) { return proxy(r.URL) }
	direct := HardenedTransport()
	direct.Proxy = nil
	direct.DialContext = validatedDialContext(&net.Dialer{Timeout: dialTimeout, KeepAlive: dialKeepAlive})
	return &proxySplitTransport{proxy: proxy, proxied: proxied, direct: direct}
}

func (t *proxySplitTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	p, err := t.proxy(req.URL)
	if err != nil {
		closeBody(req)
		return nil, err
	}
	if p == nil {
		return t.direct.RoundTrip(req)
	}
	// Checked here and not only on redirects: the first request of a client
	// does not pass through CheckRedirect.
	if err := ValidateProxiedURL(req.URL.String()); err != nil {
		closeBody(req)
		return nil, fmt.Errorf("%w: %w", ErrNonPublicAddress, err)
	}
	return t.proxied.RoundTrip(req)
}

// CloseIdleConnections closes the idle connections of both paths.
func (t *proxySplitTransport) CloseIdleConnections() {
	t.proxied.CloseIdleConnections()
	t.direct.CloseIdleConnections()
}

func (t *proxySplitTransport) setResponseHeaderTimeout(d time.Duration) {
	t.proxied.ResponseHeaderTimeout = d
	t.direct.ResponseHeaderTimeout = d
}

// proxyAwareRedirectCheck validates a redirect hop with the rule of the path
// the hop takes: ValidateProxiedURL through a proxy, ValidateExternalURL
// otherwise.
func proxyAwareRedirectCheck(proxy func(*url.URL) (*url.URL, error)) func(*http.Request) error {
	return func(req *http.Request) error {
		p, err := proxy(req.URL)
		if err != nil {
			return err
		}
		if p == nil {
			return validateRedirectTarget(req)
		}
		if err := ValidateProxiedURL(req.URL.String()); err != nil {
			return fmt.Errorf("redirect URL validation failed: %w", err)
		}
		return nil
	}
}

func closeBody(req *http.Request) {
	if req.Body != nil {
		_ = req.Body.Close()
	}
}
