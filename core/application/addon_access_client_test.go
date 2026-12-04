// SPDX-License-Identifier: MIT
//go:build auth

package application

import (
	"context"
	"path/filepath"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/mudler/LocalAI/core/http/auth"
	"github.com/mudler/LocalAI/core/services/addons/gateway"
	"github.com/mudler/LocalAI/core/services/addons/hostops"
	"github.com/mudler/LocalAI/core/services/studio"
	"github.com/mudler/LocalAI/core/services/studio/connectors"
	"gorm.io/gorm"
)

var _ = Describe("the add-on check of the client operations and credentials", func() {
	ctx := context.Background()
	var (
		db *gorm.DB
		a  *Application
	)
	BeforeEach(func() {
		var err error
		db, err = auth.InitDB(filepath.Join(GinkgoT().TempDir(), "auth.db"))
		Expect(err).NotTo(HaveOccurred())
		Expect(db.Create(&auth.User{ID: "carol", Name: "carol", Role: auth.RoleUser, Status: auth.StatusActive}).Error).To(Succeed())
		Expect(db.Create(&auth.User{ID: "root", Name: "root", Role: auth.RoleAdmin, Status: auth.StatusActive}).Error).To(Succeed())
		_, _, err = auth.UpdateAddonAllowlist(db, "carol", auth.AddonAllowlist{Enabled: true, Addons: []string{"a"}})
		Expect(err).NotTo(HaveOccurred())
		a = &Application{authDB: db}
	})
	list := func(owner, addon string) error {
		_, err := addonClientList{a: a}.List(ctx, owner, addon)
		return err
	}
	grant := func(owner, addon string) error {
		_, _, err := clientFolderGrants{a: a}.Grant(ctx, hostops.ClientCall{ClientID: "k", OwnerID: owner}, addon)
		return err
	}

	It("refuses an add-on the owner may not use", func() {
		Expect(a.clientAddonAccess(ctx, "carol", "a")).To(Succeed())
		Expect(a.clientAddonAccess(ctx, "root", "b")).To(Succeed())
		Expect(a.clientAddonAccess(ctx, "carol", "b")).To(MatchError(hostops.ErrForbidden))
		Expect(list("carol", "b")).To(MatchError(hostops.ErrForbidden))
		Expect(grant("carol", "b")).To(MatchError(hostops.ErrForbidden))
	})

	It("is unavailable, not refused and not open, while the store cannot answer", func() {
		sqlDB, err := db.DB()
		Expect(err).NotTo(HaveOccurred())
		Expect(sqlDB.Close()).To(Succeed())
		for _, err := range []error{list("root", "a"), grant("root", "a")} {
			Expect(err).To(MatchError(auth.ErrAddonUnavailable))
			Expect(err).NotTo(MatchError(hostops.ErrForbidden))
		}
	})

	It("answers a refused credential like an unknown add-on", func() {
		_, err := credentialSource{a}.answer("a", studio.CredentialGrant{}, connectors.ErrForbidden)
		Expect(err).To(MatchError(gateway.ErrForbidden))
	})
})
