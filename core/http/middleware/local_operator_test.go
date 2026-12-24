package middleware_test

import (
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/http/httputil"
	"net/url"
	"strings"

	"github.com/labstack/echo/v4"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/mudler/LocalAI/core/http/middleware"
)

// localRequest is what curl on the host sends: a loopback peer, a loopback
// Host and nothing else.
func localRequest() *http.Request {
	r := httptest.NewRequest(http.MethodPost, "http://127.0.0.1:8080/api/cluster/join-tokens", strings.NewReader("{}"))
	r.RemoteAddr = "127.0.0.1:51234"
	r.Host = "127.0.0.1:8080"
	return r
}

var _ = Describe("LocalOperator", func() {
	It("accepts a direct request from the loopback address", func() {
		Expect(middleware.LocalOperator(localRequest())).To(Succeed())
	})

	DescribeTable("accepts every spelling of the loopback interface",
		func(remote, host string) {
			r := localRequest()
			r.RemoteAddr, r.Host = remote, host
			Expect(middleware.LocalOperator(r)).To(Succeed())
		},
		Entry("IPv4 and localhost", "127.0.0.1:1", "localhost:8080"),
		Entry("another address of 127/8", "127.0.0.2:1", "127.0.0.2:8080"),
		Entry("IPv6", "[::1]:1", "[::1]:8080"),
		Entry("IPv4 mapped in IPv6", "[::ffff:127.0.0.1]:1", "localhost:8080"),
		Entry("a Host with no port", "127.0.0.1:1", "localhost"),
		Entry("an IPv6 Host with no port", "[::1]:1", "[::1]"),
		Entry("LOCALHOST in capitals", "127.0.0.1:1", "LOCALHOST:8080"),
	)

	DescribeTable("refuses a peer that is not loopback, whatever the headers say",
		func(remote string, headers map[string]string) {
			r := localRequest()
			r.RemoteAddr = remote
			for k, v := range headers {
				r.Header.Set(k, v)
			}
			err := middleware.LocalOperator(r)
			Expect(errors.Is(err, middleware.ErrNotLocalOperator)).To(BeTrue(), "got %v", err)
		},
		Entry("a host of the LAN", "192.168.1.20:40000", nil),
		Entry("a public host", "203.0.113.9:40000", nil),
		Entry("the gateway of a container bridge", "172.17.0.1:40000", nil),
		Entry("a host that claims to forward for loopback", "203.0.113.9:40000", map[string]string{"X-Forwarded-For": "127.0.0.1"}),
		Entry("a host that claims a loopback real IP", "203.0.113.9:40000", map[string]string{"X-Real-Ip": "127.0.0.1"}),
		Entry("a host that sends a Forwarded header for loopback", "203.0.113.9:40000", map[string]string{"Forwarded": "for=127.0.0.1"}),
		Entry("an unspecified address", "0.0.0.0:1", nil),
		Entry("a link-local IPv6 address with a zone", "[fe80::1%lo]:1", nil),
		Entry("a unix socket peer", "@", nil),
		Entry("an empty peer", "", nil),
		Entry("a name in place of an address", "localhost:1", nil),
	)

	// A reverse proxy on the same host connects from loopback for every client.
	DescribeTable("refuses a loopback peer that forwards for somebody",
		func(header, value string) {
			r := localRequest()
			r.Header.Set(header, value)
			err := middleware.LocalOperator(r)
			Expect(errors.Is(err, middleware.ErrNotLocalOperator)).To(BeTrue(), "got %v", err)
			Expect(err.Error()).To(ContainSubstring("forwarding header"))
		},
		Entry("X-Forwarded-For of a remote client", "X-Forwarded-For", "203.0.113.9"),
		Entry("X-Forwarded-For that names loopback", "X-Forwarded-For", "127.0.0.1"),
		Entry("an empty X-Forwarded-For", "X-Forwarded-For", ""),
		Entry("X-Forwarded-Host", "X-Forwarded-Host", "ai.example.com"),
		Entry("X-Forwarded-Proto", "X-Forwarded-Proto", "https"),
		Entry("X-Forwarded-Prefix", "X-Forwarded-Prefix", "/ai"),
		Entry("a forwarded header nobody listed", "X-Forwarded-Whatever", "1"),
		Entry("Forwarded", "Forwarded", "for=203.0.113.9;proto=https"),
		Entry("X-Real-IP", "X-Real-IP", "203.0.113.9"),
		Entry("Via", "Via", "1.1 proxy"),
		Entry("True-Client-IP", "True-Client-IP", "203.0.113.9"),
		Entry("CF-Connecting-IP", "CF-Connecting-IP", "203.0.113.9"),
		Entry("X-Original-Forwarded-For", "X-Original-Forwarded-For", "203.0.113.9"),
		Entry("X-Envoy-External-Address", "X-Envoy-External-Address", "203.0.113.9"),
	)

	// DNS rebinding: the page of another site resolves its own name to
	// 127.0.0.1, so the browser calls the request same-origin.
	DescribeTable("refuses a Host that does not name the loopback interface",
		func(host string) {
			r := localRequest()
			r.Host = host
			err := middleware.LocalOperator(r)
			Expect(errors.Is(err, middleware.ErrNotLocalOperator)).To(BeTrue(), "got %v", err)
		},
		Entry("a rebinding name", "attacker.example:8080"),
		Entry("a name that ends in localhost", "evil-localhost:8080"),
		Entry("a subdomain of localhost", "evil.localhost:8080"),
		Entry("a name that starts with a loopback address", "127.0.0.1.attacker.example:8080"),
		Entry("the LAN address of this machine", "192.168.1.5:8080"),
		Entry("the public name of this server", "ai.example.com"),
		Entry("an empty Host", ""),
		Entry("localhost with a trailing dot", "localhost.:8080"),
	)

	// A page of another site, open in a browser on this machine.
	DescribeTable("refuses a cross-site request of a browser",
		func(headers map[string]string) {
			r := localRequest()
			for k, v := range headers {
				r.Header.Set(k, v)
			}
			err := middleware.LocalOperator(r)
			Expect(errors.Is(err, middleware.ErrNotLocalOperator)).To(BeTrue(), "got %v", err)
		},
		Entry("a fetch from another site", map[string]string{"Origin": "https://attacker.example", "Sec-Fetch-Site": "cross-site"}),
		Entry("an old browser that sends Origin only", map[string]string{"Origin": "https://attacker.example"}),
		Entry("a form post, which needs no preflight", map[string]string{"Origin": "https://attacker.example", "Content-Type": "text/plain"}),
		Entry("a sandboxed frame", map[string]string{"Origin": "null"}),
		Entry("another application on another port of this machine", map[string]string{"Origin": "http://127.0.0.1:3000", "Sec-Fetch-Site": "same-site"}),
		Entry("localhost for a server reached as 127.0.0.1", map[string]string{"Origin": "http://localhost:8080"}),
		Entry("Sec-Fetch-Site alone", map[string]string{"Sec-Fetch-Site": "cross-site"}),
		Entry("same-site, which is not same-origin", map[string]string{"Sec-Fetch-Site": "same-site"}),
		Entry("an Origin that is not a URL", map[string]string{"Origin": "::::"}),
	)

	It("refuses two Origin headers", func() {
		r := localRequest()
		r.Header.Add("Origin", "http://127.0.0.1:8080")
		r.Header.Add("Origin", "https://attacker.example")
		Expect(errors.Is(middleware.LocalOperator(r), middleware.ErrNotLocalOperator)).To(BeTrue())
	})

	It("accepts the web UI of this server, opened on this machine", func() {
		r := localRequest()
		r.Header.Set("Origin", "http://127.0.0.1:8080")
		r.Header.Set("Sec-Fetch-Site", "same-origin")
		Expect(middleware.LocalOperator(r)).To(Succeed())
	})
})

