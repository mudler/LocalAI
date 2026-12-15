// SPDX-License-Identifier: MIT
//go:build auth

package application

import (
	"context"
	"path/filepath"

	"github.com/mudler/LocalAI/core/http/auth"
	"github.com/mudler/LocalAI/core/services/studio/agents"
	"github.com/mudler/LocalAI/core/services/studio/connectors"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

var _ = Describe("portable connector migration with accounts", func() {
	It("rechecks the destination owner's permissions and agent before handoff", func() {
		ctx := context.Background()
		db, err := auth.InitDB(filepath.Join(GinkgoT().TempDir(), "accounts.db"))
		Expect(err).NotTo(HaveOccurred())
		sqlDB, err := db.DB()
		Expect(err).NotTo(HaveOccurred())
		DeferCleanup(sqlDB.Close)
		ag, err := agents.NewJSON("")
		Expect(err).NotTo(HaveOccurred())
		app := Application{authDB: db, studioAgents: ag}
		b := connectors.Binding{Owner: "user", AgentID: "agent", AddonID: "messenger"}
		Expect(db.Create(&auth.User{ID: b.Owner, Name: b.Owner, Role: auth.RoleUser, Status: auth.StatusActive}).Error).To(Succeed())
		Expect(ag.Put(ctx, agents.Agent{ID: b.AgentID, Principal: b.Owner, Model: "model"})).To(Succeed())
		Expect(app.canRestoreBinding(ctx, b)).To(BeFalse())
		Expect(auth.UpdateUserPermissions(db, b.Owner, auth.PermissionMap{auth.FeatureAddons: true, auth.FeatureConnectors: true, auth.FeatureChats: true})).To(Succeed())
		Expect(app.canRestoreBinding(ctx, b)).To(BeTrue())
		_, _, err = auth.UpdateAddonAllowlist(db, b.Owner, auth.AddonAllowlist{Enabled: true, Addons: []string{"other"}})
		Expect(err).NotTo(HaveOccurred())
		Expect(app.canRestoreBinding(ctx, b)).To(BeFalse())
	})
})
