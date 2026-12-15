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

var _ = Describe("OIDC sign-in at the user limit", func() {
	var (
		db        *gorm.DB
		signIn    func(subject string) *httptest.ResponseRecorder
		countOIDC func() int64
	)

	BeforeEach(func() {
		db = testDB()
		DeferCleanup(func() { auth.SetUserLimitSource(nil) })
		key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
		Expect(err).NotTo(HaveOccurred())
		verifier := oidc.NewVerifier(testOIDCIssuer, &oidc.StaticKeySet{PublicKeys: []crypto.PublicKey{key.Public()}}, &oidc.Config{
			ClientID: testOIDCClientID, SupportedSigningAlgs: auth.OIDCSupportedSigningAlgs(),
		})
		subject := "oidc-subject-1"
		tokenSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			idToken := signES256IDToken(key, map[string]any{
				"iss": testOIDCIssuer, "sub": subject, "aud": testOIDCClientID,
				"email": "limit@example.test", "email_verified": true, "name": "Limit",
				"iat": time.Now().Unix(), "exp": time.Now().Add(time.Hour).Unix(),
			})
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{"access_token": "at", "token_type": "Bearer", "expires_in": 3600, "id_token": idToken})
		}))
		DeferCleanup(tokenSrv.Close)
		signIn = func(sub string) *httptest.ResponseRecorder {
			subject = sub
			m := auth.NewTestOIDCManager(tokenSrv.URL, verifier, auth.OAuthParams{OIDCClientID: testOIDCClientID})
			e := echo.New()
			e.GET("/api/auth/oidc/callback", m.CallbackHandler(auth.ProviderOIDC, db, "", "open", ""))
			req := httptest.NewRequest(http.MethodGet, "/api/auth/oidc/callback?state=s1&code=c1", nil)
			req.AddCookie(&http.Cookie{Name: "oauth_state", Value: "s1"})
			rec := httptest.NewRecorder()
			e.ServeHTTP(rec, req)
			return rec
		}
		countOIDC = func() int64 {
			var n int64
			Expect(db.Model(&auth.User{}).Where("provider = ?", auth.ProviderOIDC).Count(&n).Error).To(Succeed())
			return n
		}
		createTestUser(db, "someone@example.test", auth.RoleAdmin, auth.ProviderLocal)
		auth.SetUserLimitSource(func() int { return 2 })
	})

	It("lets a first sign-in take the last place, then refuses the next one", func() {
		rec := signIn("oidc-subject-1")
		Expect(rec.Header().Get("Location")).To(Equal("/app"))
		Expect(countOIDC()).To(Equal(int64(1)))

		rec = signIn("oidc-subject-2")
		Expect(rec.Code).To(Equal(http.StatusTemporaryRedirect))
		Expect(rec.Header().Get("Location")).To(Equal("/login?error=user_limit_reached"))
		Expect(countOIDC()).To(Equal(int64(1)), "a refused sign-in creates no account")
	})

	It("still signs in a returning user at the limit", func() {
		Expect(signIn("oidc-subject-1").Header().Get("Location")).To(Equal("/app"))
		rec := signIn("oidc-subject-1")
		Expect(rec.Header().Get("Location")).To(Equal("/app"))
		Expect(countOIDC()).To(Equal(int64(1)))
	})
})
