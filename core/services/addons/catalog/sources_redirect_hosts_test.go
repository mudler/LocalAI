// SPDX-License-Identifier: MIT
package catalog

import (
	"context"
	"crypto/tls"
	"net"
	"net/http"
	"net/http/httptest"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

var _ = Describe("redirect hosts of a library source", func() {
	// TEST-NET literals need no DNS and pass the public address check; the
	// test transport sends their connections to in-process servers.
	const (
		libraryHost = "203.0.113.3"
		cdnHost     = "203.0.113.4"
	)
	var target string

	BeforeEach(func() {
		origin := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			defer GinkgoRecover()
			if r.URL.Path == "/moved" {
				_ = WriteIndex(w, []Release{release()})
				return
			}
			http.Redirect(w, r, target, http.StatusFound)
		}))
		DeferCleanup(origin.Close)
		cdn := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			defer GinkgoRecover()
			_ = WriteIndex(w, []Release{release()})
		}))
		DeferCleanup(cdn.Close)
		IndexTransport = &http.Transport{
			TLSClientConfig: &tls.Config{InsecureSkipVerify: true}, //nolint:gosec // test server certificate
			DialContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
				switch addr {
				case libraryHost + ":443":
					addr = origin.Listener.Addr().String()
				case cdnHost + ":443":
					addr = cdn.Listener.Addr().String()
				}
				return (&net.Dialer{}).DialContext(ctx, network, addr)
			},
		}
		DeferCleanup(func() { IndexTransport = nil })
	})

	source := func(hosts ...string) Source {
		return Source{ID: "lib", Name: "lib", URL: "https://" + libraryHost + "/index", Enabled: true, RedirectHosts: hosts}
	}

	It("refuses a host the source does not list, and names it", func() {
		target = "https://" + cdnHost + "/index?signature=secret"
		s := setup()
		Expect(s.Save(ctx, admin, source())).To(Succeed())
		_, e := s.Refresh(ctx, "lib")
		Expect(e).To(MatchError(ContainSubstring(cdnHost)))
		Expect(e.Error()).NotTo(ContainSubstring("secret"))
	})

	It("follows a redirect to a host the source lists", func() {
		target = "https://" + cdnHost + "/index"
		s := setup()
		Expect(s.Save(ctx, admin, source(cdnHost))).To(Succeed())
		result, e := s.Refresh(ctx, "lib")
		Expect(e).NotTo(HaveOccurred())
		Expect(result.Count).To(Equal(1))
	})

	It("follows a redirect that stays on the host of the source", func() {
		target = "https://" + libraryHost + "/moved"
		s := setup()
		Expect(s.Save(ctx, admin, source())).To(Succeed())
		result, e := s.Refresh(ctx, "lib")
		Expect(e).NotTo(HaveOccurred())
		Expect(result.Count).To(Equal(1))
	})

	It("keeps the list on a save without one and clears it on an empty one", func() {
		s := setup()
		Expect(s.Save(ctx, admin, source(cdnHost))).To(Succeed())
		renamed := source()
		renamed.RedirectHosts = nil
		renamed.Name = "renamed"
		Expect(s.Save(ctx, admin, renamed)).To(Succeed())
		got, ok := s.Configured("lib")
		Expect(ok).To(BeTrue())
		Expect(got.RedirectHosts).To(Equal([]string{cdnHost}))

		cleared := source()
		cleared.RedirectHosts = []string{}
		Expect(s.Save(ctx, admin, cleared)).To(Succeed())
		got, _ = s.Configured("lib")
		Expect(got.RedirectHosts).To(BeEmpty())
	})

	DescribeTable("refuses an entry that is not a plain host name",
		func(host string) {
			Expect(setup().Save(ctx, admin, source(host))).To(MatchError(ErrInvalid))
		},
		Entry("a URL", "https://cdn.example.com"),
		Entry("a port", "cdn.example.com:8443"),
		Entry("a path", "cdn.example.com/x"),
		Entry("a wildcard", "*.example.com"),
		Entry("a single label", "localhost"),
		Entry("an empty entry", ""),
	)

	It("refuses more than eight hosts", func() {
		hosts := make([]string, MaxRedirectHosts+1)
		for i := range hosts {
			hosts[i] = "cdn.example.com"
		}
		Expect(setup().Save(ctx, admin, source(hosts...))).To(MatchError(ErrInvalid))
	})
})
