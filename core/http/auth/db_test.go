//go:build auth

package auth_test

import (
	"path/filepath"
	"time"

	"github.com/mudler/LocalAI/core/http/auth"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

var _ = Describe("InitDB", func() {
	Context("SQLite", func() {
		It("creates all tables with in-memory SQLite", func() {
			db, err := auth.InitDB(":memory:")
			Expect(err).ToNot(HaveOccurred())
			Expect(db).ToNot(BeNil())

			// Verify tables exist
			Expect(db.Migrator().HasTable(&auth.User{})).To(BeTrue())
			Expect(db.Migrator().HasTable(&auth.Session{})).To(BeTrue())
			Expect(db.Migrator().HasTable(&auth.UserAPIKey{})).To(BeTrue())
		})

		It("is idempotent - running twice does not error", func() {
			db, err := auth.InitDB(":memory:")
			Expect(err).ToNot(HaveOccurred())

			// Re-migrate on same DB should succeed
			err = db.AutoMigrate(&auth.User{}, &auth.Session{}, &auth.UserAPIKey{})
			Expect(err).ToNot(HaveOccurred())
		})

		It("creates composite index on users(provider, subject)", func() {
			db, err := auth.InitDB(":memory:")
			Expect(err).ToNot(HaveOccurred())

			// Insert a user to verify the index doesn't prevent normal operations
			user := &auth.User{
				ID:       "test-1",
				Provider: auth.ProviderGitHub,
				Subject:  "12345",
				Role:     "admin",
				Status:   auth.StatusActive,
			}
			Expect(db.Create(user).Error).ToNot(HaveOccurred())

			// Query using the indexed columns should work
			var found auth.User
			Expect(db.Where("provider = ? AND subject = ?", auth.ProviderGitHub, "12345").First(&found).Error).ToNot(HaveOccurred())
			Expect(found.ID).To(Equal("test-1"))
		})

		It("creates the peer-to-peer pairing tables", func() {
			db, err := auth.InitDB(":memory:")
			Expect(err).ToNot(HaveOccurred())

			Expect(db.Migrator().HasTable("p2p_invites")).To(BeTrue())
			Expect(db.Migrator().HasTable("p2p_devices")).To(BeTrue())
		})

		It("opens an existing database file again", func() {
			path := filepath.Join(GinkgoT().TempDir(), "auth.db")
			first, err := auth.InitDB(path)
			Expect(err).ToNot(HaveOccurred())
			sqlDB, err := first.DB()
			Expect(err).ToNot(HaveOccurred())
			Expect(sqlDB.Close()).To(Succeed())

			// The second open migrates the tables that exist, including the
			// partial index of p2p_devices.
			second, err := auth.InitDB(path)
			Expect(err).ToNot(HaveOccurred())
			Expect(second.Migrator().HasTable("p2p_devices")).To(BeTrue())
		})

		It("migrates existing users and sessions to credential version zero", func() {
			path := filepath.Join(GinkgoT().TempDir(), "legacy-auth.db")
			legacy, err := auth.OpenSQLiteFile(path)
			Expect(err).NotTo(HaveOccurred())
			Expect(legacy.Exec(`CREATE TABLE users (id text PRIMARY KEY, provider text, status text)`).Error).To(Succeed())
			Expect(legacy.Exec(`CREATE TABLE sessions (id text PRIMARY KEY, user_id text, expires_at datetime)`).Error).To(Succeed())
			Expect(legacy.Exec(`INSERT INTO users (id, provider, status) VALUES (?, ?, ?)`, "legacy-user", auth.ProviderLocal, auth.StatusActive).Error).To(Succeed())
			token := "legacy-session-token"
			hash := auth.HashAPIKey(token, "")
			Expect(legacy.Exec(`INSERT INTO sessions (id, user_id, expires_at) VALUES (?, ?, ?)`, hash, "legacy-user", time.Now().Add(time.Hour)).Error).To(Succeed())
			sqlDB, err := legacy.DB()
			Expect(err).NotTo(HaveOccurred())
			Expect(sqlDB.Close()).To(Succeed())

			migrated, err := auth.InitDB(path)
			Expect(err).NotTo(HaveOccurred())
			Expect(migrated.Migrator().HasColumn(&auth.User{}, "CredentialVersion")).To(BeTrue())
			Expect(migrated.Migrator().HasColumn(&auth.Session{}, "CredentialVersion")).To(BeTrue())
			user, session := auth.ValidateSession(migrated, token, "")
			Expect(user).NotTo(BeNil())
			Expect(session).NotTo(BeNil())
			Expect(user.CredentialVersion).To(BeZero())
			Expect(session.CredentialVersion).To(BeZero())
		})
	})
})
