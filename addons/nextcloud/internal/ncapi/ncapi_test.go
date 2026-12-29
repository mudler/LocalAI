// SPDX-License-Identifier: MIT
package ncapi_test

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"strings"

	"github.com/mudler/LocalAI/addons/nextcloud/internal/ncapi"
	"github.com/mudler/LocalAI/addons/nextcloud/nextcloudtest"
	"github.com/mudler/LocalAI/pkg/addons/contract"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

const appPassword = "APP-PASSWORD-SECRET-xxxxx-yyyyy"

var _ = Describe("the server address", func() {
	DescribeTable("accepts",
		func(in, base, pin string) {
			s, err := ncapi.ParseServer(in)
			Expect(err).NotTo(HaveOccurred())
			Expect(s.Base.String()).To(Equal(base))
			Expect(s.Pin).To(Equal(pin))
		},
		Entry("a plain address", "http://192.0.2.10:8080", "http://192.0.2.10:8080", ""),
		Entry("a trailing slash", "https://cloud.example/", "https://cloud.example", ""),
		Entry("a sub-directory", "https://example.org/nextcloud/", "https://example.org/nextcloud", ""),
		Entry("a pinned certificate", "https://c.example:8443#sha256="+strings.Repeat("AB", 32), "https://c.example:8443", strings.Repeat("ab", 32)),
	)
	DescribeTable("refuses",
		func(in string) {
			_, err := ncapi.ParseServer(in)
			Expect(err).To(HaveOccurred())
		},
		Entry("an empty address", ""),
		Entry("a file", "file:///etc/passwd"),
		Entry("no scheme", "cloud.example"),
		Entry("no host", "http://"),
		Entry("a user name and password", "https://u:p@cloud.example"),
		Entry("a query", "https://cloud.example/?x=1"),
		Entry("a fragment that is not a pin", "https://cloud.example#x"),
		Entry("a pin on plain http", "http://cloud.example#sha256="+strings.Repeat("ab", 32)),
		Entry("a short pin", "https://cloud.example#sha256=abcd"),
		Entry("a dot-dot path", "https://cloud.example/a/../b"),
		Entry("an encoded path", "https://cloud.example/a%2fb"),
		Entry("a space", "https://cloud .example"),
		Entry("a control character", "https://cloud.example/\x01"),
		Entry("a too long address", "https://cloud.example/"+strings.Repeat("a", 400)),
	)
	It("keeps the pin in its key and drops it from its label", func() {
		in := "https://c.example#sha256=" + strings.Repeat("ab", 32)
		s, err := ncapi.ParseServer(in)
		Expect(err).NotTo(HaveOccurred())
		Expect(s.Key()).To(Equal(in))
		Expect(s.Label()).To(Equal("https://c.example"))
		Expect(s.Plain()).To(BeFalse())
	})
})

var _ = Describe("an address in an answer", func() {
	srv := func(s string) ncapi.Server {
		v, err := ncapi.ParseServer(s)
		Expect(err).NotTo(HaveOccurred())
		return v
	}
	DescribeTable("is used only on the server of the connection",
		func(base, raw string, ok bool) {
			_, err := srv(base).Within(raw)
			if ok {
				Expect(err).NotTo(HaveOccurred())
			} else {
				Expect(err).To(MatchError(ncapi.ErrForeignAddress))
			}
		},
		Entry("same host", "https://c.example", "https://c.example/login/v2/flow/abc", true),
		Entry("same host, other case", "https://c.example", "https://C.EXAMPLE/login", true),
		Entry("same host and prefix", "https://c.example/nc", "https://c.example/nc/index.php/login", true),
		Entry("another host", "https://c.example", "https://evil.example/login", false),
		Entry("a look-alike host", "https://c.example", "https://c.example.evil.example/login", false),
		Entry("another port", "https://c.example", "https://c.example:8443/login", false),
		Entry("downgrade to http", "https://c.example", "http://c.example/login", false),
		Entry("outside the prefix", "https://c.example/nc", "https://c.example/other/login", false),
		Entry("a look-alike prefix", "https://c.example/nc", "https://c.example/ncx/login", false),
		Entry("user information", "https://c.example", "https://u:p@c.example/login", false),
		Entry("a dot-dot path", "https://c.example/nc", "https://c.example/nc/../x", false),
		Entry("not a URL", "https://c.example", "javascript:alert(1)", false),
	)
	It("accepts a poll endpoint only when it ends in /login/v2/poll and has no query", func() {
		s := srv("https://c.example")
		_, err := s.PollEndpoint("https://c.example/login/v2/poll")
		Expect(err).NotTo(HaveOccurred())
		_, err = s.PollEndpoint("https://c.example/index.php/login/v2/poll")
		Expect(err).NotTo(HaveOccurred())
		_, err = s.PollEndpoint("https://c.example/ocs/v2.php/anything")
		Expect(err).To(HaveOccurred())
		_, err = s.PollEndpoint("https://c.example/login/v2/poll?x=1")
		Expect(err).To(HaveOccurred())
	})
})

