//go:build auth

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
	"strconv"
	"strings"
	"sync"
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

// fakeSMTPServer accepts SMTP sessions and sends each message body on mails.
// With stall set, it accepts connections and never answers, like a server
// that hangs.
type fakeSMTPServer struct {
	ln    net.Listener
	mails chan string
	stall bool

	mu    sync.Mutex
	conns []net.Conn
}

func startFakeSMTPServer(stall bool) *fakeSMTPServer {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	Expect(err).ToNot(HaveOccurred())
	s := &fakeSMTPServer{ln: ln, mails: make(chan string, 8), stall: stall}
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			s.mu.Lock()
			s.conns = append(s.conns, conn)
			s.mu.Unlock()
			if !stall {
				go s.serve(conn)
			}
		}
	}()
	return s
}

func (s *fakeSMTPServer) port() int {
	_, portStr, _ := net.SplitHostPort(s.ln.Addr().String())
	port, err := strconv.Atoi(portStr)
	Expect(err).ToNot(HaveOccurred())
	return port
}

func (s *fakeSMTPServer) close() {
	_ = s.ln.Close()
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, c := range s.conns {
		_ = c.Close()
	}
}

func (s *fakeSMTPServer) serve(c net.Conn) {
	defer c.Close()
	r := bufio.NewReader(c)
	w := func(line string) { _, _ = c.Write([]byte(line + "\r\n")) }
	w("220 localhost ESMTP")
	var buf strings.Builder
	data := false
	for {
		line, err := r.ReadString('\n')
		if err != nil {
			return
		}
		line = strings.TrimRight(line, "\r\n")
		if data {
			if line == "." {
				data = false
				w("250 OK")
			} else {
				buf.WriteString(line + "\n")
			}
			continue
		}
		upper := strings.ToUpper(line)
		switch {
		case strings.HasPrefix(upper, "EHLO"), strings.HasPrefix(upper, "HELO"):
			w("250-localhost")
			w("250 OK")
		case upper == "DATA":
			data = true
			w("354 Start")
		case upper == "QUIT":
			w("221 Bye")
			s.mails <- buf.String()
			return
		default:
			w("250 OK")
		}
	}
}

var resetTokenRe = regexp.MustCompile(`/reset-password\?token=([a-f0-9]+)`)

