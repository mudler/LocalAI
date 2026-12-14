//go:build auth

package auth_test

import (
	"errors"
	"time"

	"github.com/mudler/LocalAI/core/http/auth"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

var _ = Describe("Password and session ordering", func() {
	const secret = "credential-generation-test-secret"

	It("rejects a login whose password was verified before a reset", func() {
		db := testDB()
		oldHash, err := auth.HashPassword("Old-Password!7391-Orchard")
		Expect(err).NotTo(HaveOccurred())
		user := createTestUser(db, "race@example.com", auth.RoleUser, auth.ProviderLocal)
		Expect(db.Model(user).Update("password_hash", oldHash).Error).To(Succeed())
		Expect(db.First(user, "id = ?", user.ID).Error).To(Succeed())

		// This snapshot represents a login that completed bcrypt verification
		// while the old password was still current.
		verifiedVersion := user.CredentialVersion
		Expect(auth.CheckPassword(user.PasswordHash, "Old-Password!7391-Orchard")).To(BeTrue())

		newHash, err := auth.HashPassword("New-Password!8264-Meadow")
		Expect(err).NotTo(HaveOccurred())
		Expect(auth.ReplacePassword(db, user.ID, newHash)).To(Succeed())

		_, err = auth.CreatePasswordSession(db, user.ID, verifiedVersion, secret)
		Expect(errors.Is(err, auth.ErrCredentialsChanged)).To(BeTrue())

		var count int64
		Expect(db.Model(&auth.Session{}).Where("user_id = ?", user.ID).Count(&count).Error).To(Succeed())
		Expect(count).To(BeZero())
	})

	It("prevents a stale self-service change from overwriting a reset", func() {
		db := testDB()
		user := createTestUser(db, "change-race@example.com", auth.RoleUser, auth.ProviderLocal)
		staleVersion := user.CredentialVersion

		resetHash, err := auth.HashPassword("Admin-Reset!7391-Orchard")
		Expect(err).NotTo(HaveOccurred())
		Expect(auth.ReplacePassword(db, user.ID, resetHash)).To(Succeed())

		staleHash, err := auth.HashPassword("Stale-Change!8264-Meadow")
		Expect(err).NotTo(HaveOccurred())
		_, err = auth.ChangePassword(db, user.ID, staleHash, staleVersion, secret)
		Expect(errors.Is(err, auth.ErrCredentialsChanged)).To(BeTrue())

		var fresh auth.User
		Expect(db.First(&fresh, "id = ?", user.ID).Error).To(Succeed())
		Expect(auth.CheckPassword(fresh.PasswordHash, "Admin-Reset!7391-Orchard")).To(BeTrue())
	})

	It("rejects a stale session even if its row survives revocation", func() {
		db := testDB()
		user := createTestUser(db, "stale-session@example.com", auth.RoleUser, auth.ProviderLocal)
		token, err := auth.CreateSession(db, user.ID, secret)
		Expect(err).NotTo(HaveOccurred())
		hash := auth.HashAPIKey(token, secret)
		var stale auth.Session
		Expect(db.First(&stale, "id = ?", hash).Error).To(Succeed())

		newHash, err := auth.HashPassword("Reset-Password!7391-Orchard")
		Expect(err).NotTo(HaveOccurred())
		Expect(auth.ReplacePassword(db, user.ID, newHash)).To(Succeed())

		stale.ExpiresAt = time.Now().Add(time.Hour)
		Expect(db.Create(&stale).Error).To(Succeed())
		found, session := auth.ValidateSession(db, token, secret)
		Expect(found).To(BeNil())
		Expect(session).To(BeNil())
	})

	It("creates the replacement session at the new credential version", func() {
		db := testDB()
		user := createTestUser(db, "fresh-session@example.com", auth.RoleUser, auth.ProviderLocal)
		newHash, err := auth.HashPassword("Changed-Password!7391-Orchard")
		Expect(err).NotTo(HaveOccurred())
		token, err := auth.ChangePassword(db, user.ID, newHash, user.CredentialVersion, secret)
		Expect(err).NotTo(HaveOccurred())

		found, session := auth.ValidateSession(db, token, secret)
		Expect(found).NotTo(BeNil())
		Expect(session.CredentialVersion).To(Equal(found.CredentialVersion))
		Expect(found.CredentialVersion).To(Equal(uint64(1)))
	})
})
