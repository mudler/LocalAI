package middleware

import (
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"strings"

	"github.com/labstack/echo/v4"
	"github.com/mudler/xlog"
)

// ErrNotLocalOperator is the refusal of LocalOperator. The cause that it wraps
// is for the log of the server and never for the caller.
var ErrNotLocalOperator = errors.New("the request does not come from this machine")

// forwardingHeaders are the headers that a proxy adds to say whom it forwards
// for, or that carry what the original request looked like. Any header that
// starts with X-Forwarded- counts too (see hasForwardingHeader).
var forwardingHeaders = []string{
	"Forwarded",
	"Via",
	"X-Real-Ip",
	"X-Client-Ip",
	"X-Cluster-Client-Ip",
	"X-Original-Forwarded-For",
	"X-Original-Host",
	"X-Original-Url",
	"X-Envoy-External-Address",
	"True-Client-Ip",
	"Cf-Connecting-Ip",
	"Fastly-Client-Ip",
}

// LocalOperator reports whether r was sent by a program on the machine that
// runs this server, directly. It returns nil, or an error that wraps
// ErrNotLocalOperator.
//
// It is the proof of "operator" on a server with no accounts, where every
// caller is an administrator: a program that runs on the host could read the
// files of the server anyway. Four things must hold.
//
//   - The peer of the TCP connection is a loopback address. This is
//     r.RemoteAddr, which net/http takes from the socket. No header is read
//     for it and echo's RealIP is not used, because a header is what the caller
//     wrote.
//   - No forwarding header is present. A reverse proxy on the same host
//     connects from loopback for every client in the world, so a loopback peer
//     proves nothing once a proxy is in the path. A proxy marks what it
//     forwards, and a request so marked is refused, whether or not the proxy is
//     a trusted one: a trusted proxy says who the client is, never that the
//     client is local.
//   - The Host header names a loopback host. A page of another site can make
//     its own name resolve to 127.0.0.1 (DNS rebinding) and is then same-origin
//     with this server as far as the browser knows, but the Host header still
//     carries the name of that site.
//   - A request from a browser is same-origin. Origin, when present, must be the
//     origin of the Host, and Sec-Fetch-Site, when present, must be same-origin
//     or none. A page of another site that runs in a browser on this machine
//     reaches the loopback address, and must not act as the operator.
//
// A proxy that adds no forwarding header and rewrites Host to a loopback name
// cannot be told from a local program. A server that is published through such
// a proxy needs accounts.
func LocalOperator(r *http.Request) error {
	refuse := func(format string, args ...any) error {
		return fmt.Errorf("%w: %s", ErrNotLocalOperator, fmt.Sprintf(format, args...))
	}
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return refuse("the peer address %q is not host:port", r.RemoteAddr)
	}
	// A zone would only name an interface of a link-local address.
	if ip := net.ParseIP(host); ip == nil || !ip.IsLoopback() {
		return refuse("the peer %s is not a loopback address", host)
	}
	if name := hasForwardingHeader(r.Header); name != "" {
		return refuse("the request carries the forwarding header %s", name)
	}
	if !loopbackHost(r.Host) {
		return refuse("the Host header %q does not name this machine", r.Host)
	}
	if site := r.Header.Get("Sec-Fetch-Site"); site != "" && site != "same-origin" && site != "none" {
		return refuse("the browser reports a %s request", site)
	}
	// Values, not Get: two Origin headers are not something a browser sends.
	origins := r.Header.Values("Origin")
	if len(origins) > 1 {
		return refuse("the request carries %d Origin headers", len(origins))
	}
	if len(origins) == 1 {
		u, err := url.Parse(origins[0])
		if err != nil || u.Host == "" || !strings.EqualFold(u.Host, r.Host) {
			return refuse("the Origin %q is not the origin of this server", origins[0])
		}
	}
	return nil
}

// hasForwardingHeader returns the name of a forwarding header of h, or "".
func hasForwardingHeader(h http.Header) string {
	for _, name := range forwardingHeaders {
		if _, ok := h[name]; ok {
			return name
		}
	}
	for name := range h {
		if strings.HasPrefix(name, "X-Forwarded-") {
			return name
		}
	}
	return ""
}

// loopbackHost reports whether the Host header value names the loopback
// interface: localhost, or a loopback IP address, with or without a port.
func loopbackHost(hostport string) bool {
	host := hostport
	if h, _, err := net.SplitHostPort(hostport); err == nil {
		host = h
	} else {
		host = strings.TrimSuffix(strings.TrimPrefix(host, "["), "]")
	}
	if strings.EqualFold(host, "localhost") {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

// RequireLocalOperator lets a request through only when LocalOperator accepts
// it. A refusal is 403 with message, which should say what the operator can do
// on the host. The cause goes to the log.
func RequireLocalOperator(message string) echo.MiddlewareFunc {
	return func(next echo.HandlerFunc) echo.HandlerFunc {
		return func(c echo.Context) error {
			if err := LocalOperator(c.Request()); err != nil {
				xlog.Warn("Refused a request that only the operator of this machine may make",
					"path", c.Path(), "peer", c.Request().RemoteAddr, "reason", err)
				return c.JSON(http.StatusForbidden, map[string]string{"error": message})
			}
			return next(c)
		}
	}
}
