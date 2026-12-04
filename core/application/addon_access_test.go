// SPDX-License-Identifier: MIT
//go:build auth

package application

import (
	"context"
	"path/filepath"
	"strings"

	"github.com/mudler/LocalAI/core/config"
	"github.com/mudler/LocalAI/core/http/auth"
	"github.com/mudler/LocalAI/pkg/addons/contract"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

var _ = Describe("per-user add-on access of the owner's manager", func() {
	// A closed account store is how the wiring shows from outside: the manager
	// answers for an add-on only after it asked the store.
	It("asks the account store, and is unavailable when the store cannot answer", func() {
		requireAddonRuntime()
		db, err := auth.InitDB(filepath.Join(GinkgoT().TempDir(), "auth.db"))
		Expect(err).NotTo(HaveOccurred())
		Expect(db.Create(&auth.User{ID: "carol", Role: auth.RoleUser, Status: auth.StatusActive}).Error).To(Succeed())
		a := &Application{applicationConfig: &config.ApplicationConfig{Context: context.Background()}, authDB: db}
		a.applicationConfig.Addons = config.AddonConfig{Enabled: true, InstanceID: "owner", OwnerID: "owner", OwnerAddress: "https://owner.example", StorageID: "local", Root: filepath.Join(realTempDir(), "addons"), ListenAddress: "127.0.0.1:0", Transport: ownerTransport()}
		Expect(a.startAddons()).To(Succeed())
		DeferCleanup(a.Shutdown)

		carol := contract.Actor{UserID: "carol", CredentialID: auth.AddonChatsCredential, Mode: auth.AddonModeNamedUser}
		read := func() error {
			_, _, err := a.AddonManager().AppAsset(context.Background(), carol, "sample", strings.Repeat("a", 64))
			return err
		}
		Expect(db.Create(&auth.UserPermission{ID: "p", UserID: "carol", AllowedAddons: auth.AddonAllowlist{Enabled: true}}).Error).To(Succeed())
		Expect(read()).To(MatchError("addon administration denied"), "the refusal of an unknown add-on")

		sql, err := db.DB()
		Expect(err).NotTo(HaveOccurred())
		Expect(sql.Close()).To(Succeed())
		Expect(read()).To(MatchError(auth.ErrAddonUnavailable))
	})
})
