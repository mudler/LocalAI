package middleware

import (
	"net/url"
	"strings"

	"github.com/labstack/echo/v4"
	"github.com/mudler/LocalAI/pkg/clientip"
)

// TrustedProxiesKey is the echo context key under which the trusted-proxy
// *clientip.Resolver is stored. BaseURL and BasePathPrefix read it to decide
// whether the forwarding headers of a request can be believed.
const TrustedProxiesKey = "_trusted_proxies"

// TrustedProxies stamps the resolver into every request context. Register it
// with Pre so it runs before routing and handlers.
func TrustedProxies(r *clientip.Resolver) echo.MiddlewareFunc {
	return func(next echo.HandlerFunc) echo.HandlerFunc {
		return func(c echo.Context) error {
			c.Set(TrustedProxiesKey, r)
			return next(c)
		}
	}
}

// ForwardedHeadersTrusted reports whether the TCP peer is a trusted proxy.
// Without a resolver in the context nobody is trusted, so the request's own
// scheme, host and path are used.
func ForwardedHeadersTrusted(c echo.Context) bool {
	r, _ := c.Get(TrustedProxiesKey).(*clientip.Resolver)
	return r.TrustsPeer(c.Request())
}

// BasePathPrefix returns the URL path prefix that the request was reached
// under (e.g. "/myprefix/"). It always returns a value that starts and ends
// with `/`, defaulting to "/" when the app is not behind a path prefix.
//
// It first looks at the path StripPathPrefix removed (when the proxy forwards
// the prefix in the URL), then falls back to the X-Forwarded-Prefix header
// (when the proxy strips the prefix before forwarding, e.g. Caddy's
// handle_path).
//
// The header fallback is gated through SafeForwardedPrefix because the value
// flows into the SPA HTML response (both <base href> and the path-absolute
// asset URL rewrite in serveIndex). X-Forwarded-Prefix is attacker
// controllable on misconfigured proxy chains; without that gate a value like
// "//evil.com" turns the asset rewrite into a protocol-relative URL that
// loads JS from a foreign origin.
func BasePathPrefix(c echo.Context) string {
	path := c.Path()
	origPath := c.Request().URL.Path

	if storedPath, ok := c.Get("_original_path").(string); ok && storedPath != "" {
		origPath = storedPath
	}

	if path != origPath && strings.HasSuffix(origPath, path) && len(path) > 0 {
		prefixLen := len(origPath) - len(path)
		if prefixLen > 0 {
			pathPrefix := origPath[:prefixLen]
			if !strings.HasSuffix(pathPrefix, "/") {
				pathPrefix += "/"
			}
			return pathPrefix
		}
	}

	if !ForwardedHeadersTrusted(c) {
		return "/"
	}

	if validated, ok := SafeForwardedPrefix(c.Request().Header.Get("X-Forwarded-Prefix")); ok {
		if !strings.HasSuffix(validated, "/") {
			validated += "/"
		}
		return validated
	}

	return "/"
}

// BaseURL returns the base URL for the given HTTP request context.
// It takes into account that the app may be exposed by a reverse-proxy under a different protocol, host and path.
// The returned URL is guaranteed to end with `/`.
// The method should be used in conjunction with the StripPathPrefix middleware.
func BaseURL(c echo.Context) string {
	// An explicit external base URL (LOCALAI_BASE_URL) is authoritative for
	// the origin. The proxy-derived path prefix is still appended so a
	// reverse-proxy mount point keeps working. Trailing slashes are
	// normalized via BasePathPrefix, which always starts and ends with "/".
	if ext, ok := c.Get("_external_base_url").(string); ok && ext != "" {
		return strings.TrimRight(ext, "/") + BasePathPrefix(c)
	}

	// The forwarding headers are believed only when the TCP peer is a trusted
	// proxy (--trusted-proxies). Otherwise anyone could pick the scheme and
	// host that end up in links, redirects and the SPA <base href>.
	var fwdProto, fwdHost, xfProto, xfHost string
	if ForwardedHeadersTrusted(c) {
		fwdProto, fwdHost = parseForwarded(c.Request().Header.Get("Forwarded"))
		xfProto = firstToken(c.Request().Header.Get("X-Forwarded-Proto"))
		xfHost = firstToken(c.Request().Header.Get("X-Forwarded-Host"))
	}

	scheme := "http"
	switch {
	case c.Request().TLS != nil:
		scheme = "https"
	case strings.EqualFold(xfProto, "https"):
		scheme = "https"
	case strings.EqualFold(fwdProto, "https"):
		scheme = "https"
	}

	host := c.Request().Host
	if xfHost != "" {
		host = xfHost
	} else if fwdHost != "" {
		host = fwdHost
	}

	return scheme + "://" + host + BasePathPrefix(c)
}

// BaseHrefPath returns the path of BaseURL, for the SPA <base href>. It always
// starts and ends with "/".
//
// The base is path-only on purpose. Behind a TLS reverse proxy that is not in
// --trusted-proxies, BaseURL reports an http:// origin while the browser is on
// https://. The CSP directive base-uri 'self' then makes the browser ignore a
// full-URL base, and the relative asset URLs of a deep link such as
// /invite/<code> resolve against the page path and return 404. A path-only
// base is always same-origin, so the browser keeps it.
//
// It takes the path of BaseURL and not BasePathPrefix alone, so the path of an
// explicit external base URL (e.g. https://host/sub) is kept when the proxy
// strips that path before it forwards the request.
func BaseHrefPath(c echo.Context) string {
	u, err := url.Parse(BaseURL(c))
	if err != nil {
		return BasePathPrefix(c)
	}
	p := u.EscapedPath()
	// A path that starts with "//" is a protocol-relative URL that names
	// another host. Keep exactly one leading slash.
	p = "/" + strings.TrimLeft(p, "/")
	if !strings.HasSuffix(p, "/") {
		p += "/"
	}
	return p
}

// firstToken returns the first comma-separated token of v, trimmed of spaces.
// Reverse-proxy chains can emit X-Forwarded-Proto as "https,http" (and
// X-Forwarded-Host as "public.example, internal"); only the first hop
// (closest to the client) is meaningful for scheme and host detection.
func firstToken(v string) string {
	if i := strings.IndexByte(v, ','); i >= 0 {
		v = v[:i]
	}
	return strings.TrimSpace(v)
}

// parseForwarded extracts the proto and host directives from the first element
// of an RFC 7239 Forwarded header (e.g. `for=x;proto=https;host=h, for=y`).
// Values may be quoted. Returns empty strings when absent or malformed so the
// caller can fall through to other signals.
func parseForwarded(header string) (proto, host string) {
	if header == "" {
		return "", ""
	}
	// Only the first element (closest proxy to the client) matters here.
	if i := strings.IndexByte(header, ','); i >= 0 {
		header = header[:i]
	}
	for _, directive := range strings.Split(header, ";") {
		key, value, ok := strings.Cut(strings.TrimSpace(directive), "=")
		if !ok {
			continue
		}
		value = strings.Trim(strings.TrimSpace(value), `"`)
		switch strings.ToLower(strings.TrimSpace(key)) {
		case "proto":
			proto = value
		case "host":
			host = value
		}
	}
	return proto, host
}
