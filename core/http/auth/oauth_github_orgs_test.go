//go:build auth

package auth_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/labstack/echo/v4"
	"github.com/mudler/LocalAI/core/http/auth"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"gorm.io/gorm"
)

// fakeGitHub serves the GitHub endpoints that the OAuth callback calls: the
// token exchange, the user, and the org membership of the user.
type fakeGitHub struct {
	srv *httptest.Server

	mu sync.Mutex
	// memberships maps a lower-case org login to the HTTP status and the
	// membership state that GitHub returns for it. A missing org is a 404.
	memberships map[string]fakeMembership
	paths       []string
}

type fakeMembership struct {
	status int
	state  string
}

func newFakeGitHub(userID int) *fakeGitHub {
	f := &fakeGitHub{memberships: map[string]fakeMembership{}}
	f.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		f.paths = append(f.paths, r.URL.Path)
		f.mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.URL.Path == "/login/oauth/access_token":
			_ = json.NewEncoder(w).Encode(map[string]any{"access_token": "gh-token", "token_type": "bearer", "scope": "read:org,read:user,user:email"})
		case r.URL.Path == "/user":
			Expect(r.Header.Get("Authorization")).To(Equal("Bearer gh-token"))
			_ = json.NewEncoder(w).Encode(map[string]any{"id": userID, "login": "octocat", "name": "Octo Cat", "email": "octo@example.test"})
		case strings.HasPrefix(r.URL.Path, "/user/memberships/orgs/"):
			Expect(r.Header.Get("Authorization")).To(Equal("Bearer gh-token"))
			org := strings.TrimPrefix(r.URL.Path, "/user/memberships/orgs/")
			f.mu.Lock()
			m, ok := f.memberships[strings.ToLower(org)]
			f.mu.Unlock()
			if !ok {
				w.WriteHeader(http.StatusNotFound)
				_, _ = w.Write([]byte(`{"message":"Not Found"}`))
				return
			}
			w.WriteHeader(m.status)
			if m.status == http.StatusOK {
				_ = json.NewEncoder(w).Encode(map[string]any{"state": m.state, "role": "member", "organization": map[string]any{"login": org}})
			} else {
				_, _ = w.Write([]byte(`{"message":"refused"}`))
			}
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	DeferCleanup(f.srv.Close)
	return f
}

func (f *fakeGitHub) setMembership(org string, status int, state string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.memberships[strings.ToLower(org)] = fakeMembership{status: status, state: state}
}

func (f *fakeGitHub) membershipCalls() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []string
	for _, p := range f.paths {
		if strings.HasPrefix(p, "/user/memberships/") {
			out = append(out, p)
		}
	}
	return out
}