// The same checks over real sockets, so that the peer address is the one that
// net/http reads from the connection and not one a spec wrote.
var _ = Describe("RequireLocalOperator on a real listener", func() {
	var server *httptest.Server

	BeforeEach(func() {
		e := echo.New()
		// The extractor of a deployment behind a proxy: it believes the header.
		// The check must not use it.
		e.IPExtractor = echo.ExtractIPFromXFFHeader()
		e.POST("/mint", func(c echo.Context) error {
			return c.String(http.StatusCreated, "minted")
		}, middleware.RequireLocalOperator("run this on the host"))
		server = httptest.NewServer(e)
		DeferCleanup(server.Close)
	})

	post := func(target string, edit func(*http.Request)) (int, string) {
		GinkgoHelper()
		req, err := http.NewRequest(http.MethodPost, target, strings.NewReader("{}"))
		Expect(err).ToNot(HaveOccurred())
		if edit != nil {
			edit(req)
		}
		resp, err := http.DefaultClient.Do(req)
		Expect(err).ToNot(HaveOccurred())
		defer func() { _ = resp.Body.Close() }()
		body, err := io.ReadAll(resp.Body)
		Expect(err).ToNot(HaveOccurred())
		return resp.StatusCode, string(body)
	}

	It("lets a program on this machine through", func() {
		status, body := post(server.URL+"/mint", nil)
		Expect(status).To(Equal(http.StatusCreated))
		Expect(body).To(Equal("minted"))
	})

	It("answers 403 with the message and without the reason", func() {
		status, body := post(server.URL+"/mint", func(r *http.Request) { r.Header.Set("X-Forwarded-For", "203.0.113.9") })
		Expect(status).To(Equal(http.StatusForbidden))
		Expect(body).To(ContainSubstring("run this on the host"))
		Expect(body).ToNot(ContainSubstring("X-Forwarded-For"))
	})

	It("refuses a request that a reverse proxy on this machine forwards", func() {
		target, err := url.Parse(server.URL)
		Expect(err).ToNot(HaveOccurred())
		// The standard proxy: it connects from loopback and adds X-Forwarded-For.
		proxy := httptest.NewServer(httputil.NewSingleHostReverseProxy(target))
		DeferCleanup(proxy.Close)

		status, _ := post(proxy.URL+"/mint", nil)
		Expect(status).To(Equal(http.StatusForbidden))
	})

	It("refuses a proxied request whose client claims to be loopback", func() {
		target, err := url.Parse(server.URL)
		Expect(err).ToNot(HaveOccurred())
		proxy := httptest.NewServer(httputil.NewSingleHostReverseProxy(target))
		DeferCleanup(proxy.Close)

		status, _ := post(proxy.URL+"/mint", func(r *http.Request) {
			r.Header.Set("X-Forwarded-For", "127.0.0.1")
			r.Header.Set("X-Real-IP", "127.0.0.1")
		})
		Expect(status).To(Equal(http.StatusForbidden))
	})

	It("refuses a proxy that hides its forwarding headers and keeps the public Host", func() {
		target, err := url.Parse(server.URL)
		Expect(err).ToNot(HaveOccurred())
		proxy := httptest.NewServer(&httputil.ReverseProxy{
			Rewrite: func(pr *httputil.ProxyRequest) {
				pr.SetURL(target)
				// What a proxy with "preserve host" does, and no X-Forwarded-*.
				pr.Out.Host = "ai.example.com"
			},
		})
		DeferCleanup(proxy.Close)

		status, _ := post(proxy.URL+"/mint", nil)
		Expect(status).To(Equal(http.StatusForbidden))
	})

	It("refuses a DNS rebinding request, which arrives from loopback under another name", func() {
		_, port, err := net.SplitHostPort(strings.TrimPrefix(server.URL, "http://"))
		Expect(err).ToNot(HaveOccurred())
		status, _ := post(server.URL+"/mint", func(r *http.Request) { r.Host = "attacker.example:" + port })
		Expect(status).To(Equal(http.StatusForbidden))
	})

	It("refuses a cross-site request of a browser on this machine", func() {
		status, _ := post(server.URL+"/mint", func(r *http.Request) {
			r.Header.Set("Origin", "https://attacker.example")
			r.Header.Set("Sec-Fetch-Site", "cross-site")
			r.Header.Set("Content-Type", "text/plain")
		})
		Expect(status).To(Equal(http.StatusForbidden))
	})
})
