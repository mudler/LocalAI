package httpclient

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"sync"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

var _ = Describe("WithEnvironmentProxy", func() {
	var (
		mu     sync.Mutex
		seen   []string
		target string
		proxy  *httptest.Server
	)

	// useProxy makes the clients built after it see proxyURL as the proxy of
	// every host except loopback, which the environment rules never proxy.
	useProxy := func(proxyURL string) {
		orig := environmentProxyFunc
		DeferCleanup(func() { environmentProxyFunc = orig })
		environmentProxyFunc = func() func(*url.URL) (*url.URL, error) {
			return func(u *url.URL) (*url.URL, error) {
				if proxyURL == "" || u.Hostname() == "127.0.0.1" {
					return nil, nil
				}
				return url.Parse(proxyURL)
			}
		}
	}

	client := func() *http.Client {
		return New(WithFollowRedirects(), WithExternalOnly(), WithEnvironmentProxy())
	}

	BeforeEach(func() {
		seen, target = nil, ""
		proxy = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			mu.Lock()
			seen = append(seen, r.URL.String())
			n := len(seen)
			mu.Unlock()
			if n == 1 && target != "" {
				http.Redirect(w, r, target, http.StatusFound)
				return
			}
			_, _ = w.Write([]byte("ok"))
		}))
		DeferCleanup(proxy.Close)
	})

	Context("with a proxy", func() {
		BeforeEach(func() { useProxy(proxy.URL) })

		It("sends the request and a public redirect through the proxy", func() {
			target = "http://203.0.113.2/next"
			resp, err := client().Get("http://203.0.113.1/start")
			Expect(err).NotTo(HaveOccurred())
			DeferCleanup(resp.Body.Close)
			Expect(resp.StatusCode).To(Equal(http.StatusOK))
			Expect(seen).To(Equal([]string{"http://203.0.113.1/start", "http://203.0.113.2/next"}))
		})

		DescribeTable("refuses a redirect to a non-public address",
			func(to string) {
				target = to
				_, err := client().Get("http://203.0.113.1/start")
				Expect(err).To(MatchError(ContainSubstring("redirect URL validation failed")))
				Expect(seen).To(HaveLen(1))
			},
			Entry("metadata", "http://169.254.169.254/latest/meta-data/"),
			Entry("private", "http://10.0.0.5/x"),
			Entry("localhost name", "http://localhost/x"),
		)

		It("refuses a private first URL before it reaches the proxy", func() {
			_, err := client().Get("http://192.168.1.10/x")
			Expect(errors.Is(err, ErrNonPublicAddress)).To(BeTrue(), "got %v", err)
			Expect(seen).To(BeEmpty())
		})

		It("leaves a name that does not resolve here to the proxy", func() {
			resp, err := client().Get("http://only-the-proxy-knows.invalid/x")
			Expect(err).NotTo(HaveOccurred())
			DeferCleanup(resp.Body.Close)
			Expect(seen).To(Equal([]string{"http://only-the-proxy-knows.invalid/x"}))
		})

		It("checks a URL with the proxied rule", func() {
			Expect(ValidateExternalURLWithProxy("http://only-the-proxy-knows.invalid/x")).To(Succeed())
			Expect(ValidateExternalURLWithProxy("http://169.254.169.254/")).NotTo(Succeed())
		})
	})

	Context("without a proxy", func() {
		BeforeEach(func() { useProxy("") })

		It("keeps the pinned dial", func() {
			srv := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
			DeferCleanup(srv.Close)
			_, err := client().Get(srv.URL)
			Expect(errors.Is(err, ErrNonPublicAddress)).To(BeTrue(), "got %v", err)
			Expect(seen).To(BeEmpty())
		})

		It("checks a URL with the full rule", func() {
			Expect(ValidateExternalURLWithProxy("http://only-the-proxy-knows.invalid/x")).To(MatchError(ContainSubstring("failed to resolve hostname")))
		})
	})

	It("reads the proxy from the environment", func() {
		for k, v := range map[string]string{"HTTP_PROXY": proxy.URL, "NO_PROXY": "", "no_proxy": ""} {
			if old, ok := os.LookupEnv(k); ok {
				DeferCleanup(os.Setenv, k, old)
			} else {
				DeferCleanup(os.Unsetenv, k)
			}
			Expect(os.Setenv(k, v)).To(Succeed())
		}
		resp, err := client().Get("http://203.0.113.1/start")
		Expect(err).NotTo(HaveOccurred())
		DeferCleanup(resp.Body.Close)
		Expect(seen).To(Equal([]string{"http://203.0.113.1/start"}))
	})
})