var _ = Describe("GitHub sign-in limited to organizations", func() {
	var (
		db *gorm.DB
		gh *fakeGitHub
	)

	BeforeEach(func() {
		db = testDB()
		gh = newFakeGitHub(4242)
	})

	signIn := func(params auth.OAuthParams, registrationMode, inviteCode string) *httptest.ResponseRecorder {
		m := auth.NewTestGitHubManager(gh.srv.URL, params)
		e := echo.New()
		e.GET("/api/auth/github/callback", m.CallbackHandler(auth.ProviderGitHub, db, "", registrationMode, ""))
		req := httptest.NewRequest(http.MethodGet, "/api/auth/github/callback?state=s1&code=c1", nil)
		req.AddCookie(&http.Cookie{Name: "oauth_state", Value: "s1"})
		if inviteCode != "" {
			req.AddCookie(&http.Cookie{Name: "invite_code", Value: inviteCode})
		}
		rec := httptest.NewRecorder()
		e.ServeHTTP(rec, req)
		return rec
	}
	hasSession := func(rec *httptest.ResponseRecorder) bool {
		for _, c := range rec.Result().Cookies() {
			if c.Name == "session" && c.Value != "" {
				return true
			}
		}
		return false
	}
	githubUsers := func() []auth.User {
		var users []auth.User
		Expect(db.Where("provider = ?", auth.ProviderGitHub).Find(&users).Error).To(Succeed())
		return users
	}
	loginScopes := func(params auth.OAuthParams) []string {
		params.GitHubClientID = "client-id"
		m, err := auth.NewOAuthManager("http://localhost", params)
		Expect(err).NotTo(HaveOccurred())
		e := echo.New()
		e.GET("/api/auth/github/login", m.LoginHandler(auth.ProviderGitHub))
		rec := httptest.NewRecorder()
		e.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/auth/github/login", nil))
		Expect(rec.Code).To(Equal(http.StatusTemporaryRedirect))
		u, err := url.Parse(rec.Header().Get("Location"))
		Expect(err).NotTo(HaveOccurred())
		return strings.Fields(u.Query().Get("scope"))
	}

	Describe("without allowed organizations", func() {
		It("asks GitHub for the same scopes as before", func() {
			Expect(loginScopes(auth.OAuthParams{})).To(Equal([]string{"user:email", "read:user"}))
		})

		It("signs in without a membership check", func() {
			rec := signIn(auth.OAuthParams{}, "open", "")
			Expect(rec.Header().Get("Location")).To(Equal("/app"))
			Expect(hasSession(rec)).To(BeTrue())
			Expect(gh.membershipCalls()).To(BeEmpty())
		})

		It("ignores a list of empty names", func() {
			Expect(loginScopes(auth.OAuthParams{GitHubAllowedOrgs: []string{"", " "}})).To(Equal([]string{"user:email", "read:user"}))
			rec := signIn(auth.OAuthParams{GitHubAllowedOrgs: []string{"", " "}}, "open", "")
			Expect(rec.Header().Get("Location")).To(Equal("/app"))
			Expect(gh.membershipCalls()).To(BeEmpty())
		})
	})

	Describe("with allowed organizations", func() {
		params := auth.OAuthParams{GitHubAllowedOrgs: []string{"other-org", " Kairos-IO "}}

		It("also asks GitHub for read:org", func() {
			Expect(loginScopes(params)).To(Equal([]string{"user:email", "read:user", "read:org"}))
		})

		It("signs in an active member of any listed org, whatever the case of the name", func() {
			gh.setMembership("kairos-io", http.StatusOK, "active")
			rec := signIn(params, "open", "")
			Expect(rec.Header().Get("Location")).To(Equal("/app"))
			Expect(hasSession(rec)).To(BeTrue())
			Expect(githubUsers()).To(HaveLen(1))
		})

		It("refuses the first user when not a member, so no admin is created", func() {
			rec := signIn(params, "open", "")
			Expect(rec.Code).To(Equal(http.StatusTemporaryRedirect))
			Expect(rec.Header().Get("Location")).To(Equal("/login?error=" + auth.ErrGitHubOrgRequired))
			Expect(hasSession(rec)).To(BeFalse())
			var count int64
			Expect(db.Model(&auth.User{}).Count(&count).Error).To(Succeed())
			Expect(count).To(BeZero())
			Expect(gh.membershipCalls()).To(ConsistOf("/user/memberships/orgs/other-org", "/user/memberships/orgs/kairos-io"))
		})

		It("refuses a pending invitation to the org", func() {
			gh.setMembership("kairos-io", http.StatusOK, "pending")
			rec := signIn(params, "open", "")
			Expect(rec.Header().Get("Location")).To(Equal("/login?error=" + auth.ErrGitHubOrgRequired))
			Expect(githubUsers()).To(BeEmpty())
		})

		It("refuses when the org restricts OAuth apps (403)", func() {
			gh.setMembership("kairos-io", http.StatusForbidden, "")
			rec := signIn(params, "open", "")
			Expect(rec.Header().Get("Location")).To(Equal("/login?error=" + auth.ErrGitHubOrgRequired))
			Expect(githubUsers()).To(BeEmpty())
		})

		It("refuses when GitHub cannot answer, and says the check failed", func() {
			gh.setMembership("other-org", http.StatusBadGateway, "")
			rec := signIn(params, "open", "")
			Expect(rec.Header().Get("Location")).To(Equal("/login?error=" + auth.ErrGitHubOrgCheckFailed))
			Expect(hasSession(rec)).To(BeFalse())
			Expect(githubUsers()).To(BeEmpty())
		})

		It("signs in a member when GitHub fails for another listed org", func() {
			gh.setMembership("other-org", http.StatusBadGateway, "")
			gh.setMembership("kairos-io", http.StatusOK, "active")
			rec := signIn(params, "open", "")
			Expect(rec.Header().Get("Location")).To(Equal("/app"))
		})

		It("checks again at every sign-in, so a user who left the org is refused", func() {
			gh.setMembership("kairos-io", http.StatusOK, "active")
			Expect(signIn(params, "open", "").Header().Get("Location")).To(Equal("/app"))

			gh.setMembership("kairos-io", http.StatusNotFound, "")
			rec := signIn(params, "open", "")
			Expect(rec.Header().Get("Location")).To(Equal("/login?error=" + auth.ErrGitHubOrgRequired))
			Expect(hasSession(rec)).To(BeFalse())
			Expect(githubUsers()).To(HaveLen(1), "the account stays; only the sign-in is refused")
		})

		Describe("in invite mode", func() {
			var invite string

			BeforeEach(func() {
				// A first account exists, so the next one needs an invite.
				createTestUser(db, "admin@example.test", auth.RoleAdmin, auth.ProviderLocal)
				invite = "invite-code-1"
				Expect(db.Create(&auth.InviteCode{
					ID: "inv-1", Code: auth.HashAPIKey(invite, ""), CodePrefix: "invite-c",
					ExpiresAt: time.Now().Add(time.Hour),
				}).Error).To(Succeed())
			})

			It("still wants an invite from a member", func() {
				gh.setMembership("kairos-io", http.StatusOK, "active")
				rec := signIn(params, "invite", "")
				Expect(rec.Header().Get("Location")).To(Equal("/login?error=invite_required"))
				Expect(githubUsers()).To(BeEmpty())
			})

			It("refuses a non-member with a valid invite and keeps the invite unused", func() {
				rec := signIn(params, "invite", invite)
				Expect(rec.Header().Get("Location")).To(Equal("/login?error=" + auth.ErrGitHubOrgRequired))
				Expect(githubUsers()).To(BeEmpty())
				var inv auth.InviteCode
				Expect(db.First(&inv, "id = ?", "inv-1").Error).To(Succeed())
				Expect(inv.UsedBy).To(BeNil())
			})

			It("signs in a member with a valid invite", func() {
				gh.setMembership("kairos-io", http.StatusOK, "active")
				rec := signIn(params, "invite", invite)
				Expect(rec.Header().Get("Location")).To(Equal("/app"))
				Expect(githubUsers()).To(HaveLen(1))
			})
		})
	})
})
