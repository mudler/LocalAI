// SPDX-License-Identifier: MIT

package routes_test

import (
	"bufio"
	"context"
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/labstack/echo/v4"
	"github.com/mudler/LocalAI/core/application"
	"github.com/mudler/LocalAI/core/config"
	. "github.com/mudler/LocalAI/core/http"
	authpkg "github.com/mudler/LocalAI/core/http/auth"
	"github.com/mudler/LocalAI/pkg/system"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

var _ = Describe("Auth SMTP password reset, invites, and admin test", func() {
	const secret = "test-secret-smtp"
	var (
		app      *echo.Echo
		appAt    *application.Application
		cancel   context.CancelFunc
		smtpPort int
		mailCh   chan string
		ln       net.Listener
	)

	BeforeEach(func() {
		var err error
		ln, err = net.Listen("tcp", "127.0.0.1:0")
		Expect(err).ToNot(HaveOccurred())
		_, portStr, _ := net.SplitHostPort(ln.Addr().String())
		smtpPort = 0
		for _, c := range portStr {
			smtpPort = smtpPort*10 + int(c-'0')
		}
		mailCh = make(chan string, 4)
		go func() {
			for {
				conn, err := ln.Accept()
				if err != nil {
					return
				}
				go func(c net.Conn) {
					defer c.Close()
					r := bufio.NewReader(c)
					w := func(s string) { _, _ = c.Write([]byte(s + "\r\n")) }
					w("220 localhost ESMTP")
					var buf strings.Builder
					data := false
					for {
						line, err := r.ReadString('\n')
						if err != nil {
							return
						}
						s := strings.TrimRight(line, "\r\n")
						if data {
							if s == "." {
								data = false
								w("250 OK")
							} else {
								buf.WriteString(s + "\n")
							}
							continue
						}
						u := strings.ToUpper(s)
						switch {
						case strings.HasPrefix(u, "EHLO"), strings.HasPrefix(u, "HELO"):
							w("250-localhost")
							w("250 OK")
						case u == "DATA":
							data = true
							w("354 Start")
						case u == "QUIT":
							w("221 Bye")
							mailCh <- buf.String()
							return
						default:
							w("250 OK")
						}
					}
				}(conn)
			}
		}()

		dir := GinkgoT().TempDir()
		models, backends := filepath.Join(dir, "models"), filepath.Join(dir, "backends")
		Expect(os.Mkdir(models, 0750)).To(Succeed())
		Expect(os.Mkdir(backends, 0750)).To(Succeed())
		state, err := system.GetSystemState(system.WithBackendPath(backends), system.WithModelPath(models))
		Expect(err).ToNot(HaveOccurred())

		var ctx context.Context
		ctx, cancel = context.WithCancel(context.Background())
		appAt, err = application.New(
			config.WithContext(ctx),
			config.WithSystemState(state),
			config.WithAuthEnabled(true),
			config.WithAuthDatabaseURL(":memory:"),
			config.WithAuthAPIKeyHMACSecret(secret),
			config.WithSMTPHost("127.0.0.1"),
			config.WithSMTPPort(smtpPort),
			config.WithSMTPFrom("LocalAI <noreply@example.com>"),
			config.WithSMTPTLS("none"),
		)
		Expect(err).ToNot(HaveOccurred())
		app, err = API(appAt)
		Expect(err).ToNot(HaveOccurred())
	})

	AfterEach(func() {
		if ln != nil {
			_ = ln.Close()
		}
		cancel()
	})

	It("completes forgot-password -> reset-password and invalidates the token after single use", func() {
		oldHash, err := authpkg.HashPassword("OldPassword123!")
		Expect(err).ToNot(HaveOccurred())
		user := authpkg.User{
			ID: "u-reset", Email: "alice@example.com", Name: "Alice",
			PasswordHash: oldHash, Provider: authpkg.ProviderLocal,
			Role: authpkg.RoleUser, Status: authpkg.StatusActive,
		}
		Expect(appAt.AuthDB().Create(&user).Error).To(Succeed())

		req := httptest.NewRequest(http.MethodPost, "/api/auth/forgot-password", strings.NewReader(`{"email":"alice@example.com"}`))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Sec-Fetch-Site", "same-origin")
		rec := httptest.NewRecorder()
		app.ServeHTTP(rec, req)
		Expect(rec.Code).To(Equal(http.StatusOK))

		var rawMail string
		Eventually(mailCh, 3*time.Second).Should(Receive(&rawMail))
		m := regexp.MustCompile(`token=([a-f0-9]+)`).FindStringSubmatch(rawMail)
		Expect(m).To(HaveLen(2))
		token := m[1]

		resetBody := `{"token":"` + token + `","password":"NewStrongPassword123!"}`
		req2 := httptest.NewRequest(http.MethodPost, "/api/auth/reset-password", strings.NewReader(resetBody))
		req2.Header.Set("Content-Type", "application/json")
		req2.Header.Set("Sec-Fetch-Site", "same-origin")
		rec2 := httptest.NewRecorder()
		app.ServeHTTP(rec2, req2)
		Expect(rec2.Code).To(Equal(http.StatusOK))

		var updated authpkg.User
		Expect(appAt.AuthDB().First(&updated, "id = ?", user.ID).Error).To(Succeed())
		Expect(authpkg.CheckPassword(updated.PasswordHash, "NewStrongPassword123!")).To(BeTrue())

		// Reusing the same token must fail
		req3 := httptest.NewRequest(http.MethodPost, "/api/auth/reset-password", strings.NewReader(resetBody))
		req3.Header.Set("Content-Type", "application/json")
		req3.Header.Set("Sec-Fetch-Site", "same-origin")
		rec3 := httptest.NewRecorder()
		app.ServeHTTP(rec3, req3)
		Expect(rec3.Code).To(Equal(http.StatusBadRequest))
	})

	It("sends admin test emails and invite emails when recipient email is provided", func() {
		admin := authpkg.User{ID: "u-admin", Email: "admin@example.com", Name: "Admin", Provider: authpkg.ProviderLocal, Role: authpkg.RoleAdmin, Status: authpkg.StatusActive}
		Expect(appAt.AuthDB().Create(&admin).Error).To(Succeed())
		key, _, err := authpkg.CreateAPIKey(appAt.AuthDB(), admin.ID, "admin-key", authpkg.RoleAdmin, secret, nil)
		Expect(err).ToNot(HaveOccurred())

		req := httptest.NewRequest(http.MethodPost, "/api/auth/admin/smtp/test", strings.NewReader(`{"to":"ops@example.com"}`))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Sec-Fetch-Site", "same-origin")
		req.Header.Set("Authorization", "Bearer "+key)
		rec := httptest.NewRecorder()
		app.ServeHTTP(rec, req)
		Expect(rec.Code).To(Equal(http.StatusOK))

		var testMail string
		Eventually(mailCh, 3*time.Second).Should(Receive(&testMail))
		Expect(testMail).To(ContainSubstring("To: ops@example.com"))

		reqInv := httptest.NewRequest(http.MethodPost, "/api/auth/admin/invites", strings.NewReader(`{"expiresInHours":24,"email":"newuser@example.com"}`))
		reqInv.Header.Set("Content-Type", "application/json")
		reqInv.Header.Set("Sec-Fetch-Site", "same-origin")
		reqInv.Header.Set("Authorization", "Bearer "+key)
		recInv := httptest.NewRecorder()
		app.ServeHTTP(recInv, reqInv)
		Expect(recInv.Code).To(Equal(http.StatusCreated))
		var invResp map[string]any
		Expect(json.Unmarshal(recInv.Body.Bytes(), &invResp)).To(Succeed())
		Expect(invResp["emailSent"]).To(BeTrue())

		var invMail string
		Eventually(mailCh, 3*time.Second).Should(Receive(&invMail))
		Expect(invMail).To(ContainSubstring("To: newuser@example.com"))
	})
})