var _ = Describe("Login Flow v2", func() {
	var (
		fake *nextcloudtest.Server
		api  *ncapi.Client
	)
	BeforeEach(func() { fake = nextcloudtest.New(); api = ncapi.New() })
	AfterEach(func() { fake.Close() })

	server := func() ncapi.Server {
		s, err := ncapi.ParseServer(fake.Base())
		Expect(err).NotTo(HaveOccurred())
		return s
	}

	It("starts a flow, waits for the person and then hands over the app password once", func() {
		l, err := api.StartLogin(context.Background(), server())
		Expect(err).NotTo(HaveOccurred())
		Expect(l.LoginURL).To(HavePrefix(fake.Base() + "/login/v2/flow/"))
		Expect(l.PollEndpoint).To(Equal(fake.Base() + "/login/v2/poll"))
		Expect(l.PollToken).NotTo(BeEmpty())

		_, done, err := api.Poll(context.Background(), server(), l)
		Expect(err).NotTo(HaveOccurred())
		Expect(done).To(BeFalse())

		fake.Approve(l.PollToken, "alice", appPassword)
		c, done, err := api.Poll(context.Background(), server(), l)
		Expect(err).NotTo(HaveOccurred())
		Expect(done).To(BeTrue())
		Expect(c).To(Equal(ncapi.Credentials{LoginName: "alice", AppPassword: appPassword}))

		// Nextcloud answers the credentials once.
		_, done, err = api.Poll(context.Background(), server(), l)
		Expect(err).NotTo(HaveOccurred())
		Expect(done).To(BeFalse())
	})

	It("names itself so the person can see and revoke the app password, and sends no credentials", func() {
		_, err := api.StartLogin(context.Background(), server())
		Expect(err).NotTo(HaveOccurred())
		for _, c := range fake.Calls() {
			Expect(c.UserAgent).To(Equal(ncapi.UserAgent))
			Expect(c.Auth).To(BeEmpty())
			Expect(c.Method).To(Equal("POST"))
		}
	})

	It("works under a sub-directory", func() {
		fake.Prefix = "/nextcloud"
		l, err := api.StartLogin(context.Background(), server())
		Expect(err).NotTo(HaveOccurred())
		Expect(l.PollEndpoint).To(Equal(fake.URL + "/nextcloud/login/v2/poll"))
		fake.Approve(l.PollToken, "bob", appPassword)
		_, done, err := api.Poll(context.Background(), server(), l)
		Expect(err).NotTo(HaveOccurred())
		Expect(done).To(BeTrue())
	})

	It("ignores the server field of the answer", func() {
		fake.ServerField = "https://evil.example"
		l, _ := api.StartLogin(context.Background(), server())
		fake.Approve(l.PollToken, "alice", appPassword)
		c, done, err := api.Poll(context.Background(), server(), l)
		Expect(err).NotTo(HaveOccurred())
		Expect(done).To(BeTrue())
		Expect(c.LoginName).To(Equal("alice"))
	})

	It("never sends the poll token to a host that is not the server", func() {
		fake.ForeignPoll = "https://evil.example"
		_, err := api.StartLogin(context.Background(), server())
		Expect(err).To(MatchError(ncapi.ErrForeignAddress))

		fake.ForeignPoll = ""
		l, err := api.StartLogin(context.Background(), server())
		Expect(err).NotTo(HaveOccurred())
		l.PollEndpoint = "https://evil.example/login/v2/poll"
		_, _, err = api.Poll(context.Background(), server(), l)
		Expect(err).To(MatchError(ncapi.ErrForeignAddress))
		for _, c := range fake.Calls() {
			Expect(c.Token).To(BeEmpty(), "no poll reached the fake")
		}
	})

	It("refuses a login address on another host", func() {
		fake.ForeignLogin = "https://evil.example"
		_, err := api.StartLogin(context.Background(), server())
		Expect(err).To(MatchError(ncapi.ErrForeignAddress))
	})

	DescribeTable("maps a failing server to a fixed error that holds no secret",
		func(set func(*nextcloudtest.Server), want error) {
			set(fake)
			_, err := api.StartLogin(context.Background(), server())
			Expect(errors.Is(err, want)).To(BeTrue(), "%v", err)
		},
		Entry("a redirect", func(s *nextcloudtest.Server) { s.Redirect = "https://evil.example/" }, ncapi.ErrRedirect),
		Entry("not Nextcloud", func(s *nextcloudtest.Server) { s.Status = 404 }, ncapi.ErrNotNextcloud),
		Entry("an outage", func(s *nextcloudtest.Server) { s.Status = 500 }, ncapi.ErrUnavailable),
		Entry("a refusal", func(s *nextcloudtest.Server) { s.Status = 403 }, ncapi.ErrInvalid),
		Entry("a huge answer", func(s *nextcloudtest.Server) { s.Huge = true }, ncapi.ErrTooLarge),
	)

	It("keeps the wait of a rate limit", func() {
		fake.Status = 429
		_, err := api.StartLogin(context.Background(), server())
		var rl *contract.ErrRateLimited
		Expect(errors.As(err, &rl)).To(BeTrue())
		Expect(rl.RetryAfter).To(Equal(7))
	})

	It("refuses credentials that are not credentials", func() {
		fake.Garbage = true
		l, _ := api.StartLogin(context.Background(), server())
		fake.Approve(l.PollToken, "alice", appPassword)
		_, _, err := api.Poll(context.Background(), server(), l)
		Expect(err).To(MatchError(ncapi.ErrNotNextcloud))
	})

	DescribeTable("refuses a login or an app password with a shape that cannot be one",
		func(login, pass string) {
			l, _ := api.StartLogin(context.Background(), server())
			fake.Approve(l.PollToken, login, pass)
			_, done, err := api.Poll(context.Background(), server(), l)
			Expect(done).To(BeFalse())
			Expect(err).To(MatchError(ncapi.ErrNotNextcloud))
		},
		Entry("no login", "", appPassword),
		Entry("no password", "alice", ""),
		Entry("a space in the password", "alice", "a b"),
		Entry("a control character", "alice\n", appPassword),
		Entry("a huge password", "alice", strings.Repeat("a", 600)),
	)

	It("refuses an empty or oversized poll token without a request", func() {
		l := ncapi.Login{PollEndpoint: fake.Base() + "/login/v2/poll"}
		_, _, err := api.Poll(context.Background(), server(), l)
		Expect(err).To(HaveOccurred())
		l.PollToken = strings.Repeat("a", 600)
		_, _, err = api.Poll(context.Background(), server(), l)
		Expect(err).To(HaveOccurred())
		Expect(fake.Calls()).To(BeEmpty())
	})

	It("never puts the app password in an error", func() {
		fake.Approve("none", "x", appPassword)
		l, _ := api.StartLogin(context.Background(), server())
		fake.Approve(l.PollToken, "alice", appPassword)
		fake.Status = 500
		_, _, err := api.Poll(context.Background(), server(), l)
		Expect(err).To(HaveOccurred())
		Expect(err.Error()).NotTo(ContainSubstring(appPassword))
		Expect(ncapi.Describe(err)).NotTo(ContainSubstring(appPassword))
	})
})

var _ = Describe("a pinned certificate", func() {
	It("is accepted when it is the one the address pins, and only then", func() {
		fake := nextcloudtest.NewTLS()
		defer fake.Close()
		sum := sha256.Sum256(fake.Certificate().Raw)
		api := ncapi.New()

		pinned, err := ncapi.ParseServer(fake.Base() + "#sha256=" + hex.EncodeToString(sum[:]))
		Expect(err).NotTo(HaveOccurred())
		_, err = api.StartLogin(context.Background(), pinned)
		Expect(err).NotTo(HaveOccurred())

		other, err := ncapi.ParseServer(fake.Base() + "#sha256=" + strings.Repeat("00", 32))
		Expect(err).NotTo(HaveOccurred())
		_, err = api.StartLogin(context.Background(), other)
		Expect(err).To(MatchError(ncapi.ErrPin))

		unpinned, err := ncapi.ParseServer(fake.Base())
		Expect(err).NotTo(HaveOccurred())
		_, err = api.StartLogin(context.Background(), unpinned)
		Expect(err).To(MatchError(ncapi.ErrCertificate))
	})
})
