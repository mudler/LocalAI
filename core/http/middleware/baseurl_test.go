package middleware

import (
	"net/http/httptest"

	"github.com/labstack/echo/v4"
	"github.com/mudler/LocalAI/pkg/clientip"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

// httptest requests come from 192.0.2.1.
func echoTrusting(list string) *echo.Echo {
	r, err := clientip.Parse(list)
	Expect(err).ToNot(HaveOccurred())
	e := echo.New()
	e.Pre(TrustedProxies(r))
	return e
}

func trustedEcho() *echo.Echo { return echoTrusting("192.0.2.0/24") }

var _ = Describe("BaseURL", func() {
	Context("forwarded headers and the trusted peer", func() {
		forge := func(app *echo.Echo, peer string) string {
			got := ""
			app.GET("/x", func(c echo.Context) error {
				got = BaseURL(c)
				return nil
			})
			req := httptest.NewRequest("GET", "/x", nil)
			if peer != "" {
				req.RemoteAddr = peer
			}
			req.Header.Set("X-Forwarded-Proto", "https")
			req.Header.Set("X-Forwarded-Host", "forged.example")
			req.Header.Set("Forwarded", "proto=https;host=forged2.example")
			req.Header.Set("X-Forwarded-Prefix", "/forged")
			app.ServeHTTP(httptest.NewRecorder(), req)
			return got
		}

		It("honors the headers from a trusted peer", func() {
			Expect(forge(trustedEcho(), "")).To(Equal("https://forged.example/forged/"))
		})

		It("ignores forged headers from an untrusted peer", func() {
			Expect(forge(trustedEcho(), "203.0.113.9:4000")).To(Equal("http://example.com/"))
		})

		It("trusts nobody when the list is empty", func() {
			Expect(forge(echoTrusting(""), "")).To(Equal("http://example.com/"))
		})

		It("trusts nobody when no resolver is registered", func() {
			Expect(forge(echo.New(), "")).To(Equal("http://example.com/"))
		})

		It("still lets LOCALAI_BASE_URL win for a trusted peer", func() {
			app := trustedEcho()
			got := ""
			app.GET("/x", func(c echo.Context) error {
				c.Set("_external_base_url", "https://ext.example")
				got = BaseURL(c)
				return nil
			})
			req := httptest.NewRequest("GET", "/x", nil)
			req.Header.Set("X-Forwarded-Host", "forged.example")
			app.ServeHTTP(httptest.NewRecorder(), req)
			Expect(got).To(Equal("https://ext.example/"))
		})
	})

	Context("without prefix", func() {
		It("should return base URL without prefix", func() {
			app := trustedEcho()
			actualURL := ""

			// Register route - use the actual request path so routing works
			routePath := "/hello/world"
			app.GET(routePath, func(c echo.Context) error {
				actualURL = BaseURL(c)
				return nil
			})

			req := httptest.NewRequest("GET", "/hello/world", nil)
			rec := httptest.NewRecorder()
			app.ServeHTTP(rec, req)

			Expect(rec.Code).To(Equal(200), "response status code")
			Expect(actualURL).To(Equal("http://example.com/"), "base URL")
		})
	})

	Context("with prefix", func() {
		It("should return base URL with prefix", func() {
			app := trustedEcho()
			actualURL := ""

			// Register route with the stripped path (after middleware removes prefix)
			routePath := "/hello/world"
			app.GET(routePath, func(c echo.Context) error {
				// Simulate what StripPathPrefix middleware does - store original path
				c.Set("_original_path", "/myprefix/hello/world")
				// Modify the request path to simulate prefix stripping
				c.Request().URL.Path = "/hello/world"
				actualURL = BaseURL(c)
				return nil
			})

			// Make request with stripped path (middleware would have already processed it)
			req := httptest.NewRequest("GET", "/hello/world", nil)
			rec := httptest.NewRecorder()
			app.ServeHTTP(rec, req)

			Expect(rec.Code).To(Equal(200), "response status code")
			Expect(actualURL).To(Equal("http://example.com/myprefix/"), "base URL")
		})
	})

	// Caddy's handle_path (and similar reverse-proxy directives) strips the
	// matched prefix before forwarding upstream, so LocalAI receives the
	// already-stripped path together with X-Forwarded-Prefix. In that case
	// StripPathPrefix never stores _original_path, but BaseURL must still
	// honor the header so that <base href> and asset URLs include the prefix.
	Context("with X-Forwarded-Prefix header but pre-stripped path", func() {
		It("should return base URL with prefix from header", func() {
			app := trustedEcho()
			actualURL := ""

			routePath := "/app"
			app.GET(routePath, func(c echo.Context) error {
				actualURL = BaseURL(c)
				return nil
			})

			req := httptest.NewRequest("GET", "/app", nil)
			req.Header.Set("X-Forwarded-Prefix", "/localai")
			rec := httptest.NewRecorder()
			app.ServeHTTP(rec, req)

			Expect(rec.Code).To(Equal(200), "response status code")
			Expect(actualURL).To(Equal("http://example.com/localai/"), "base URL")
		})

		It("should normalize a prefix that already ends with a slash", func() {
			app := trustedEcho()
			actualURL := ""

			routePath := "/app"
			app.GET(routePath, func(c echo.Context) error {
				actualURL = BaseURL(c)
				return nil
			})

			req := httptest.NewRequest("GET", "/app", nil)
			req.Header.Set("X-Forwarded-Prefix", "/localai/")
			rec := httptest.NewRecorder()
			app.ServeHTTP(rec, req)

			Expect(rec.Code).To(Equal(200), "response status code")
			Expect(actualURL).To(Equal("http://example.com/localai/"), "base URL")
		})
	})

	// X-Forwarded-Prefix is attacker controllable on misconfigured proxy
	// chains, and the value flows into the SPA HTML response (<base href>
	// and asset URLs). BasePathPrefix must gate the header through
	// SafeForwardedPrefix so values that turn the prefix into an open
	// redirect or a protocol-relative URL are ignored and the base falls
	// back to "/".
	Context("with unsafe X-Forwarded-Prefix header", func() {
		DescribeTable("falls back to / when the header is unsafe",
			func(header string) {
				app := trustedEcho()
				actualURL := ""

				app.GET("/app", func(c echo.Context) error {
					actualURL = BaseURL(c)
					return nil
				})

				req := httptest.NewRequest("GET", "/app", nil)
				req.Header.Set("X-Forwarded-Prefix", header)
				rec := httptest.NewRecorder()
				app.ServeHTTP(rec, req)

				Expect(rec.Code).To(Equal(200), "response status code")
				Expect(actualURL).To(Equal("http://example.com/"), "base URL")
			},
			Entry("protocol-relative URL", "//evil.com"),
			Entry("protocol-relative URL with path", "//evil.com/assets"),
			Entry("backslash path", `/foo\bar`),
			Entry("embedded NUL", "/foo\x00bar"),
			Entry("CR injection", "/foo\rbar"),
			Entry("LF injection", "/foo\nbar"),
			Entry("missing leading slash", "evil"),
		)
	})

	Context("scheme detection hardening", func() {
		It("treats comma-separated X-Forwarded-Proto as https when first token is https", func() {
			app := trustedEcho()
			actualURL := ""
			app.GET("/x", func(c echo.Context) error {
				actualURL = BaseURL(c)
				return nil
			})
			req := httptest.NewRequest("GET", "/x", nil)
			req.Header.Set("X-Forwarded-Proto", "https,http")
			rec := httptest.NewRecorder()
			app.ServeHTTP(rec, req)
			Expect(actualURL).To(Equal("https://example.com/"))
		})

		It("derives https from the RFC 7239 Forwarded proto directive", func() {
			app := trustedEcho()
			actualURL := ""
			app.GET("/x", func(c echo.Context) error {
				actualURL = BaseURL(c)
				return nil
			})
			req := httptest.NewRequest("GET", "/x", nil)
			req.Header.Set("Forwarded", "for=192.0.2.1;proto=https;host=proxy.example")
			rec := httptest.NewRecorder()
			app.ServeHTTP(rec, req)
			Expect(actualURL).To(Equal("https://proxy.example/"))
		})

		It("uses the first host of a comma-separated X-Forwarded-Host", func() {
			app := trustedEcho()
			actualURL := ""
			app.GET("/x", func(c echo.Context) error {
				actualURL = BaseURL(c)
				return nil
			})
			req := httptest.NewRequest("GET", "/x", nil)
			req.Header.Set("X-Forwarded-Proto", "https, http")
			req.Header.Set("X-Forwarded-Host", "public.example, internal:8080")
			rec := httptest.NewRecorder()
			app.ServeHTTP(rec, req)
			Expect(actualURL).To(Equal("https://public.example/"))
		})

		It("prefers X-Forwarded-Host over the Forwarded host directive", func() {
			app := trustedEcho()
			actualURL := ""
			app.GET("/x", func(c echo.Context) error {
				actualURL = BaseURL(c)
				return nil
			})
			req := httptest.NewRequest("GET", "/x", nil)
			req.Header.Set("X-Forwarded-Host", "xfh.example")
			req.Header.Set("Forwarded", "host=fwd.example;proto=https")
			rec := httptest.NewRecorder()
			app.ServeHTTP(rec, req)
			Expect(actualURL).To(Equal("https://xfh.example/"))
		})
	})

	Context("explicit external base URL override", func() {
		It("uses the configured origin over conflicting forwarded headers", func() {
			app := trustedEcho()
			actualURL := ""
			app.GET("/x", func(c echo.Context) error {
				c.Set("_external_base_url", "https://192.168.0.13:34567")
				actualURL = BaseURL(c)
				return nil
			})
			req := httptest.NewRequest("GET", "/x", nil)
			req.Header.Set("X-Forwarded-Proto", "http")
			req.Header.Set("X-Forwarded-Host", "internal:8080")
			rec := httptest.NewRecorder()
			app.ServeHTTP(rec, req)
			Expect(actualURL).To(Equal("https://192.168.0.13:34567/"))
		})

		It("combines the configured origin with a detected path prefix", func() {
			app := trustedEcho()
			actualURL := ""
			app.GET("/hello", func(c echo.Context) error {
				c.Set("_original_path", "/localai/hello")
				c.Set("_external_base_url", "https://ext.example")
				actualURL = BaseURL(c)
				return nil
			})
			req := httptest.NewRequest("GET", "/hello", nil)
			rec := httptest.NewRecorder()
			app.ServeHTTP(rec, req)
			Expect(actualURL).To(Equal("https://ext.example/localai/"))
		})

		It("ignores an empty override", func() {
			app := trustedEcho()
			actualURL := ""
			app.GET("/x", func(c echo.Context) error {
				c.Set("_external_base_url", "")
				actualURL = BaseURL(c)
				return nil
			})
			req := httptest.NewRequest("GET", "/x", nil)
			rec := httptest.NewRecorder()
			app.ServeHTTP(rec, req)
			Expect(actualURL).To(Equal("http://example.com/"))
		})
	})

	Context("parseForwarded helper", func() {
		It("parses unquoted proto and host", func() {
			proto, host := parseForwarded("for=192.0.2.1;proto=https;host=h.example")
			Expect(proto).To(Equal("https"))
			Expect(host).To(Equal("h.example"))
		})

		It("strips quotes around values", func() {
			proto, host := parseForwarded(`proto="https";host="h.example"`)
			Expect(proto).To(Equal("https"))
			Expect(host).To(Equal("h.example"))
		})

		It("uses only the first element of a multi-element header", func() {
			proto, host := parseForwarded("proto=https;host=first.example, proto=http;host=second.example")
			Expect(proto).To(Equal("https"))
			Expect(host).To(Equal("first.example"))
		})

		It("returns empty strings for an empty header", func() {
			proto, host := parseForwarded("")
			Expect(proto).To(BeEmpty())
			Expect(host).To(BeEmpty())
		})

		It("skips directives without a value", func() {
			proto, host := parseForwarded("proto;host=h.example")
			Expect(proto).To(BeEmpty())
			Expect(host).To(Equal("h.example"))
		})
	})

	Context("firstToken helper", func() {
		It("returns the whole trimmed string when there is no comma", func() {
			Expect(firstToken("  https  ")).To(Equal("https"))
		})

		It("returns the first trimmed token when there is a comma", func() {
			Expect(firstToken("https , http")).To(Equal("https"))
		})
	})
})

var _ = Describe("BaseHrefPath", func() {
	baseHref := func(app *echo.Echo, ext string, header map[string]string) string {
		got := ""
		app.GET("/x", func(c echo.Context) error {
			if ext != "" {
				c.Set("_external_base_url", ext)
			}
			got = BaseHrefPath(c)
			return nil
		})
		req := httptest.NewRequest("GET", "/x", nil)
		for k, v := range header {
			req.Header.Set(k, v)
		}
		app.ServeHTTP(httptest.NewRecorder(), req)
		return got
	}

	It("has no scheme or host when an untrusted TLS proxy sets the forwarded headers", func() {
		got := baseHref(echoTrusting(""), "", map[string]string{
			"X-Forwarded-Proto": "https",
			"X-Forwarded-Host":  "proxy.example",
		})
		Expect(got).To(Equal("/"))
	})

	It("keeps the forwarded prefix of a trusted proxy", func() {
		got := baseHref(trustedEcho(), "", map[string]string{
			"X-Forwarded-Proto":  "https",
			"X-Forwarded-Host":   "proxy.example",
			"X-Forwarded-Prefix": "/llm",
		})
		Expect(got).To(Equal("/llm/"))
	})

	It("keeps the path of the external base URL when the proxy strips it", func() {
		Expect(baseHref(echoTrusting(""), "https://ext.example/sub", nil)).To(Equal("/sub/"))
		Expect(baseHref(echoTrusting(""), "https://ext.example/sub/", nil)).To(Equal("/sub/"))
	})

	It("never returns a protocol-relative path", func() {
		Expect(baseHref(echoTrusting(""), "https://ext.example//evil.example", nil)).To(Equal("/evil.example/"))
	})

	It("escapes characters that do not belong in a path", func() {
		got := baseHref(trustedEcho(), "", map[string]string{"X-Forwarded-Prefix": `/a"b c`})
		Expect(got).ToNot(ContainSubstring(`"`))
		Expect(got).ToNot(ContainSubstring(" "))
	})
})
