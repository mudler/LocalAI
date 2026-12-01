package downloader

import (
	"context"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"sync/atomic"

	"github.com/mudler/LocalAI/pkg/httpclient"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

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
			externalReadTransport = func() http.RoundTripper {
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
})
