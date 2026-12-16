//go:build auth

package auth_test

import (
	"crypto"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"time"

	"github.com/coreos/go-oidc/v3/oidc"
	"github.com/labstack/echo/v4"
	"github.com/mudler/LocalAI/core/http/auth"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"gorm.io/gorm"
)

// A first OIDC sign-in with the email of a local account must not make a
// second account for the same person (#12822).
var _ = Describe("OIDC sign-in with the email of a local account", func() {
	var (
		db       *gorm.DB
		key      *ecdsa.PrivateKey
		verifier *oidc.IDTokenVerifier
		local    *auth.User
		verified bool
		tokenSrv *httptest.Server
	)

	BeforeEach(func() {
		db = testDB()
		var err error
		key, err = ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
		Expect(err).NotTo(HaveOccurred())
		verifier = oidc.NewVerifier(testOIDCIssuer, &oidc.StaticKeySet{PublicKeys: []crypto.PublicKey{key.Public()}}, &oidc.Config{
			ClientID: testOIDCClientID, SupportedSigningAlgs: auth.OIDCSupportedSigningAlgs(),
		})
		local = createTestUser(db, "person@example.test", auth.RoleAdmin, auth.ProviderLocal)
		verified = true
		tokenSrv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			idToken := signES256IDToken(key, map[string]any{
				"iss": testOIDCIssuer, "sub": "oidc-subject-1", "aud": testOIDCClientID,
				"email": "Person@Example.test", "email_verified": verified, "name": "Person",
				"iat": time.Now().Unix(), "exp": time.Now().Add(time.Hour).Unix(),
			})
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{"access_token": "at", "token_type": "Bearer", "expires_in": 3600, "id_token": idToken})
		}))
		DeferCleanup(tokenSrv.Close)
	})

	signIn := func(params auth.OAuthParams) *httptest.ResponseRecorder {
		params.OIDCClientID = testOIDCClientID
		m := auth.NewTestOIDCManager(tokenSrv.URL, verifier, params)
		e := echo.New()
		e.GET("/api/auth/oidc/callback", m.CallbackHandler(auth.ProviderOIDC, db, "", "open", ""))
		req := httptest.NewRequest(http.MethodGet, "/api/auth/oidc/callback?state=s1&code=c1", nil)
		req.AddCookie(&http.Cookie{Name: "oauth_state", Value: "s1"})
		rec := httptest.NewRecorder()
		e.ServeHTTP(rec, req)
		return rec
	}
	usersWithEmail := func() []auth.User {
		var users []auth.User
		Expect(db.Where("LOWER(email) = ?", "person@example.test").Find(&users).Error).To(Succeed())
		return users
	}
	sessionUser := func(rec *httptest.ResponseRecorder) string {
		for _, c := range rec.Result().Cookies() {
			if c.Name == "session" && c.Value != "" {
				u, _ := auth.ValidateSession(db, c.Value, "")
				Expect(u).NotTo(BeNil())
				return u.ID
			}
		}
		return ""
	}

	It("refuses the sign-in by default and makes no second account", func() {
		rec := signIn(auth.OAuthParams{LocalAuth: true})
		Expect(rec.Code).To(Equal(http.StatusTemporaryRedirect))
		Expect(rec.Header().Get("Location")).To(Equal("/login?error=" + auth.ErrLocalAccountExists))
		Expect(usersWithEmail()).To(HaveLen(1))
		Expect(sessionUser(rec)).To(BeEmpty())
	})

	It("signs in to the local account when linking is allowed and the email is verified", func() {
		rec := signIn(auth.OAuthParams{LocalAuth: true, LinkVerifiedEmail: true})
		Expect(rec.Code).To(Equal(http.StatusTemporaryRedirect))
		Expect(rec.Header().Get("Location")).To(Equal("/app"))
		Expect(usersWithEmail()).To(HaveLen(1))
		Expect(sessionUser(rec)).To(Equal(local.ID))
		var after auth.User
		Expect(db.First(&after, "id = ?", local.ID).Error).To(Succeed())
		Expect(after.Provider).To(Equal(auth.ProviderLocal), "the local account keeps its provider and its password sign-in")
	})

	It("refuses an unverified email even when linking is allowed", func() {
		verified = false
		rec := signIn(auth.OAuthParams{LocalAuth: true, LinkVerifiedEmail: true})
		Expect(rec.Header().Get("Location")).To(Equal("/login?error=" + auth.ErrLocalAccountExists))
		Expect(usersWithEmail()).To(HaveLen(1))
	})

	It("keeps the old behaviour when local sign-in is disabled", func() {
		rec := signIn(auth.OAuthParams{LocalAuth: false})
		Expect(rec.Header().Get("Location")).To(Equal("/app"))
		Expect(usersWithEmail()).To(HaveLen(2))
	})

	It("signs in an OIDC account that already exists, whatever the local accounts", func() {
		Expect(db.Create(&auth.User{ID: "oidc-user", Email: "person@example.test", Provider: auth.ProviderOIDC, Subject: "oidc-subject-1",
			Role: auth.RoleUser, Status: auth.StatusActive}).Error).To(Succeed())
		rec := signIn(auth.OAuthParams{LocalAuth: true})
		Expect(rec.Header().Get("Location")).To(Equal("/app"))
		Expect(sessionUser(rec)).To(Equal("oidc-user"))
	})
})
