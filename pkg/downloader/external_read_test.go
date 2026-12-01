package downloader

import (
	"context"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"sync"
	"sync/atomic"
	"time"

	"github.com/mudler/LocalAI/pkg/httpclient"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

// proxyEnv names the variables that select a proxy.
var proxyEnv = []string{"HTTP_PROXY", "http_proxy", "HTTPS_PROXY", "https_proxy", "NO_PROXY", "no_proxy", "REQUEST_METHOD"}

// clearProxyEnv removes the proxy settings for one spec and restores them
// after it.
func clearProxyEnv() {
	for _, k := range proxyEnv {
		if v, ok := os.LookupEnv(k); ok {
			DeferCleanup(os.Setenv, k, v)
			Expect(os.Unsetenv(k)).To(Succeed())
		}
	}
}

var _ = Describe("ReadExternalWithCallback", func() {
	// resetExternalClient drops the cached client so the next read builds one
	// from the current externalReadTransport.
	resetExternalClient := func() {
		externalReadClientMu.Lock()
		externalReadClientCached = nil
		externalReadClientMu.Unlock()
	}

	BeforeEach(func() {
		orig := externalReadTransport
		resetExternalClient()
		clearProxyEnv()
		DeferCleanup(func() {
			externalReadTransport = orig
			resetExternalClient()
		})
	})

	It("refuses a loopback server with the real transport", func() {
		// The gallery checks the URL before the read; this shows that the dial
		// is checked too, through the credentials wrapper.
		var hits atomic.Int32
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			hits.Add(1)
		}))
		DeferCleanup(srv.Close)

		called := false
		err := URI(srv.URL).ReadExternalWithCallback(context.Background(), "", func(string, []byte) error {
			called = true
			return nil
		})
		Expect(errors.Is(err, httpclient.ErrNonPublicAddress)).To(BeTrue(), "got %v", err)
		Expect(called).To(BeFalse())
		Expect(hits.Load()).To(BeZero())
	})

	Context("with a public first hop", func() {
		var (
			hits   atomic.Int32
			target string
			srvURL string
		)

		// Every request goes to one in-process server. The first request gets
		// a redirect to target; the others get the body. The URLs use
		// documentation addresses, which the policy treats as public, so no
		// DNS is needed.
		BeforeEach(func() {
			hits.Store(0)
			var first atomic.Bool
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if first.CompareAndSwap(false, true) {
					http.Redirect(w, r, target, http.StatusFound)
					return
				}
				hits.Add(1)
				_, _ = w.Write([]byte("name: ok"))
			}))
			DeferCleanup(srv.Close)
			srvURL = srv.Listener.Addr().String()
			externalReadTransport = func(time.Duration) http.RoundTripper {
				return &http.Transport{DialContext: func(ctx context.Context, network, _ string) (net.Conn, error) {
					return (&net.Dialer{}).DialContext(ctx, network, srvURL)
				}}
			}
		})

		DescribeTable("refuses a redirect to a non-public address",
			func(to string) {
				target = to
				called := false
				err := URI("http://203.0.113.1/model.yaml").ReadExternalWithCallback(context.Background(), "", func(string, []byte) error {
					called = true
					return nil
				})
				Expect(err).To(MatchError(ContainSubstring("redirect URL validation failed")))
				Expect(called).To(BeFalse())
				Expect(hits.Load()).To(BeZero())
			},
			Entry("loopback", "http://127.0.0.1/x"),
			Entry("cloud metadata", "http://169.254.169.254/latest/meta-data/"),
			Entry("private", "http://10.0.0.5/x"),
		)

		It("follows a redirect to another public address", func() {
			target = "http://203.0.113.2/model.yaml"
			var body string
			err := URI("http://203.0.113.1/model.yaml").ReadExternalWithCallback(context.Background(), "", func(_ string, d []byte) error {
				body = string(d)
				return nil
			})
			Expect(err).NotTo(HaveOccurred())
			Expect(body).To(Equal("name: ok"))
			Expect(hits.Load()).To(Equal(int32(1)))
		})
	})

	It("leaves the redirect policy of other reads unchanged", func() {
		// Gallery indexes and mirrors come from the operator and may live on
		// the local network, so ReadWithCallback still follows such a redirect.
		sink := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			_, _ = w.Write([]byte("index"))
		}))
		DeferCleanup(sink.Close)
		origin := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			http.Redirect(w, r, sink.URL, http.StatusFound)
		}))
		DeferCleanup(origin.Close)

		var body string
		err := URI(origin.URL).ReadWithCallback("", func(_ string, d []byte) error {
			body = string(d)
			return nil
		})
		Expect(err).NotTo(HaveOccurred())
		Expect(body).To(Equal("index"))
	})

	It("reuses one client so connections are pooled", func() {
		Expect(externalReadHTTPClient()).To(BeIdenticalTo(externalReadHTTPClient()))
	})

	Context("with HTTP_PROXY set", func() {
		var (
			mu     sync.Mutex
			seen   []string
			target string
		)

		// The proxy answers every request itself, like a forward proxy would
		// after fetching the URL: the first one with a redirect to target,
		// the others with the body.
		BeforeEach(func() {
			seen = nil
			proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				mu.Lock()
				seen = append(seen, r.URL.String())
				n := len(seen)
				mu.Unlock()
				if n == 1 && target != "" {
					http.Redirect(w, r, target, http.StatusFound)
					return
				}
				_, _ = w.Write([]byte("name: proxied"))
			}))
			DeferCleanup(proxy.Close)
			Expect(os.Setenv("HTTP_PROXY", proxy.URL)).To(Succeed())
			DeferCleanup(os.Unsetenv, "HTTP_PROXY")
			resetExternalClient()
		})

		read := func(u string) (string, error) {
			var body string
			err := URI(u).ReadExternalWithCallback(context.Background(), "", func(_ string, d []byte) error {
				body = string(d)
				return nil
			})
			return body, err
		}

		It("reads through the proxy and follows a public redirect", func() {
			target = "http://203.0.113.2/model.yaml"
			body, err := read("http://203.0.113.1/model.yaml")
			Expect(err).NotTo(HaveOccurred())
			Expect(body).To(Equal("name: proxied"))
			Expect(seen).To(Equal([]string{"http://203.0.113.1/model.yaml", "http://203.0.113.2/model.yaml"}))
		})

		It("still refuses a redirect to the metadata address", func() {
			target = "http://169.254.169.254/latest/meta-data/"
			_, err := read("http://203.0.113.1/model.yaml")
			Expect(err).To(MatchError(ContainSubstring("redirect URL validation failed")))
			Expect(seen).To(Equal([]string{"http://203.0.113.1/model.yaml"}))
		})

		It("refuses a private address before it reaches the proxy", func() {
			target = ""
			_, err := read("http://10.0.0.5/model.yaml")
			Expect(errors.Is(err, httpclient.ErrNonPublicAddress)).To(BeTrue(), "got %v", err)
			Expect(seen).To(BeEmpty())
		})

		It("keeps the pinned dial for a host that NO_PROXY excludes", func() {
			target = ""
			Expect(os.Setenv("NO_PROXY", "excluded.invalid")).To(Succeed())
			DeferCleanup(os.Unsetenv, "NO_PROXY")
			resetExternalClient()
			// Not proxied: the pinned dial resolves the name here and fails,
			// and the proxy is never asked.
			_, err := read("http://excluded.invalid/model.yaml")
			Expect(err).To(MatchError(ContainSubstring("failed to resolve hostname")))
			Expect(seen).To(BeEmpty())
		})

		It("refuses loopback, which is never proxied, with the pinned dial", func() {
			target = ""
			sink := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
			DeferCleanup(sink.Close)
			_, err := read(sink.URL)
			Expect(errors.Is(err, httpclient.ErrNonPublicAddress)).To(BeTrue(), "got %v", err)
			Expect(seen).To(BeEmpty())
		})
	})
})
