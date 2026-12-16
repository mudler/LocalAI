// SPDX-License-Identifier: MIT

package authcmd

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/alecthomas/kong"
	"github.com/mudler/LocalAI/core/http/auth"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"gorm.io/gorm"
)

func TestAuthCommand(t *testing.T) {
	RegisterFailHandler(Fail)
	RunSpecs(t, "Auth recovery command")
}

const newPassword = "Cobalt!Otter-7391-Orchard"

var _ = Describe("Password recovery", func() {
	var db *gorm.DB
	var path string
	var originalHash string
	BeforeEach(func() {
		path = filepath.Join(GinkgoT().TempDir(), "database.db")
		var err error
		db, err = auth.InitDB(path)
		Expect(err).NotTo(HaveOccurred())
		conn, err := db.DB()
		Expect(err).NotTo(HaveOccurred())
		DeferCleanup(conn.Close)
		originalHash, err = auth.HashPassword("Previous!Orchard-7391")
		Expect(err).NotTo(HaveOccurred())
		for _, id := range []string{"admin", "other"} {
			Expect(db.Create(&auth.User{ID: id, Email: id + "@example.com", Provider: auth.ProviderLocal, Role: "admin", PasswordHash: originalHash}).Error).To(Succeed())
			Expect(db.Create(&auth.Session{ID: id, UserID: id}).Error).To(Succeed())
			Expect(db.Create(&auth.PasswordResetToken{ID: id, UserID: id, TokenHash: id}).Error).To(Succeed())
			Expect(db.Create(&auth.UserAPIKey{ID: id, UserID: id, KeyHash: id}).Error).To(Succeed())
		}
	})

	It("resets the sole target through the command while preserving other accounts and API keys", func() {
		cmd := ResetPasswordCommand{Email: " ADMIN@example.com ", DataPath: filepath.Dir(path), PasswordStdin: true}
		var out bytes.Buffer
		Expect(cmd.run(strings.NewReader(newPassword+"\r\n"), &out, nil)).To(Succeed())
		Expect(out.String()).To(ContainSubstring("revoked"))
		Expect(out.String()).NotTo(ContainSubstring(newPassword))
		var user auth.User
		Expect(db.First(&user, "id = ?", "admin").Error).To(Succeed())
		Expect(auth.CheckPassword(user.PasswordHash, newPassword)).To(BeTrue())
		Expect(user.Role).To(Equal("admin"))
		Expect(user.Status).To(Equal(auth.StatusActive))
		for _, model := range []any{&auth.Session{}, &auth.PasswordResetToken{}} {
			var count int64
			Expect(db.Model(model).Where("user_id = ?", "admin").Count(&count).Error).To(Succeed())
			Expect(count).To(BeZero())
			Expect(db.Model(model).Where("user_id = ?", "other").Count(&count).Error).To(Succeed())
			Expect(count).To(Equal(int64(1)))
		}
		var other auth.User
		Expect(db.First(&other, "id = ?", "other").Error).To(Succeed())
		Expect(other.PasswordHash).To(Equal(originalHash))
		var count int64
		Expect(db.Model(&auth.UserAPIKey{}).Count(&count).Error).To(Succeed())
		Expect(count).To(Equal(int64(2)))
	})

	It("uses an explicit database over the data path", func() {
		cmd := ResetPasswordCommand{Email: "admin@example.com", AuthDatabaseURL: path, DataPath: "/missing", PasswordStdin: true}
		Expect(cmd.run(strings.NewReader(newPassword), &bytes.Buffer{}, nil)).To(Succeed())
	})

	It("rejects unknown, ambiguous and externally managed accounts", func() {
		Expect(resetPassword(db, "missing@example.com", newPassword)).To(MatchError("account not found"))
		Expect(db.Model(&auth.User{}).Where("id = ?", "admin").Update("provider", auth.ProviderOIDC).Error).To(Succeed())
		Expect(resetPassword(db, "admin@example.com", newPassword)).To(MatchError(ContainSubstring("only available for local")))
		Expect(db.Create(&auth.User{ID: "duplicate", Email: "admin@example.com", Provider: auth.ProviderLocal}).Error).To(Succeed())
		Expect(resetPassword(db, "admin@example.com", newPassword)).To(MatchError(ContainSubstring("multiple accounts")))
	})

	It("rolls back password and session changes if token revocation fails", func() {
		Expect(db.Exec("CREATE TRIGGER reject_token_delete BEFORE DELETE ON password_reset_tokens BEGIN SELECT RAISE(ABORT, 'injected failure'); END").Error).To(Succeed())
		Expect(resetPassword(db, "admin@example.com", newPassword)).To(MatchError(ContainSubstring("revoke reset tokens")))
		var user auth.User
		Expect(db.First(&user, "id = ?", "admin").Error).To(Succeed())
		Expect(user.PasswordHash).To(Equal(originalHash))
		var count int64
		Expect(db.Model(&auth.Session{}).Where("user_id = ?", "admin").Count(&count).Error).To(Succeed())
		Expect(count).To(Equal(int64(1)))
	})

	It("rejects weak passwords without changing the account", func() {
		Expect(resetPassword(db, "admin@example.com", "weak")).To(MatchError(auth.ErrPasswordTooShort))
		var user auth.User
		Expect(db.First(&user, "id = ?", "admin").Error).To(Succeed())
		Expect(user.PasswordHash).To(Equal(originalHash))
	})

	It("does not create a database at a wrong path", func() {
		missing := filepath.Join(GinkgoT().TempDir(), "missing.db")
		_, err := openDatabase(missing)
		Expect(err).To(HaveOccurred())
		_, err = os.Stat(missing)
		Expect(os.IsNotExist(err)).To(BeTrue())
	})
})

