//go:build auth

// SPDX-License-Identifier: MIT
package delegations_test

import (
	"context"
	"github.com/mudler/LocalAI/core/services/addons/delegations"
	"time"

	"github.com/mudler/LocalAI/core/http/auth"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

// v520Row is a delegation as release 5.2.0 stored it.
type v520Row struct {
	ID         string                  `gorm:"primaryKey;size:32" json:"id"`
	UserID     string                  `gorm:"size:64;uniqueIndex:idx_addon_delegation_owner" json:"userId"`
	AddonID    string                  `gorm:"size:64;uniqueIndex:idx_addon_delegation_owner" json:"addonId"`
	Binding    string                  `gorm:"size:64" json:"binding"`
	Model      string                  `gorm:"size:255" json:"model"`
	Agent      string                  `gorm:"size:64" json:"agent"`
	AgentTools []delegations.AgentTool `gorm:"serializer:json;type:text" json:"agentTools"`
	AgentActs  []string                `gorm:"serializer:json;type:text" json:"agentActs"`
	UpdatedAt  time.Time               `json:"updatedAt"`
}

func (v520Row) TableName() string { return "addon_delegations" }

var _ = Describe("database store", func() {
	registerStoreContract(func() delegations.Store {
		db, err := auth.InitDB(":memory:")
		Expect(err).ToNot(HaveOccurred())
		s, err := delegations.NewGormStore(db)
		Expect(err).ToNot(HaveOccurred())
		return s
	})

	It("reads a row of release 5.2.0, and drops the added agents once that release rewrites the row", func() {
		ctx := context.Background()
		db, err := auth.InitDB(":memory:")
		Expect(err).ToNot(HaveOccurred())
		Expect(db.AutoMigrate(&v520Row{})).To(Succeed())
		tools := []delegations.AgentTool{{Name: "web_search", Source: "host", Hash: "h1"}}
		old := v520Row{ID: "dlg_aaaaaaaaaaaaaaaaaaaa", UserID: "u1", AddonID: "notes", Agent: "agent-1", AgentTools: tools, AgentActs: []string{}}
		Expect(db.Create(&old).Error).To(Succeed())

		s, err := delegations.NewGormStore(db)
		Expect(err).ToNot(HaveOccurred())
		d, ok, err := s.ByID(ctx, old.ID)
		Expect(err).NotTo(HaveOccurred())
		Expect(ok).To(BeTrue())
		Expect(d.Agents()).To(Equal([]delegations.DelegatedAgent{{Agent: "agent-1", Tools: tools, Acts: []string{}}}))

		d, err = s.SetAgents(ctx, "u1", "notes", []delegations.DelegatedAgent{{Agent: "agent-1", Tools: tools}, {Agent: "agent-2"}}, time.Now())
		Expect(err).NotTo(HaveOccurred())
		got, _, err := s.ByID(ctx, d.ID)
		Expect(err).NotTo(HaveOccurred())
		Expect(got.Agents()).To(HaveLen(2))

		// A frontend of the older release saves the row: it does not know the
		// added column, so the column stays, and must not count.
		var row v520Row
		Expect(db.Take(&row, "id = ?", d.ID).Error).To(Succeed())
		row.Agent, row.UpdatedAt = "agent-3", time.Now()
		Expect(db.Save(&row).Error).To(Succeed())
		got, _, err = s.ByID(ctx, d.ID)
		Expect(err).NotTo(HaveOccurred())
		Expect(got.Agents()).To(HaveLen(1))
		Expect(got.Agents()[0].Agent).To(Equal("agent-3"))
	})

	// The add-on owner and the frontends share the database: a choice made
	// through one frontend is read where the add-on runs.
	It("is read through a second process", func() {
		db, err := auth.InitDB(":memory:")
		Expect(err).ToNot(HaveOccurred())
		a, _ := delegations.NewGormStore(db)
		b, _ := delegations.NewGormStore(db)
		d, err := a.Put(context.Background(), "u1", "notes", "b1", "", time.Now())
		Expect(err).NotTo(HaveOccurred())
		got, ok, err := b.ByID(context.Background(), d.ID)
		Expect(err).NotTo(HaveOccurred())
		Expect(ok).To(BeTrue())
		Expect(got.Binding).To(Equal("b1"))
	})
})
