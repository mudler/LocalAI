package localai

import (
	"context"
	"fmt"
	"io"
	"mime"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/labstack/echo/v4"
	"github.com/mudler/xlog"

	"github.com/mudler/LocalAI/core/config"
	"github.com/mudler/LocalAI/pkg/httpclient"
	"github.com/mudler/LocalAI/pkg/utils"
)

// CORSProxyEndpoint proxies HTTP requests to external MCP servers,
// solving CORS issues for browser-based MCP connections.
// The target URL is passed as a query parameter: /api/cors-proxy?url=https://...
//
// SSRF guard: the resolved IP is classified via utils.IsPublicIP and the
// same IP is reused for the connection (DNS-rebinding mitigation).
func CORSProxyEndpoint(appConfig *config.ApplicationConfig) echo.HandlerFunc {
	return func(c echo.Context) error {
		// Only script-initiated requests (fetch, XHR, EventSource) are served;
		// those send Sec-Fetch-Dest "empty". Browsers that send no
		// Sec-Fetch-Dest are left alone, same as the web session check.
		if dest := c.Request().Header.Get("Sec-Fetch-Dest"); dest != "" && dest != "empty" {
			return c.JSON(http.StatusForbidden, map[string]string{"error": "the proxy only serves fetch requests"})
		}

		targetURL := c.QueryParam("url")
		if targetURL == "" {
			return c.JSON(http.StatusBadRequest, map[string]string{"error": "missing 'url' query parameter"})
		}

		parsed, err := url.Parse(targetURL)
		if err != nil {
			return c.JSON(http.StatusBadRequest, map[string]string{"error": "invalid target URL"})
		}

		if parsed.Scheme != "http" && parsed.Scheme != "https" {
			return c.JSON(http.StatusBadRequest, map[string]string{"error": "only http and https schemes are supported"})
		}

		hostname := parsed.Hostname()
		if hostname == "" {
			return c.JSON(http.StatusBadRequest, map[string]string{"error": "URL has no hostname"})
		}
		// Reject internal hostnames before DNS — split-horizon DNS or hosts
		// files could otherwise map them to addresses the CIDR check accepts.
		lowerHost := strings.ToLower(hostname)
		if lowerHost == "localhost" || strings.HasSuffix(lowerHost, ".local") ||
			lowerHost == "metadata.google.internal" || lowerHost == "instance-data" {
			return c.JSON(http.StatusForbidden, map[string]string{"error": "requests to internal hosts are not allowed"})
		}

		ips, err := net.LookupIP(hostname)
		if err != nil || len(ips) == 0 {
			return c.JSON(http.StatusBadRequest, map[string]string{"error": "cannot resolve hostname"})
		}
		for _, ip := range ips {
			if !utils.IsPublicIP(ip) {
				return c.JSON(http.StatusForbidden, map[string]string{"error": "requests to private networks are not allowed"})
			}
		}

		// Pin the connection to the validated IP to prevent DNS rebinding (TOCTOU)
		validIP := ips[0]
		port := parsed.Port()
		if port == "" {
			if parsed.Scheme == "https" {
				port = "443"
			} else {
				port = "80"
			}
		}
		transport := &http.Transport{
			DialContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
				return (&net.Dialer{Timeout: 10 * time.Second}).DialContext(
					ctx, network, net.JoinHostPort(validIP.String(), port),
				)
			},
		}
		client := httpclient.New(httpclient.WithTransport(transport), httpclient.WithTimeout(10*time.Minute))

		xlog.Debug("CORS proxy request", "method", c.Request().Method, "target", targetURL)

		proxyReq, err := http.NewRequestWithContext(
			c.Request().Context(),
			c.Request().Method,
			targetURL,
			c.Request().Body,
		)
		if err != nil {
			return fmt.Errorf("failed to create proxy request: %w", err)
		}

		// Copy headers from the original request, excluding hop-by-hop headers
		skipHeaders := map[string]bool{
			"Host": true, "Connection": true, "Keep-Alive": true,
			"Transfer-Encoding": true, "Upgrade": true, "Origin": true,
			"Referer":       true,
			"Authorization": true, "Cookie": true,
			"X-Api-Key": true, "Proxy-Authorization": true,
		}
		for key, values := range c.Request().Header {
			if skipHeaders[key] {
				continue
			}
			for _, v := range values {
				proxyReq.Header.Add(key, v)
			}
		}

		resp, err := client.Do(proxyReq)
		if err != nil {
			xlog.Error("CORS proxy request failed", "error", err, "target", targetURL)
			return c.JSON(http.StatusBadGateway, map[string]string{"error": "proxy request failed: " + err.Error()})
		}
		defer resp.Body.Close()

		copyProxyResponseHeaders(c.Response().Header(), resp.Header)

		// Set CORS headers to allow browser access
		c.Response().Header().Set("Access-Control-Allow-Origin", "*")
		c.Response().Header().Set("Access-Control-Allow-Methods", "GET, POST, PUT, DELETE, OPTIONS")
		c.Response().Header().Set("Access-Control-Allow-Headers", "*")
		c.Response().Header().Set("Access-Control-Expose-Headers", "*")

		c.Response().WriteHeader(resp.StatusCode)

		// Stream the response body with a size limit
		const maxProxyResponseSize = 100 << 20 // 100 MB
		_, err = io.Copy(c.Response().Writer, io.LimitReader(resp.Body, maxProxyResponseSize))
		return err
	}
}

// proxyRelayedTypes lists the media types relayed unchanged; MCP traffic is
// JSON or server-sent events. Anything else is sent as application/octet-stream.
var proxyRelayedTypes = map[string]bool{
	"application/json":  true,
	"text/event-stream": true,
	"text/plain":        true,
}

// copyProxyResponseHeaders copies upstream headers to dst, then pins the
// headers that control how a browser treats the body.
func copyProxyResponseHeaders(dst, src http.Header) {
	for key, values := range src {
		lower := strings.ToLower(key)
		// Skip CORS headers (we set our own) and the headers pinned below.
		if strings.HasPrefix(lower, "access-control-") ||
			lower == "content-type" || lower == "content-disposition" ||
			lower == "content-security-policy" || lower == "x-content-type-options" {
			continue
		}
		for _, v := range values {
			dst.Add(key, v)
		}
	}

	contentType := src.Get("Content-Type")
	mediaType, _, err := mime.ParseMediaType(contentType)
	if err == nil && proxyRelayedTypes[strings.ToLower(mediaType)] {
		dst.Set("Content-Type", contentType)
	} else {
		dst.Set("Content-Type", "application/octet-stream")
	}
	dst.Set("Content-Disposition", "attachment")
	dst.Set("Content-Security-Policy", "default-src 'none'; sandbox")
	dst.Set("X-Content-Type-Options", "nosniff")
}

// CORSProxyOptionsEndpoint handles CORS preflight requests for the proxy.
func CORSProxyOptionsEndpoint() echo.HandlerFunc {
	return func(c echo.Context) error {
		c.Response().Header().Set("Access-Control-Allow-Origin", "*")
		c.Response().Header().Set("Access-Control-Allow-Methods", "GET, POST, PUT, DELETE, OPTIONS")
		c.Response().Header().Set("Access-Control-Allow-Headers", "*")
		c.Response().Header().Set("Access-Control-Max-Age", "86400")
		return c.NoContent(http.StatusNoContent)
	}
}