var _ = Describe("Auth SMTP password reset, invites, and admin test", func() {
	const (
		secret  = "test-secret-smtp"
		baseURL = "https://localai.example.com"
	)
	var (
		app    *echo.Echo
		appAt  *application.Application
		cancel context.CancelFunc
		smtp   *fakeSMTPServer
	)

	// start runs LocalAI with auth and SMTP pointed at the fake server. An
	// empty external base URL leaves it unset.
	start := func(externalBaseURL string, stall bool) {
		smtp = startFakeSMTPServer(stall)

		dir := GinkgoT().TempDir()
		models, backends := filepath.Join(dir, "models"), filepath.Join(dir, "backends")
		Expect(os.Mkdir(models, 0750)).To(Succeed())
		Expect(os.Mkdir(backends, 0750)).To(Succeed())
		state, err := system.GetSystemState(system.WithBackendPath(backends), system.WithModelPath(models))
		Expect(err).ToNot(HaveOccurred())

		var ctx context.Context
		ctx, cancel = context.WithCancel(context.Background())
		opts := []config.AppOption{
			config.WithContext(ctx),
			config.WithSystemState(state),
			config.WithAuthEnabled(true),
			config.WithAuthDatabaseURL(":memory:"),
			config.WithAuthAPIKeyHMACSecret(secret),
			config.WithSMTPHost("127.0.0.1"),
			config.WithSMTPPort(smtp.port()),
			config.WithSMTPFrom("LocalAI <noreply@example.com>"),
			config.WithSMTPTLS("none"),
		}
		if externalBaseURL != "" {
			opts = append(opts, config.WithExternalBaseURL(externalBaseURL))
		}
		appAt, err = application.New(opts...)
		Expect(err).ToNot(HaveOccurred())
		app, err = API(appAt)
		Expect(err).ToNot(HaveOccurred())
	}

	AfterEach(func() {
		if smtp != nil {
			smtp.close()
		}
		if cancel != nil {
			cancel()
		}
	})

	post := func(path, body string, headers map[string]string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodPost, path, strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Sec-Fetch-Site", "same-origin")
		for k, v := range headers {
			req.Header.Set(k, v)
		}
		rec := httptest.NewRecorder()
		app.ServeHTTP(rec, req)
		return rec
	}

	createLocalUser := func(id, email string) authpkg.User {
		hash, err := authpkg.HashPassword("OldPassword123!")
		Expect(err).ToNot(HaveOccurred())
		user := authpkg.User{
			ID: id, Email: email, Name: id,
			PasswordHash: hash, Provider: authpkg.ProviderLocal,
			Role: authpkg.RoleUser, Status: authpkg.StatusActive,
		}
		Expect(appAt.AuthDB().Create(&user).Error).To(Succeed())
		return user
	}

	resetTokenFrom := func(mail string) string {
		m := resetTokenRe.FindStringSubmatch(mail)
		Expect(m).To(HaveLen(2), "no reset link in mail: %s", mail)
		return m[1]
	}

	resetBody := func(token, password string) string {
		return `{"token":"` + token + `","password":"` + password + `"}`
	}

	Context("with the external base URL set", func() {
		BeforeEach(func() { start(baseURL, false) })

		It("completes forgot-password -> reset-password and invalidates the token after single use", func() {
			user := createLocalUser("u-reset", "alice@example.com")

			rec := post("/api/auth/forgot-password", `{"email":"alice@example.com"}`, nil)
			Expect(rec.Code).To(Equal(http.StatusOK))

			var rawMail string
			Eventually(smtp.mails, 3*time.Second).Should(Receive(&rawMail))
			token := resetTokenFrom(rawMail)

			Expect(post("/api/auth/reset-password", resetBody(token, "NewStrongPassword123!"), nil).Code).To(Equal(http.StatusOK))

			var updated authpkg.User
			Expect(appAt.AuthDB().First(&updated, "id = ?", user.ID).Error).To(Succeed())
			Expect(authpkg.CheckPassword(updated.PasswordHash, "NewStrongPassword123!")).To(BeTrue())

			Expect(post("/api/auth/reset-password", resetBody(token, "OtherStrongPassword123!"), nil).Code).To(Equal(http.StatusBadRequest))
		})

		It("builds the reset link from the configured base URL, never from the request headers", func() {
			createLocalUser("u-host", "carol@example.com")

			rec := post("/api/auth/forgot-password", `{"email":"carol@example.com"}`, map[string]string{
				"X-Forwarded-Host":  "attacker.example.net",
				"X-Forwarded-Proto": "https",
				"Forwarded":         "host=attacker.example.net;proto=https",
			})
			Expect(rec.Code).To(Equal(http.StatusOK))

			var rawMail string
			Eventually(smtp.mails, 3*time.Second).Should(Receive(&rawMail))
			Expect(rawMail).To(ContainSubstring(baseURL + "/reset-password?token="))
			Expect(rawMail).ToNot(ContainSubstring("attacker.example.net"))
		})

		It("invalidates the older reset link when a new one is issued", func() {
			createLocalUser("u-twice", "dave@example.com")

			Expect(post("/api/auth/forgot-password", `{"email":"dave@example.com"}`, nil).Code).To(Equal(http.StatusOK))
			var first string
			Eventually(smtp.mails, 3*time.Second).Should(Receive(&first))

			Expect(post("/api/auth/forgot-password", `{"email":"dave@example.com"}`, nil).Code).To(Equal(http.StatusOK))
			var second string
			Eventually(smtp.mails, 3*time.Second).Should(Receive(&second))

			oldToken, newToken := resetTokenFrom(first), resetTokenFrom(second)
			Expect(oldToken).ToNot(Equal(newToken))

			Expect(post("/api/auth/reset-password", resetBody(oldToken, "NewStrongPassword123!"), nil).Code).To(Equal(http.StatusBadRequest))
			Expect(post("/api/auth/reset-password", resetBody(newToken, "NewStrongPassword123!"), nil).Code).To(Equal(http.StatusOK))
		})

		It("answers the same whether or not the account exists", func() {
			createLocalUser("u-exists", "erin@example.com")

			known := post("/api/auth/forgot-password", `{"email":"erin@example.com"}`, nil)
			unknown := post("/api/auth/forgot-password", `{"email":"nobody@example.com"}`, nil)

			Expect(unknown.Code).To(Equal(known.Code))
			Expect(unknown.Body.String()).To(Equal(known.Body.String()))

			// Only the existing account gets a mail.
			Eventually(smtp.mails, 3*time.Second).Should(Receive(ContainSubstring("To: erin@example.com")))
			Consistently(smtp.mails, 500*time.Millisecond).ShouldNot(Receive())
		})

		It("sends admin test emails and invite emails when recipient email is provided", func() {
			admin := authpkg.User{ID: "u-admin", Email: "admin@example.com", Name: "Admin", Provider: authpkg.ProviderLocal, Role: authpkg.RoleAdmin, Status: authpkg.StatusActive}
			Expect(appAt.AuthDB().Create(&admin).Error).To(Succeed())
			key, _, err := authpkg.CreateAPIKey(appAt.AuthDB(), admin.ID, "admin-key", authpkg.RoleAdmin, secret, nil)
			Expect(err).ToNot(HaveOccurred())
			bearer := map[string]string{"Authorization": "Bearer " + key}

			Expect(post("/api/auth/admin/smtp/test", `{"to":"ops@example.com"}`, bearer).Code).To(Equal(http.StatusOK))
			var testMail string
			Eventually(smtp.mails, 3*time.Second).Should(Receive(&testMail))
			Expect(testMail).To(ContainSubstring("To: ops@example.com"))

			recInv := post("/api/auth/admin/invites", `{"expiresInHours":24,"email":"newuser@example.com"}`, bearer)
			Expect(recInv.Code).To(Equal(http.StatusCreated))
			var invResp map[string]any
			Expect(json.Unmarshal(recInv.Body.Bytes(), &invResp)).To(Succeed())
			Expect(invResp["emailSent"]).To(BeTrue())

			var invMail string
			Eventually(smtp.mails, 3*time.Second).Should(Receive(&invMail))
			Expect(invMail).To(ContainSubstring("To: newuser@example.com"))
			Expect(invMail).To(ContainSubstring(baseURL + "/invite/"))
		})
	})

	Context("with a stalled SMTP server", func() {
		BeforeEach(func() { start(baseURL, true) })

		It("answers a reset request for an existing account without waiting for the mail", func() {
			createLocalUser("u-slow", "frank@example.com")

			began := time.Now()
			rec := post("/api/auth/forgot-password", `{"email":"frank@example.com"}`, nil)
			Expect(rec.Code).To(Equal(http.StatusOK))
			Expect(time.Since(began)).To(BeNumerically("<", 2*time.Second))
		})
	})

	Context("without the external base URL", func() {
		BeforeEach(func() { start("", false) })

		It("sends no reset or invite emails", func() {
			createLocalUser("u-nobase", "grace@example.com")

			status := httptest.NewRecorder()
			app.ServeHTTP(status, httptest.NewRequest(http.MethodGet, "/api/auth/status", nil))
			var statusResp map[string]any
			Expect(json.Unmarshal(status.Body.Bytes(), &statusResp)).To(Succeed())
			Expect(statusResp["smtpEnabled"]).To(BeFalse())

			rec := post("/api/auth/forgot-password", `{"email":"grace@example.com"}`, map[string]string{
				"Host":             "attacker.example.net",
				"X-Forwarded-Host": "attacker.example.net",
			})
			Expect(rec.Code).To(Equal(http.StatusServiceUnavailable))

			admin := authpkg.User{ID: "u-admin2", Email: "admin2@example.com", Name: "Admin", Provider: authpkg.ProviderLocal, Role: authpkg.RoleAdmin, Status: authpkg.StatusActive}
			Expect(appAt.AuthDB().Create(&admin).Error).To(Succeed())
			key, _, err := authpkg.CreateAPIKey(appAt.AuthDB(), admin.ID, "admin-key", authpkg.RoleAdmin, secret, nil)
			Expect(err).ToNot(HaveOccurred())
			recInv := post("/api/auth/admin/invites", `{"expiresInHours":24,"email":"newuser@example.com"}`, map[string]string{"Authorization": "Bearer " + key})
			Expect(recInv.Code).To(Equal(http.StatusCreated))
			var invResp map[string]any
			Expect(json.Unmarshal(recInv.Body.Bytes(), &invResp)).To(Succeed())
			Expect(invResp["emailSent"]).To(BeFalse())

			Consistently(smtp.mails, 500*time.Millisecond).ShouldNot(Receive())
		})
	})
})
