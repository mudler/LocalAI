// SPDX-License-Identifier: MIT
//go:build auth

package addons

import (
	"net/http"
	"net/http/httptest"

	"github.com/labstack/echo/v4"
	"github.com/mudler/LocalAI/core/http/auth"
	"github.com/mudler/LocalAI/pkg/addons/contract"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

var _ = Describe("humanSurface fetch metadata", Label("proposals"), func() {
	const host = "192.168.1.20:8080"
	decide := func(headers map[string]string) bool {
		r := httptest.NewRequest("POST", "http://"+host+"/api/addons/resources", nil)
		r.Host = host
		r.Header.Set(ConfirmHeader, "op-1")
		for k, v := range headers {
			r.Header.Set(k, v)
		}
		c := echo.New().NewContext(r, httptest.NewRecorder())
		return humanSurface(c, settings{mode: auth.AddonModeNamedUser}, contract.Actor{CredentialID: "session:abc"}, "op-1")
	}

	DescribeTable("without or with Sec-Fetch-Site",
		func(headers map[string]string, want bool) { Expect(decide(headers)).To(Equal(want)) },
		Entry("strict same-origin fetch", map[string]string{"Sec-Fetch-Site": "same-origin", "Sec-Fetch-Mode": "cors", "Sec-Fetch-Dest": "empty"}, true),
		Entry("same-origin without destination", map[string]string{"Sec-Fetch-Site": "same-origin", "Sec-Fetch-Mode": "cors"}, false),
		Entry("same-host Referer, no Sec-Fetch headers", map[string]string{"Referer": "http://192.168.1.20:8080/app/tables"}, true),
		Entry("same-host Origin, no Sec-Fetch headers", map[string]string{"Origin": "http://192.168.1.20:8080"}, true),
		Entry("foreign Referer", map[string]string{"Referer": "http://evil.example/page"}, false),
		Entry("same host, other port", map[string]string{"Origin": "http://192.168.1.20:9999"}, false),
		Entry("foreign Origin wins over same-host Referer", map[string]string{"Origin": "http://evil.example", "Referer": "http://192.168.1.20:8080/x"}, false),
		Entry("no Origin and no Referer", map[string]string{}, false),
		Entry("cross-site with same-host Referer", map[string]string{"Sec-Fetch-Site": "cross-site", "Referer": "http://192.168.1.20:8080/x"}, false),
		Entry("same-site with same-host Origin", map[string]string{"Sec-Fetch-Site": "same-site", "Origin": "http://192.168.1.20:8080"}, false),
		Entry("same-host Referer but navigation destination", map[string]string{"Referer": "http://192.168.1.20:8080/x", "Sec-Fetch-Dest": "document"}, false),
		Entry("same-host Referer but no-cors mode", map[string]string{"Referer": "http://192.168.1.20:8080/x", "Sec-Fetch-Mode": "navigate"}, false),
	)

	It("still refuses a same-host Referer with an API key", func() {
		Expect(decide(map[string]string{"Referer": "http://192.168.1.20:8080/x", "Authorization": "Bearer k"})).To(BeFalse())
	})
})

var _ = Describe("ownTab credentials", Label("proposals"), func() {
	const host = "localhost:8080"
	session := func(c echo.Context) {
		c.Set("_auth_session", &auth.Session{ID: "abc"})
		c.Set("auth_source", auth.UsageSourceWeb)
	}
	legacy := func(c echo.Context) { c.Set("auth_source", auth.UsageSourceLegacy) }
	tab := func(r *http.Request) {
		r.Header.Set("Sec-Fetch-Site", "same-origin")
		r.Header.Set("Sec-Fetch-Mode", "cors")
		r.Header.Set("Sec-Fetch-Dest", "empty")
	}
	staleToken := func(r *http.Request) { r.AddCookie(&http.Cookie{Name: "token", Value: "stale"}) }
	header := func(name string) func(*http.Request) {
		return func(r *http.Request) { r.Header.Set(name, "k") }
	}
	both := func(fs ...func(*http.Request)) func(*http.Request) {
		return func(r *http.Request) {
			for _, f := range fs {
				f(r)
			}
		}
	}
	decide := func(mode string, credential string, prep func(*http.Request), authenticate func(echo.Context)) bool {
		r := httptest.NewRequest("POST", "http://"+host+"/api/addons/host-grants/queue", nil)
		r.Host = host
		prep(r)
		c := echo.New().NewContext(r, httptest.NewRecorder())
		authenticate(c)
		return ownTab(c, settings{mode: mode}, contract.Actor{CredentialID: credential})
	}

	DescribeTable("named-user mode",
		func(prep func(*http.Request), authenticate func(echo.Context), want bool) {
			Expect(decide(auth.AddonModeNamedUser, "session:abc", prep, authenticate)).To(Equal(want))
		},
		Entry("session cookie only", tab, session, true),
		Entry("session cookie and a stale token cookie", both(tab, staleToken), session, true),
		Entry("token cookie authenticated the request, no session", both(tab, staleToken), legacy, false),
		Entry("Authorization header with a session", both(tab, header("Authorization")), session, false),
		Entry("X-Api-Key header with a session", both(tab, header("X-Api-Key")), session, false),
		Entry("Xi-Api-Key header with a session", both(tab, header("Xi-Api-Key")), session, false),
		Entry("session and a stale token cookie, not a same-origin fetch", staleToken, session, false),
	)

	DescribeTable("local-owner mode",
		func(prep func(*http.Request), authenticate func(echo.Context), want bool) {
			Expect(decide(auth.AddonModeLocalOwner, auth.AddonLocalOwnerID, prep, authenticate)).To(Equal(want))
		},
		Entry("launcher tab: legacy key in the token cookie", both(tab, staleToken), legacy, true),
		Entry("token cookie that no configured key matched", both(tab, staleToken), func(echo.Context) {}, false),
		Entry("launcher key with a header credential", both(tab, staleToken, header("Authorization")), legacy, false),
	)

	DescribeTable("the rule that refused",
		func(mode, credential string, prep func(*http.Request), authenticate func(echo.Context), want string) {
			r := httptest.NewRequest("POST", "http://"+host+"/x", nil)
			r.Host = host
			prep(r)
			c := echo.New().NewContext(r, httptest.NewRecorder())
			authenticate(c)
			Expect(ownTabRefusal(c, settings{mode: mode}, contract.Actor{CredentialID: credential})).To(Equal(want))
		},
		Entry("accepted", auth.AddonModeNamedUser, "session:abc", tab, session, ""),
		Entry("header", auth.AddonModeNamedUser, "session:abc", both(tab, header("Authorization")), session, "api credential header"),
		Entry("token cookie", auth.AddonModeNamedUser, "session:abc", both(tab, staleToken), legacy, "token cookie authenticated the request"),
		Entry("fetch", auth.AddonModeNamedUser, "session:abc", staleToken, session, "not a same-origin fetch"),
		Entry("credential", auth.AddonModeNamedUser, "key:abc", tab, session, "not a session credential"),
	)
})
