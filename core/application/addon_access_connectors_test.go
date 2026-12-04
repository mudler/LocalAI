// SPDX-License-Identifier: MIT
//go:build auth

package application

import (
	"context"
	"path/filepath"
	"sync/atomic"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/mudler/LocalAI/core/http/auth"
	"github.com/mudler/LocalAI/core/services/studio"
	"github.com/mudler/LocalAI/core/services/studio/connectors"
	"gorm.io/gorm"
)

var _ = Describe("the add-on check of the connectors", func() {
	ctx := context.Background()

	It("is off without accounts", func() {
		Expect((&Application{}).studioAddonAccess()).To(BeNil())
	})

	It("follows the user's list, and passes administrators and the principals without an account", func() {
		db, err := auth.InitDB(filepath.Join(GinkgoT().TempDir(), "auth.db"))
		Expect(err).NotTo(HaveOccurred())
		Expect(db.Create(&auth.User{ID: "carol", Name: "carol", Role: auth.RoleUser, Status: auth.StatusActive}).Error).To(Succeed())
		Expect(db.Create(&auth.User{ID: "root", Name: "root", Role: auth.RoleAdmin, Status: auth.StatusActive}).Error).To(Succeed())
		Expect(auth.UpdateUserPermissions(db, "carol", auth.PermissionMap{auth.FeatureAddons: true})).To(Succeed())
		for _, id := range []string{"carol", "root"} {
			_, _, err = auth.UpdateAddonAllowlist(db, id, auth.AddonAllowlist{Enabled: true, Addons: []string{"a"}})
			Expect(err).NotTo(HaveOccurred())
		}
		check := (&Application{authDB: db}).studioAddonAccess()
		Expect(check(ctx, "carol", "a")).To(Succeed())
		Expect(check(ctx, "carol", "b")).To(MatchError(connectors.ErrForbidden))
		Expect(check(ctx, "nobody", "a")).To(MatchError(connectors.ErrForbidden))
		for _, p := range []string{"root", studio.AnonymousPrincipal, legacyAPIKeyUserID, auth.AddonLocalOwnerID} {
			Expect(check(ctx, p, "b")).To(Succeed(), p)
		}
		sqlDB, err := db.DB()
		Expect(err).NotTo(HaveOccurred())
		Expect(sqlDB.Close()).To(Succeed())
		err = check(ctx, "carol", "a")
		Expect(err).To(MatchError(auth.ErrAddonUnavailable))
		Expect(err).NotTo(MatchError(connectors.ErrForbidden))
	})

	It("refuses every add-on to a person without the add-ons feature, as the gateway does", func() {
		db, err := auth.InitDB(filepath.Join(GinkgoT().TempDir(), "auth.db"))
		Expect(err).NotTo(HaveOccurred())
		for _, id := range []string{"norow", "off", "on"} {
			Expect(db.Create(&auth.User{ID: id, Name: id, Role: auth.RoleUser, Status: auth.StatusActive}).Error).To(Succeed())
		}
		// The connector routes ask only for the connectors feature.
		Expect(auth.UpdateUserPermissions(db, "off", auth.PermissionMap{auth.FeatureConnectors: true})).To(Succeed())
		Expect(auth.UpdateUserPermissions(db, "on", auth.PermissionMap{auth.FeatureConnectors: true, auth.FeatureAddons: true})).To(Succeed())
		check := (&Application{authDB: db}).studioAddonAccess()
		Expect(check(ctx, "norow", "a")).To(MatchError(connectors.ErrForbidden))
		Expect(check(ctx, "off", "a")).To(MatchError(connectors.ErrForbidden))
		// The owner of a binding is told that the account may use no
		// add-on: installing the add-on would not help.
		Expect(check(ctx, "off", "a")).To(MatchError(connectors.ErrNoAddonsFeature))
		Expect(check(ctx, "norow", "a")).To(MatchError(connectors.ErrNoAddonsFeature))
		Expect(check(ctx, "on", "a")).To(Succeed())
		files := (&Application{authDB: db}).studioFilesAddonAccess()
		ok, err := files(ctx, "off", "a")
		Expect(err).NotTo(HaveOccurred())
		Expect(ok).To(BeFalse())
	})

	It("gives the files the same answers", func() {
		Expect((&Application{}).studioFilesAddonAccess()).To(BeNil())
		db, err := auth.InitDB(filepath.Join(GinkgoT().TempDir(), "auth.db"))
		Expect(err).NotTo(HaveOccurred())
		Expect(db.Create(&auth.User{ID: "carol", Name: "carol", Role: auth.RoleUser, Status: auth.StatusActive}).Error).To(Succeed())
		Expect(db.Create(&auth.User{ID: "root", Name: "root", Role: auth.RoleAdmin, Status: auth.StatusActive}).Error).To(Succeed())
		Expect(auth.UpdateUserPermissions(db, "carol", auth.PermissionMap{auth.FeatureAddons: true})).To(Succeed())
		for _, id := range []string{"carol", "root"} {
			_, _, err = auth.UpdateAddonAllowlist(db, id, auth.AddonAllowlist{Enabled: true, Addons: []string{"a"}})
			Expect(err).NotTo(HaveOccurred())
		}
		check := (&Application{authDB: db}).studioFilesAddonAccess()
		ok, err := check(ctx, "carol", "a")
		Expect(err).NotTo(HaveOccurred())
		Expect(ok).To(BeTrue())
		ok, err = check(ctx, "carol", "b")
		Expect(err).NotTo(HaveOccurred())
		Expect(ok).To(BeFalse())
		for _, p := range []string{"root", studio.AnonymousPrincipal, legacyAPIKeyUserID, auth.AddonLocalOwnerID} {
			ok, err = check(ctx, p, "b")
			Expect(err).NotTo(HaveOccurred(), p)
			Expect(ok).To(BeTrue(), p)
		}
		sqlDB, err := db.DB()
		Expect(err).NotTo(HaveOccurred())
		Expect(sqlDB.Close()).To(Succeed())
		ok, err = check(ctx, "carol", "a")
		Expect(err).To(MatchError(auth.ErrAddonUnavailable))
		Expect(ok).To(BeFalse())
	})

	It("reads the account once for the feature and the list", func() {
		db, err := auth.InitDB(filepath.Join(GinkgoT().TempDir(), "auth.db"))
		Expect(err).NotTo(HaveOccurred())
		Expect(db.Create(&auth.User{ID: "carol", Name: "carol", Role: auth.RoleUser, Status: auth.StatusActive}).Error).To(Succeed())
		Expect(auth.UpdateUserPermissions(db, "carol", auth.PermissionMap{auth.FeatureAddons: true})).To(Succeed())
		_, _, err = auth.UpdateAddonAllowlist(db, "carol", auth.AddonAllowlist{Enabled: true, Addons: []string{"a"}})
		Expect(err).NotTo(HaveOccurred())
		var reads atomic.Int64
		Expect(db.Callback().Query().After("gorm:query").Register("count-addon-reads", func(*gorm.DB) { reads.Add(1) })).To(Succeed())
		check := (&Application{authDB: db}).studioAddonAccess()
		Expect(check(ctx, "carol", "b")).To(MatchError(connectors.ErrForbidden))
		// One read of the user and one of the permission row, which holds
		// both the feature and the list.
		Expect(reads.Load()).To(Equal(int64(2)))
	})
})
