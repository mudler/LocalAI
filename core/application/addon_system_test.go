// SPDX-License-Identifier: MIT
package application

import (
	"context"
	"path/filepath"
	"time"

	"github.com/glebarez/sqlite"
	"github.com/mudler/LocalAI/core/config"
	"github.com/mudler/LocalAI/core/http/auth"
	"github.com/mudler/LocalAI/pkg/addons/contract"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"gorm.io/gorm"
)

var _ = Describe("who is an administrator for a System add-on operation", func() {
	owner := contract.Actor{UserID: "local-owner", CredentialID: "local-owner", Mode: "local-owner"}
	ctx := context.Background()

	// With sign-in off there are no accounts: every request is the one local
	// owner of the install, who is its administrator.
	It("trusts the local owner, and only that, with sign-in off", func() {
		check := addonSystemAdminCheck(nil, auth.AddonModeLocalOwner)
		Expect(check(owner)).To(BeTrue())
		Expect(check(contract.Actor{UserID: "u1", CredentialID: "session:s", Mode: "named-user"})).To(BeFalse())
		Expect(check(contract.Actor{UserID: "u1", CredentialID: "c", Mode: "local-owner"})).To(BeFalse())
		Expect(check(contract.Actor{})).To(BeFalse())
		Expect(check(contract.Actor{UserID: "local-owner", CredentialID: auth.AddonChatsCredential, Mode: "local-owner"})).To(BeFalse())
		Expect(addonSystemAdminCheck(nil, auth.AddonModeNamedUser)(owner)).To(BeFalse())
	})

	// A pure Go driver, so that this runs in a build without cgo.
	It("asks for an administrator's own browser session", func() {
		db, err := gorm.Open(sqlite.Open(filepath.Join(GinkgoT().TempDir(), "auth.db")), &gorm.Config{})
		Expect(err).NotTo(HaveOccurred())
		Expect(db.AutoMigrate(&auth.User{}, &auth.UserAPIKey{}, &auth.Session{}, &auth.UserPermission{})).To(Succeed())
		for id, role := range map[string]string{"admin": auth.RoleAdmin, "user": auth.RoleUser} {
			Expect(db.Create(&auth.User{ID: id, Email: id + "@example.com", Role: role, Status: auth.StatusActive}).Error).To(Succeed())
			Expect(db.Create(&auth.Session{ID: "s-" + id, UserID: id, ExpiresAt: time.Now().Add(time.Hour)}).Error).To(Succeed())
		}
		Expect(db.Create(&auth.Session{ID: "s-old", UserID: "admin", ExpiresAt: time.Now().Add(-time.Hour)}).Error).To(Succeed())
		for _, k := range []auth.UserAPIKey{
			{ID: "full", UserID: "admin", Role: auth.RoleAdmin},
			{ID: "limited", UserID: "admin", Role: auth.RoleUser},
			{ID: "client", UserID: "admin", Role: auth.RoleAdmin, Kind: auth.KeyKindClient},
		} {
			k.KeyHash = "hash-" + k.ID
			Expect(db.Create(&k).Error).To(Succeed())
		}
		check := addonSystemAdminCheck(db, auth.AddonModeNamedUser)
		as := func(user, credential string) bool {
			return check(contract.Actor{UserID: user, CredentialID: credential, Mode: "named-user"})
		}
		Expect(as("admin", "session:s-admin")).To(BeTrue())
		// No API key, not even a full one, and not the credential of a chat
		// turn or an unattended run.
		for _, credential := range []string{"key:full", "key:limited", "key:client", auth.AddonChatsCredential, "session:s-user", "session:gone", "session:", ""} {
			Expect(as("admin", credential)).To(BeFalse(), credential)
		}
		Expect(as("user", "session:s-user")).To(BeFalse())
		Expect(as("admin", "session:s-old")).To(BeFalse(), "an expired session")
		// The local owner of a deployment that has accounts names none of them.
		Expect(addonSystemAdminCheck(db, auth.AddonModeLocalOwner)(owner)).To(BeFalse())
	})

	// A System call from an add-on page passes the per-user add-on check first.
	// Whoever may run the operation is an administrator, and an administrator
	// may use every add-on, whatever the allowlist says.
	It("never refuses the add-on to an actor it trusts", func() {
		Expect(auth.NewAddonAccess(nil, auth.AddonModeLocalOwner)(ctx, owner, "any-addon")).To(Succeed())

		db, err := gorm.Open(sqlite.Open(filepath.Join(GinkgoT().TempDir(), "auth.db")), &gorm.Config{})
		Expect(err).NotTo(HaveOccurred())
		Expect(db.AutoMigrate(&auth.User{}, &auth.Session{}, &auth.UserPermission{})).To(Succeed())
		for id, role := range map[string]string{"admin": auth.RoleAdmin, "user": auth.RoleUser} {
			Expect(db.Create(&auth.User{ID: id, Email: id + "@example.com", Role: role, Status: auth.StatusActive}).Error).To(Succeed())
			Expect(db.Create(&auth.Session{ID: "s-" + id, UserID: id, ExpiresAt: time.Now().Add(time.Hour)}).Error).To(Succeed())
			// An allowlist that is on and names no add-on.
			_, _, err := auth.UpdateAddonAllowlist(db, id, auth.AddonAllowlist{Enabled: true})
			Expect(err).NotTo(HaveOccurred())
		}
		system := addonSystemAdminCheck(db, auth.AddonModeNamedUser)
		access := auth.NewAddonAccess(db, auth.AddonModeNamedUser)
		admin := contract.Actor{UserID: "admin", CredentialID: "session:s-admin", Mode: "named-user"}
		Expect(system(admin)).To(BeTrue())
		Expect(access(ctx, admin, "any-addon")).To(Succeed())
		user := contract.Actor{UserID: "user", CredentialID: "session:s-user", Mode: "named-user"}
		Expect(system(user)).To(BeFalse())
		Expect(auth.IsAddonDenied(access(ctx, user, "any-addon"))).To(BeTrue())
	})

	DescribeTable("a deployment of more than one node",
		func(set func(*config.ApplicationConfig), off bool) {
			c := &config.ApplicationConfig{}
			set(c)
			Expect(addonSystemRefusal(c) != "").To(Equal(off))
		},
		Entry("a single node", func(*config.ApplicationConfig) {}, false),
		Entry("distributed mode", func(c *config.ApplicationConfig) { c.Distributed.Enabled = true }, true),
		Entry("a dedicated add-on owner", func(c *config.ApplicationConfig) { c.Addons.DedicatedOwner = true }, true),
		Entry("a frontend", func(c *config.ApplicationConfig) { c.Addons.Frontend = true }, true),
	)
})
