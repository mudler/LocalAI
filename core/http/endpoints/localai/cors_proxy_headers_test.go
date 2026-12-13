package localai

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/labstack/echo/v4"
	"github.com/mudler/LocalAI/core/config"
)

func TestProxyResponseHeaders(t *testing.T) {
	cases := []struct {
		in, want string
	}{
		{"application/json", "application/json"},
		{"application/json; charset=utf-8", "application/json; charset=utf-8"},
		{"text/event-stream", "text/event-stream"},
		{"text/html", "application/octet-stream"},
		{"image/svg+xml", "application/octet-stream"},
		{"", "application/octet-stream"},
		{"not a type;;", "application/octet-stream"},
	}
	for _, tc := range cases {
		src := http.Header{}
		src.Set("Content-Type", tc.in)
		src.Set("Content-Disposition", "inline")
		src.Set("Content-Security-Policy", "default-src *")
		src.Set("Access-Control-Allow-Origin", "https://example.com")
		src.Set("X-Custom", "kept")
		dst := http.Header{}
		copyProxyResponseHeaders(dst, src)
		if got := dst.Get("Content-Type"); got != tc.want {
			t.Errorf("content type %q: got %q, want %q", tc.in, got, tc.want)
		}
		if dst.Get("Content-Disposition") != "attachment" || dst.Get("Content-Security-Policy") != "default-src 'none'; sandbox" ||
			dst.Get("X-Content-Type-Options") != "nosniff" {
			t.Errorf("content type %q: pinned headers missing: %v", tc.in, dst)
		}
		if dst.Get("Access-Control-Allow-Origin") != "" || dst.Get("X-Custom") != "kept" {
			t.Errorf("content type %q: unexpected header copy: %v", tc.in, dst)
		}
	}
}

func TestProxyDocumentRequests(t *testing.T) {
	app := echo.New()
	app.GET("/api/cors-proxy", CORSProxyEndpoint(config.NewApplicationConfig()))
	for dest, want := range map[string]bool{"document": true, "iframe": true, "empty": false, "": false} {
		req := httptest.NewRequest(http.MethodGet, "/api/cors-proxy?url=http://127.0.0.1/", nil)
		if dest != "" {
			req.Header.Set("Sec-Fetch-Dest", dest)
		}
		rec := httptest.NewRecorder()
		app.ServeHTTP(rec, req)
		// A fetch reaches the target checks (which refuse 127.0.0.1 with a
		// different message); a document request is refused up front.
		refused := rec.Code == http.StatusForbidden && rec.Body.String() == "{\"error\":\"the proxy only serves fetch requests\"}\n"
		if refused != want {
			t.Errorf("dest %q: refused=%v want %v (%d %s)", dest, refused, want, rec.Code, rec.Body.String())
		}
	}
}
