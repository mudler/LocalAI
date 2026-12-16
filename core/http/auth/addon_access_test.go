// SPDX-License-Identifier: MIT
//go:build auth

package auth_test

import (
	"context"
	"errors"
	"path/filepath"
	"sync/atomic"

	"github.com/mudler/LocalAI/core/http/auth"
	"github.com/mudler/LocalAI/core/services/addons"
	"github.com/mudler/LocalAI/core/services/addons/gateway"
	"github.com/mudler/LocalAI/pkg/addons/contract"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"gorm.io/gorm"
)

var _ = Describe("per-user add-on access", func() {
	var (
		db   *gorm.DB
		path string
		ctx  = context.Background()
	)

	BeforeEach(func() {
		var err error
		path = filepath.Join(GinkgoT().TempDir(), "auth.db")
		db, err = auth.InitDB(path)
		Expect(err).NotTo(HaveOccurred())
		for _, u := range []auth.User{
			{ID: "user", Role: auth.RoleUser, Status: auth.StatusActive},
			{ID: "admin", Role: auth.RoleAdmin, Status: auth.StatusActive},
			{ID: "off", Role: auth.RoleUser, Status: auth.StatusDisabled},
		} {
			Expect(db.Create(&u).Error).To(Succeed())
		}
	})

	actor := func(id string) contract.Actor {
		return contract.Actor{UserID: id, CredentialID: "session:s", Mode: auth.AddonModeNamedUser}
	}
	named := func(id, addon string) error {
		return auth.NewAddonAccess(db, auth.AddonModeNamedUser)(ctx, actor(id), addon)
	}
	set := func(id string, a auth.AddonAllowlist) {
		_, _, err := auth.UpdateAddonAllowlist(db, id, a)
		Expect(err).NotTo(HaveOccurred())
	}
	denied := func(err error) {
		GinkgoHelper()
		Expect(auth.IsAddonDenied(err)).To(BeTrue(), "%v", err)
		Expect(errors.Is(err, gateway.ErrForbidden)).To(BeTrue())
	}

	It("allows every add-on to a user without a permission row", func() {
		Expect(named("user", "a")).To(Succeed())
		Expect(auth.AddonAllowedUser(ctx, db, "user", "a")).To(Succeed())
		var rows int64
		Expect(db.Model(&auth.UserPermission{}).Count(&rows).Error).To(Succeed())
		Expect(rows).To(BeZero(), "the check only reads")
	})

	It("allows every add-on with the zero value", func() {
		set("user", auth.AddonAllowlist{})
		Expect(named("user", "a")).To(Succeed())
	})

	It("allows only the listed add-ons, reading storage on every call", func() {
		check := auth.NewAddonAccess(db, auth.AddonModeNamedUser)
		set("user", auth.AddonAllowlist{Enabled: true, Addons: []string{"a"}})
		Expect(check(ctx, actor("user"), "a")).To(Succeed())
		denied(check(ctx, actor("user"), "b"))
		denied(auth.AddonAllowedUser(ctx, db, "user", "b"))
		set("user", auth.AddonAllowlist{Enabled: true, Addons: []string{"b"}})
		denied(check(ctx, actor("user"), "a"))
		Expect(check(ctx, actor("user"), "b")).To(Succeed())
	})

	It("allows nothing with an empty list", func() {
		set("user", auth.AddonAllowlist{Enabled: true})
		denied(named("user", "a"))
	})

	It("always passes an administrator", func() {
		set("admin", auth.AddonAllowlist{Enabled: true})
		Expect(named("admin", "a")).To(Succeed())
		Expect(auth.AddonAllowedUser(ctx, db, "admin", "a")).To(Succeed())
	})

	It("refuses unknown, disabled and synthetic accounts", func() {
		for _, id := range []string{"", "nobody", "off", "legacy-api-key", auth.AddonLocalOwnerID} {
			denied(named(id, "a"))
			denied(auth.AddonAllowedUser(ctx, db, id, "a"))
		}
	})

	It("passes only the local owner in local-owner mode, and nobody in an unknown mode", func() {
		owner := contract.Actor{UserID: auth.AddonLocalOwnerID, CredentialID: auth.AddonLocalOwnerID, Mode: auth.AddonModeLocalOwner}
		Expect(auth.NewAddonAccess(nil, auth.AddonModeLocalOwner)(ctx, owner, "a")).To(Succeed())
		denied(auth.NewAddonAccess(db, auth.AddonModeLocalOwner)(ctx, actor("admin"), "a"))
		denied(auth.NewAddonAccess(db, auth.AddonModeNamedUser)(ctx, owner, "a"))
		denied(auth.NewAddonAccess(db, "other")(ctx, actor("admin"), "a"))
	})

	It("reports a store failure as unavailable, never as allowed or denied", func() {
		sqlDB, err := db.DB()
		Expect(err).NotTo(HaveOccurred())
		Expect(sqlDB.Close()).To(Succeed())
		for _, err := range []error{named("user", "a"), auth.AddonAllowedUser(ctx, db, "admin", "a")} {
			Expect(errors.Is(err, auth.ErrAddonUnavailable)).To(BeTrue(), "%v", err)
			Expect(auth.IsAddonDenied(err)).To(BeFalse())
		}
		_, err = auth.GetAddonAllowlist(db, "user")
		Expect(err).To(HaveOccurred())
	})

	It("reports an unreadable permission row as unavailable", func() {
		Expect(db.Create(&auth.UserPermission{ID: "p", UserID: "user"}).Error).To(Succeed())
		Expect(db.Exec("UPDATE user_permissions SET allowed_addons = '{' WHERE id = 'p'").Error).To(Succeed())
		Expect(errors.Is(named("user", "a"), auth.ErrAddonUnavailable)).To(BeTrue())
	})

	It("reads a row written before the column existed as all add-ons", func() {
		Expect(db.Create(&auth.UserPermission{ID: "p", UserID: "user"}).Error).To(Succeed())
		Expect(db.Exec("ALTER TABLE user_permissions DROP COLUMN allowed_addons").Error).To(Succeed())
		upgraded, err := auth.InitDB(path)
		Expect(err).NotTo(HaveOccurred())
		got, err := auth.GetAddonAllowlist(upgraded, "user")
		Expect(err).NotTo(HaveOccurred())
		Expect(got).To(Equal(auth.AddonAllowlist{}))
		Expect(auth.AddonAllowedUser(ctx, upgraded, "user", "a")).To(Succeed())
	})

	It("holds the add-ons feature only by an explicit grant, and always for an administrator", func() {
		denied(auth.AddonFeatureUser(ctx, db, "user")) // no permission row
		Expect(auth.UpdateUserPermissions(db, "user", auth.PermissionMap{auth.FeatureConnectors: true})).To(Succeed())
		denied(auth.AddonFeatureUser(ctx, db, "user"))
		Expect(auth.UpdateUserPermissions(db, "user", auth.PermissionMap{auth.FeatureAddons: true})).To(Succeed())
		Expect(auth.AddonFeatureUser(ctx, db, "user")).To(Succeed())
		Expect(auth.AddonFeatureUser(ctx, db, "admin")).To(Succeed())
		for _, id := range []string{"", "nobody", "off", "legacy-api-key", auth.AddonLocalOwnerID} {
			denied(auth.AddonFeatureUser(ctx, db, id))
		}
		sqlDB, err := db.DB()
		Expect(err).NotTo(HaveOccurred())
		Expect(sqlDB.Close()).To(Succeed())
		err = auth.AddonFeatureUser(ctx, db, "user")
		Expect(errors.Is(err, auth.ErrAddonUnavailable)).To(BeTrue(), "%v", err)
		Expect(auth.IsAddonDenied(err)).To(BeFalse())
	})

	It("reports what a change took away and keeps the other columns", func() {
		Expect(auth.UpdateUserPermissions(db, "user", auth.PermissionMap{auth.FeatureAddons: true})).To(Succeed())
		change := func(a auth.AddonAllowlist) ([]string, bool) {
			removed, all, err := auth.UpdateAddonAllowlist(db, "user", a)
			Expect(err).NotTo(HaveOccurred())
			return removed, all
		}
		removed, all := change(auth.AddonAllowlist{Enabled: true, Addons: []string{"a", "b"}})
		Expect(removed).To(BeEmpty())
		Expect(all).To(BeTrue(), "All to Only")
		removed, all = change(auth.AddonAllowlist{Enabled: true, Addons: []string{"b", "c"}})
		Expect(removed).To(Equal([]string{"a"}))
		Expect(all).To(BeFalse())
		removed, all = change(auth.AddonAllowlist{})
		Expect(removed).To(BeEmpty())
		Expect(all).To(BeFalse())
		removed, all = change(auth.AddonAllowlist{})
		Expect(removed).To(BeEmpty())
		Expect(all).To(BeFalse())
		perms, err := auth.GetExplicitPermissions(db, "user")
		Expect(err).NotTo(HaveOccurred())
		Expect(perms).To(Equal(auth.PermissionMap{auth.FeatureAddons: true}))
	})

	It("stores no add-ons in the all add-ons mode", func() {
		set("user", auth.AddonAllowlist{Addons: []string{"a"}})
		got, err := auth.GetAddonAllowlist(db, "user")
		Expect(err).NotTo(HaveOccurred())
		Expect(got).To(Equal(auth.AddonAllowlist{}))
	})

	It("accepts only well-formed ids and drops duplicates", func() {
		ids, err := auth.NormalizeAddonIDs([]string{"b", "a", "b"})
		Expect(err).NotTo(HaveOccurred())
		Expect(ids).To(Equal([]string{"b", "a"}))
		_, err = auth.NormalizeAddonIDs([]string{"a", "Not An ID"})
		Expect(err).To(HaveOccurred())
	})

	It("reads the account once for many add-ons, and again on the next read", func() {
		set("user", auth.AddonAllowlist{Enabled: true, Addons: []string{"a"}})
		var reads atomic.Int64
		Expect(db.Callback().Query().After("gorm:query").Register("count-addon-reads", func(*gorm.DB) { reads.Add(1) })).To(Succeed())
		allowed, err := auth.AddonAccessOf(ctx, db, "user")
		Expect(err).NotTo(HaveOccurred())
		Expect(allowed("a")).To(Succeed())
		denied(allowed("b"))
		denied(allowed("c"))
		Expect(reads.Load()).To(Equal(int64(2)), "the user and the permission row")
		resolve := auth.NewManagerAddonAccessOf(db, auth.AddonModeNamedUser)
		allowed, err = resolve(ctx, actor("user"))
		Expect(err).NotTo(HaveOccurred())
		Expect(allowed("b")).To(Equal(addons.ErrForbidden))
		Expect(allowed("a")).To(Succeed())
		Expect(reads.Load()).To(Equal(int64(4)))
		_, err = resolve(ctx, actor("off"))
		Expect(err).To(Equal(addons.ErrForbidden))
		_, err = resolve(ctx, contract.Actor{UserID: auth.AddonLocalOwnerID, Mode: auth.AddonModeLocalOwner})
		Expect(err).To(Equal(addons.ErrForbidden), "named-user mode never accepts the local owner")
		Expect(auth.NewAddonAccessOf(db, "other")(ctx, actor("admin"))).Error().To(Satisfy(auth.IsAddonDenied))
	})

	It("answers the feature and the list from one read", func() {
		Expect(auth.UpdateUserPermissions(db, "user", auth.PermissionMap{auth.FeatureAddons: true})).To(Succeed())
		set("user", auth.AddonAllowlist{Enabled: true, Addons: []string{"a"}})
		allowed, err := auth.AddonFeatureAccessOf(ctx, db, "user")
		Expect(err).NotTo(HaveOccurred())
		Expect(allowed("a")).To(Succeed())
		denied(allowed("b"))
		Expect(auth.UpdateUserPermissions(db, "user", auth.PermissionMap{auth.FeatureAddons: false})).To(Succeed())
		_, err = auth.AddonFeatureAccessOf(ctx, db, "user")
		denied(err)
		allowed, err = auth.AddonFeatureAccessOf(ctx, db, "admin")
		Expect(err).NotTo(HaveOccurred())
		Expect(allowed("b")).To(Succeed())
	})
})