var _ = Describe("Password input and flags", func() {
	It("confirms hidden input and rejects mismatches and read errors", func() {
		calls := 0
		password, err := readPassword(nil, false, func(string) ([]byte, error) { calls++; return []byte(newPassword), nil })
		Expect(err).NotTo(HaveOccurred())
		Expect(password).To(Equal(newPassword))
		Expect(calls).To(Equal(2))
		_, err = readPassword(nil, false, func(string) ([]byte, error) { calls++; return []byte(strings.Repeat("a", calls)), nil })
		Expect(err).To(MatchError("passwords do not match"))
		_, err = readPassword(nil, false, func(string) ([]byte, error) { return nil, errors.New("read failed") })
		Expect(err).To(MatchError("read failed"))
	})
	It("preserves spaces and rejects multiline or oversized stdin", func() {
		password, err := readPassword(strings.NewReader("  "+newPassword+"  \n"), true, nil)
		Expect(err).NotTo(HaveOccurred())
		Expect(password).To(Equal("  " + newPassword + "  "))
		_, err = readPassword(strings.NewReader(newPassword+"\nextra"), true, nil)
		Expect(err).To(HaveOccurred())
		password, err = readPassword(strings.NewReader(strings.Repeat("x", 1000)), true, nil)
		Expect(err).NotTo(HaveOccurred())
		Expect(auth.ValidatePasswordStrength(password)).To(MatchError(auth.ErrPasswordTooLong))
	})
	It("parses the command and server database environment", func() {
		GinkgoT().Setenv("LOCALAI_AUTH_DATABASE_URL", "postgres://example/auth")
		GinkgoT().Setenv("LOCALAI_DATA_PATH", "/srv/localai")
		var cmd Command
		parser, err := kong.New(&cmd, kong.Vars{"basepath": "/tmp/localai"})
		Expect(err).NotTo(HaveOccurred())
		_, err = parser.Parse([]string{"reset-password", "--email", "admin@example.com", "--password-stdin"})
		Expect(err).NotTo(HaveOccurred())
		Expect(cmd.ResetPassword.AuthDatabaseURL).To(Equal("postgres://example/auth"))
		// type:"path" makes the value absolute, which on Windows adds a drive.
		dataPath, err := filepath.Abs("/srv/localai")
		Expect(err).NotTo(HaveOccurred())
		Expect(cmd.ResetPassword.DataPath).To(Equal(dataPath))
		Expect(cmd.ResetPassword.PasswordStdin).To(BeTrue())
	})
})
