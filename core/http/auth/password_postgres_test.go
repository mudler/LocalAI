//go:build auth

package auth_test

import (
	"errors"
	"os"
	"time"

	"github.com/mudler/LocalAI/core/http/auth"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

var _ = Describe("password ordering on PostgreSQL", func() {
	It("holds the user row until a reset commits", func() {
		url := os.Getenv("LOCALAI_TEST_POSTGRES_URL")
		if url == "" {
			Skip("LOCALAI_TEST_POSTGRES_URL is not set")
		}
		db, err := auth.InitDB(url)
		Expect(err).NotTo(HaveOccurred())
		sqlDB, err := db.DB()
		Expect(err).NotTo(HaveOccurred())
		DeferCleanup(func() { _ = sqlDB.Close() })
		user := createTestUser(db, "postgres-race@example.com", auth.RoleUser, auth.ProviderLocal)
		DeferCleanup(func() { _ = db.Delete(&auth.User{}, "id = ?", user.ID).Error })

		hash, err := auth.HashPassword("Postgres-Reset!7391-Orchard")
		Expect(err).NotTo(HaveOccurred())
		tx := db.Begin()
		Expect(tx.Error).NotTo(HaveOccurred())
		_, err = auth.ReplacePasswordInTransaction(tx, user.ID, hash, nil)
		Expect(err).NotTo(HaveOccurred())

		result := make(chan error, 1)
		started := make(chan struct{})
		go func() {
			close(started)
			_, createErr := auth.CreatePasswordSession(db, user.ID, user.CredentialVersion, "postgres-race-secret")
			result <- createErr
		}()
		<-started
		select {
		case <-result:
			_ = tx.Rollback()
			Fail("session creation passed the uncommitted credential change")
		case <-time.After(100 * time.Millisecond):
		}
		Expect(tx.Commit().Error).To(Succeed())
		Expect(errors.Is(<-result, auth.ErrCredentialsChanged)).To(BeTrue())

		var count int64
		Expect(db.Model(&auth.Session{}).Where("user_id = ?", user.ID).Count(&count).Error).To(Succeed())
		Expect(count).To(BeZero())
	})
})
