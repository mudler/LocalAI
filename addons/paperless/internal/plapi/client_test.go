// SPDX-License-Identifier: MIT
package plapi_test

import (
	"context"
	"errors"
	"net/url"
	"testing"

	"github.com/mudler/LocalAI/addons/paperless/internal/plapi"
	"github.com/mudler/LocalAI/addons/paperless/paperlesstest"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

func TestPlapi(t *testing.T) {
	RegisterFailHandler(Fail)
	RunSpecs(t, "Paperless add-on client")
}

const token = "TOKEN-SECRET-123"

var _ = Describe("the server address", func() {
	DescribeTable("accepts",
		func(in, base, link string) {
			s, err := plapi.ParseServer(in)
			Expect(err).NotTo(HaveOccurred())
			Expect(s.Base.String()).To(Equal(base))
			Expect(s.DocumentLink(7)).To(Equal(link))
		},
		Entry("a plain address", "https://paperless.example", "https://paperless.example", "https://paperless.example/documents/7/details"),
		Entry("a port", "http://192.0.2.10:8000", "http://192.0.2.10:8000", "http://192.0.2.10:8000/documents/7/details"),
		Entry("a trailing slash", "https://paperless.example/", "https://paperless.example", "https://paperless.example/documents/7/details"),
		Entry("a path prefix", "https://home.example/paperless/", "https://home.example/paperless", "https://home.example/paperless/documents/7/details"),
	)
	DescribeTable("refuses",
		func(in string) {
			_, err := plapi.ParseServer(in)
			Expect(err).To(HaveOccurred())
		},
		Entry("an empty address", ""),
		Entry("a file", "file:///etc/passwd"),
		Entry("ftp", "ftp://paperless.example"),
		Entry("no scheme", "paperless.example"),
		Entry("no host", "https://"),
		Entry("a user name and password", "https://u:p@paperless.example"),
		Entry("a query", "https://paperless.example/?token=x"),
		Entry("a fragment", "https://paperless.example#x"),
		Entry("a dot-dot path", "https://paperless.example/a/../b"),
		Entry("an escaped path", "https://paperless.example/%2e%2e/x"),
		Entry("a backslash", `https://paperless.example\@evil`),
		Entry("a space", "https://paperless.example /x"),
	)
})

var _ = Describe("the client", func() {
	var (
		srv *paperlesstest.Server
		s   plapi.Server
		c   *plapi.Client
	)
	BeforeEach(func() {
		srv = paperlesstest.New()
		DeferCleanup(srv.Close)
		srv.AddToken(token, "a")
		s, _ = plapi.ParseServer(srv.URL)
		c = plapi.New()
	})

	It("sends the token only in the Authorization header, asks for the fixed version and ends the path with a slash", func() {
		var out map[string]any
		Expect(c.GetJSON(context.Background(), s, token, []string{"tags"}, url.Values{"page": {"1"}}, &out)).To(Succeed())
		call := srv.Calls()[0]
		Expect(call.Auth).To(Equal("Token " + token))
		Expect(call.Accept).To(Equal("application/json; version=10"))
		Expect(call.Path).To(Equal("/api/tags/"))
		Expect(call.Query).To(Equal("page=1"))
	})

	It("refuses a path segment that could leave the API, and a token that cannot be sent, before any request", func() {
		var out any
		for _, seg := range []string{"..", "a/b", "a?b", "%2e", ""} {
			Expect(errors.Is(c.GetJSON(context.Background(), s, token, []string{"documents", seg}, nil, &out), plapi.ErrInvalid)).To(BeTrue(), seg)
		}
		for _, t := range []string{"", "a b", `a"b`, "a\nb"} {
			Expect(errors.Is(c.GetJSON(context.Background(), s, t, []string{"tags"}, nil, &out), plapi.ErrUnauthorized)).To(BeTrue(), t)
		}
		Expect(srv.Calls()).To(BeEmpty())
	})

	DescribeTable("maps the status of Paperless",
		func(status int, want error) {
			srv.Fail("/api/", status)
			var out any
			err := c.GetJSON(context.Background(), s, token, []string{"tags"}, nil, &out)
			Expect(errors.Is(err, want)).To(BeTrue(), "%v", err)
			Expect(plapi.Describe(err)).NotTo(ContainSubstring(token))
		},
		Entry("401", 401, plapi.ErrUnauthorized),
		Entry("403", 403, plapi.ErrForbidden),
		Entry("404", 404, plapi.ErrNotFound),
		Entry("406", 406, plapi.ErrVersion),
		Entry("400", 400, plapi.ErrInvalid),
		Entry("500", 500, plapi.ErrUnavailable),
	)

	It("does not follow a redirect", func() {
		srv.RedirectTo("http://198.51.100.1/api/tags/")
		var out any
		Expect(errors.Is(c.GetJSON(context.Background(), s, token, []string{"tags"}, nil, &out), plapi.ErrRedirect)).To(BeTrue())
		Expect(srv.Calls()).To(HaveLen(1))
	})
})
